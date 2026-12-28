package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

const madeUpKey = "sk-made-up-000000000000000000000000"

// newCheckoutEnv is a session whose checkout both the files engine and the
// session's git reach, holding a.txt and b.txt as committed.
func newCheckoutEnv(t *testing.T) (*testEnv, string) {
	t.Helper()
	root := t.TempDir()
	engine, err := gitengine.New(gitengine.Config{ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	fixture := &nativeRepoFixture{native: runrepo.New(repoLocalExec)}
	e := newTestEnv(t, func(c *Config) { c.Services.Files, c.Services.RunRepo, c.AssistantActions = engine, fixture, true })
	repo, err := engine.InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source")
	workspaceImportGit(t, root, "init", "--initial-branch=main", source)
	for name, text := range map[string]string{"a.txt": "one\ntwo\nthree\n", "b.txt": "debug=0\n"} {
		if err = os.WriteFile(filepath.Join(source, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workspaceImportGit(t, source, "add", ".")
	workspaceImportCommit(t, source)
	workspaceImportGit(t, source, "push", "-q", repo, "main")
	checkout, _, err := engine.CreateRunCheckout(t.Context(), e.ws.ID, e.run.ID, "main", "daily", "")
	if err != nil {
		t.Fatal(err)
	}
	fixture.dir = checkout
	repoGit(t, checkout, "config", "user.name", "Native Author")
	repoGit(t, checkout, "config", "user.email", "native@example.test")
	return e, checkout
}

func checkoutCard(t *testing.T, e *testEnv, member domain.MemberID, p protocol.DailyCheckoutParams) (protocol.DailyCheckoutCardResult, *protocol.Error) {
	t.Helper()
	var card protocol.DailyCheckoutCardResult
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodDailyCheckoutCard, repoParams(t, p))
	if perr == nil {
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
	}
	return card, perr
}

func mustCheckoutCard(t *testing.T, e *testEnv, p protocol.DailyCheckoutParams) protocol.DailyCheckoutCardResult {
	t.Helper()
	card, perr := checkoutCard(t, e, e.member.ID, p)
	if perr != nil {
		t.Fatalf("card for %s: %+v", p.Action, perr)
	}
	return card
}

// runCheckoutCard runs card's params as e's member's Assistant under a
// running card of those params.
func runCheckoutCard(t *testing.T, e *testEnv, card protocol.DailyCheckoutCardResult) (protocol.DailyCheckoutResult, *protocol.Error) {
	t.Helper()
	var out protocol.DailyCheckoutResult
	raw, perr := checkoutUnderCard(t, e, card.Params, &card.Card)
	if perr == nil {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, perr
}

// checkoutUnderCard calls daily.checkout.change with params as e's
// member's Assistant under a running card of those params showing shown.
func checkoutUnderCard(t *testing.T, e *testEnv, params json.RawMessage, shown *protocol.DailyCard) (json.RawMessage, *protocol.Error) {
	t.Helper()
	id := fmt.Sprintf("card-%d", time.Now().UnixNano())
	runningCard(t, e, id, protocol.MethodDailyCheckoutChange, params, shown)
	return e.srv.AssistantLocal(e.member.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: id}), protocol.MethodDailyCheckoutChange, params)
}

func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDailyCheckoutRefusesWorkspaceBase(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files, c.AssistantActions = &fakeFiles{}, true })
	content := "x"
	calls := map[string]func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error){
		protocol.MethodDailyCheckoutCard: e.srv.AssistantLocal(e.member.ID).Call,
		protocol.MethodDailyCheckoutChange: func(_ context.Context, _ string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
			return checkoutUnderCard(t, e, params, &protocol.DailyCard{})
		},
	}
	for method, call := range calls {
		_, perr := call(t.Context(), method, repoParams(t, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, Path: "a.txt", Content: &content,
			Pin: &protocol.DailyCheckoutPin{}}))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "The Assistant edits a session's checkout, not a workspace base.") {
			t.Errorf("%s without run_id = %+v, want refused", method, perr)
		}
		_, perr = call(t.Context(), method, repoParams(t, map[string]any{"action": "write", "workspace_id": string(e.ws.ID), "path": "a.txt", "content": content}))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "workspace_id") {
			t.Errorf("%s naming workspace_id = %+v, want refused", method, perr)
		}
	}
}

// TestDailyCheckoutRequiresEnabledAssistantAndRunningCard: a checkout
// change runs only for the member's Assistant, under a card a person
// approved for its params, while assistant-actions is on.
func TestDailyCheckoutRequiresEnabledAssistantAndRunningCard(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt",
		Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}})
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyCheckoutChange, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("change from the member's own client = %+v, want refused", perr)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if _, perr := connector.Call(t.Context(), protocol.MethodDailyCheckoutChange, card.Params); perr == nil {
		t.Error("change from a connector passed")
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyCheckoutChange, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("change from the Assistant without a card = %+v, want refused", perr)
	}
	e.srv.cfg.AssistantActions = false
	if _, perr := checkoutUnderCard(t, e, card.Params, &card.Card); perr == nil {
		t.Error("change under a running card with assistant-actions off passed")
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "a.txt")); string(got) != "one\ntwo\nthree\n" {
		t.Fatalf("a.txt = %q, want unchanged", got)
	}
	e.srv.cfg.AssistantActions = true
	if _, perr := runCheckoutCard(t, e, card); perr != nil {
		t.Fatalf("approved edit = %+v", perr)
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "a.txt")); string(got) != "1\ntwo\nthree\n" {
		t.Fatalf("a.txt = %q, want the approved edit", got)
	}
}

// TestDailyCheckoutRefusesAnExtraRepository: the Assistant changes only a
// session's own checkout, so a card or change naming repo is refused.
func TestDailyCheckoutRefusesAnExtraRepository(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	p := protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: string(e.run.ID), Repo: "other", Paths: []string{"b.txt"}}
	want := checkoutMethod + ": The Assistant changes only the session's own checkout, not an extra repository."
	if _, perr := checkoutCard(t, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
		t.Errorf("card naming repo = %+v, want %q", perr, want)
	}
	pinned := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: string(e.run.ID), Paths: []string{"b.txt"}})
	var params map[string]any
	if err := json.Unmarshal(pinned.Params, &params); err != nil {
		t.Fatal(err)
	}
	params["repo"] = "other"
	if _, perr := checkoutUnderCard(t, e, repoParams(t, params), &pinned.Card); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
		t.Errorf("change naming repo = %+v, want %q", perr, want)
	}
	if _, err := os.Stat(filepath.Join(checkout, "b.txt")); err != nil {
		t.Fatalf("b.txt: %v", err)
	}
}

// TestDailyCheckoutRefusesAgentSignInConfig: no checkout card writes,
// removes, renames from or to, or commits a supported agent's project
// settings or sign-in file, at the checkout's root or in a folder.
func TestDailyCheckoutRefusesAgentSignInConfig(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "settings.json", "{}\n")
	run := string(e.run.ID)
	content := "{}\n"
	want := checkoutMethod + ": The Assistant does not change an agent's settings or sign-in files. Change them yourself."
	for _, p := range []protocol.DailyCheckoutParams{
		{Action: protocol.DailyCheckoutWrite, Path: ".claude/settings.json", Content: &content},
		{Action: protocol.DailyCheckoutWrite, Path: ".claude/settings.local.json", Content: &content},
		{Action: protocol.DailyCheckoutWrite, Path: "app/.claude/settings.local.json", Content: &content},
		{Action: protocol.DailyCheckoutWrite, Path: ".codex/config.toml", Content: &content},
		{Action: protocol.DailyCheckoutWrite, Path: "opencode.json", Content: &content},
		{Action: protocol.DailyCheckoutWrite, Path: ".gemini/settings.json", Content: &content},
		{Action: protocol.DailyCheckoutRename, Path: "settings.json", To: ".claude/settings.json"},
		{Action: protocol.DailyCheckoutRename, Path: ".claude/settings.json", To: "settings.json"},
		{Action: protocol.DailyCheckoutRename, Path: "a.txt", To: ".claude"},
		{Action: protocol.DailyCheckoutRemove, Paths: []string{"a.txt", ".claude/settings.local.json"}},
		{Action: protocol.DailyCheckoutCommit, Paths: []string{".claude/settings.json"}, Message: "settings"},
	} {
		p.RunID = run
		if _, perr := checkoutCard(t, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("%s %s %s %v = %+v, want %q", p.Action, p.Path, p.To, p.Paths, perr, want)
		}
	}
	for _, name := range harness.AgentConfigPaths() {
		if _, perr := checkoutCard(t, e, e.member.ID, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: run, Path: name, Content: &content}); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("write %s = %+v, want refused", name, perr)
		}
	}
	mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRename, RunID: run, Path: "settings.json", To: "config/settings.json"})
}

// TestDailyCheckoutMovesOnlyFilesItCanCheckAsItMovesThem: the Assistant
// removes and renames files only in a checkout the server holds, where it
// checks each file against its pin as it moves it; a VM's checkout is not.
func TestDailyCheckoutMovesOnlyFilesItCanCheckAsItMovesThem(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.Services.Files, c.AssistantActions = &fakeFiles{read: gitengine.FileRead{Content: []byte("x\n")}}, true
	})
	want := checkoutMethod + ": The Assistant removes and renames files only in a checkout on the server, not in a session's VM. Do it yourself there."
	for _, p := range []protocol.DailyCheckoutParams{
		{Action: protocol.DailyCheckoutRemove, Paths: []string{"a.txt"}},
		{Action: protocol.DailyCheckoutRename, Path: "a.txt", To: "c.txt"},
	} {
		p.RunID = string(e.run.ID)
		if _, perr := checkoutCard(t, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("%s card = %+v, want %q", p.Action, perr, want)
		}
	}
}

func TestDailyCheckoutUploadNotOffered(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files, c.AssistantActions = &fakeFiles{}, true })
	_, perr := checkoutCard(t, e, e.member.ID, protocol.DailyCheckoutParams{Action: "upload", RunID: string(e.run.ID), Path: "logo.png"})
	if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "upload a file yourself") {
		t.Fatalf("upload = %+v, want refused", perr)
	}
}

func TestDailyCheckoutSecretPathRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files, c.AssistantActions = &fakeFiles{}, true })
	content := "x"
	for _, p := range []protocol.DailyCheckoutParams{
		{Action: protocol.DailyCheckoutWrite, Path: ".env", Content: &content},
		{Action: protocol.DailyCheckoutRename, Path: "notes.txt", To: "deploy/.ssh/id_ed25519"},
		{Action: protocol.DailyCheckoutRemove, Paths: []string{"a.txt", "certs/server.key"}},
		{Action: protocol.DailyCheckoutCommit, Paths: []string{"config/.env.local"}, Message: "add"},
	} {
		p.RunID = string(e.run.ID)
		if _, perr := checkoutCard(t, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "credential file") {
			t.Errorf("%s %v = %+v, want refused as a credential file", p.Action, p, perr)
		}
	}
}

// TestCheckoutEditRefusalsAreFixedSentences: a checkout edit that cannot be
// shown or made answers one code and one sentence whatever the reason, so a
// refusal tells nothing of a file's content.
func TestCheckoutEditRefusalsAreFixedSentences(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "big.txt", strings.Repeat("x", protocol.DailyEditMaxFileBytes-10)+"\nend\n")
	writeFile(t, checkout, "blob.bin", "a\x00b")
	writeFile(t, checkout, "twice.txt", "same\nsame\n")
	writeFile(t, checkout, "crlf.txt", "one\r\ntwo\r\n")
	writeFile(t, checkout, "keys.txt", "name = docs\nkey = "+madeUpKey+"\n")
	writeFile(t, checkout, "esc.txt", "plain\n\x1b[31mred\n")
	writeFile(t, checkout, "huge.txt", strings.Repeat("h", gitengine.MaxFileBytes+1))
	wide := strings.Repeat("w", 40<<10)
	long := strings.Repeat("line\n", protocol.DailyEditMaxDiffLines+1)
	crlf := "a\r\nb\r\n"
	edit := func(name, old, next string) protocol.DailyCheckoutParams {
		return protocol.DailyCheckoutParams{Path: name, Edits: []protocol.DailyEdit{{Old: old, New: next}}}
	}
	reasons := []struct {
		name string
		p    protocol.DailyCheckoutParams
	}{
		{"old text missing", edit("a.txt", "zzz", "x")},
		{"old text found twice", edit("twice.txt", "same", "other")},
		{"no change", edit("a.txt", "two", "two")},
		{"binary", edit("blob.bin", "a", "c")},
		{"CR line endings", edit("crlf.txt", "two", "2")},
		{"new file with CR line endings", protocol.DailyCheckoutParams{Path: "new.txt", Content: &crlf}},
		{"file over 1 MiB", edit("big.txt", "end", strings.Repeat("y", 100))},
		{"diff over 32 KiB", edit("a.txt", "two", wide)},
		{"diff over 600 lines", protocol.DailyCheckoutParams{Path: "new.txt", Content: &long}},
		{"secret beside the edit", edit("keys.txt", "docs", "guides")},
		{"right prefix of a key", edit("keys.txt", "key = sk-made-up-00", "kay = sk-made-up-00")},
		{"wrong prefix of a key", edit("keys.txt", "key = sk-made-up-01", "kay = sk-made-up-01")},
		{"control character beside the edit", edit("esc.txt", "plain", "flat")},
		{"CR LF text replaced", edit("crlf.txt", "one\r\ntwo\r\n", "one\ntwo\n")},
		{"file over 64 MiB", edit("huge.txt", "h", "g")},
	}
	var first *protocol.Error
	for _, r := range reasons {
		r.p.Action, r.p.RunID = protocol.DailyCheckoutWrite, string(e.run.ID)
		_, perr := checkoutCard(t, e, e.member.ID, r.p)
		if first == nil {
			first = perr
		}
		if perr == nil || first == nil || perr.Code != first.Code || perr.Message != first.Message {
			t.Errorf("%s = %+v; %s = %+v; want the same code and sentence", r.name, perr, reasons[0].name, first)
		}
	}
}

// TestCheckoutCardNeverShowsSecretShapedText: a checkout card whose diff or
// body would show text shaped like a secret, a context line included, is
// refused without the text.
func TestCheckoutCardNeverShowsSecretShapedText(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "keys.txt", "name = docs\nkey = "+madeUpKey+"\n")
	withKey := "key = " + madeUpKey + "\n"
	for _, p := range []protocol.DailyCheckoutParams{
		{Path: "keys.txt", Edits: []protocol.DailyEdit{{Old: "docs", New: "guides"}}},
		{Path: "new.txt", Content: &withKey},
	} {
		p.Action, p.RunID = protocol.DailyCheckoutWrite, string(e.run.ID)
		if _, perr := checkoutCard(t, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, madeUpKey) {
			t.Errorf("%s = %+v, want refused without the key", p.Path, perr)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "keys.txt")); !strings.Contains(string(got), "name = docs") {
		t.Fatalf("keys.txt = %q after a refused card", got)
	}
}

func TestDailyCheckoutCardShowsTheServersDiff(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt",
		Edits: []protocol.DailyEdit{{Old: "two\n", New: "2\n"}}})
	want := "--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"
	if card.Card.Title != "Edit a.txt" || card.Card.Body == nil || card.Card.Body.Kind != protocol.DailyBodyDiff || card.Card.Body.Text != want {
		t.Fatalf("card = %+v, want the whole diff %q, got %q", card.Card, want, card.Card.Body.Text)
	}
	if _, perr := runCheckoutCard(t, e, card); perr != nil {
		t.Fatal(perr)
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "a.txt")); string(got) != "one\n2\nthree\n" {
		t.Fatalf("a.txt = %q after the card ran", got)
	}
}

func TestDailyCheckoutFileChangedBeforeConfirm(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt",
		Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}})
	writeFile(t, checkout, "a.txt", "one\ntwo\nthree\nfour\n")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || perr.Message != "Not run: a.txt changed after this card was made." {
		t.Fatalf("run after a hand edit = %+v, want refused", perr)
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "a.txt")); string(got) != "one\ntwo\nthree\nfour\n" {
		t.Fatalf("a.txt = %q, want the hand edit kept", got)
	}
}

// The remove and commit cards pin each file's SHA-256, so a change that
// keeps a file's size is refused too.
func TestCheckoutCardsRunOnlyOnTheContentTheyPinned(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	run := string(e.run.ID)
	remove := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: run, Paths: []string{"b.txt"}})
	writeFile(t, checkout, "b.txt", "debug=1\n")
	if _, perr := runCheckoutCard(t, e, remove); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "b.txt changed") {
		t.Fatalf("remove after a same-size edit = %+v, want refused", perr)
	}
	if _, err := os.Stat(filepath.Join(checkout, "b.txt")); err != nil {
		t.Fatalf("b.txt removed: %v", err)
	}

	head := repoGit(t, checkout, "rev-parse", "HEAD")
	commit := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: run, Paths: []string{"b.txt"}, Message: "Turn debug on"})
	if commit.Card.Body == nil || len(commit.Card.Body.Rows) != 2 || commit.Card.Body.Rows[1][0] != "b.txt" || commit.Card.Body.Rows[1][1] != "modified" || cardLine(commit.Card, "Message") != "Turn debug on" {
		t.Fatalf("commit card = %+v, want the message and its file", commit.Card)
	}
	writeFile(t, checkout, "b.txt", "debug=2\n")
	if _, perr := runCheckoutCard(t, e, commit); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "b.txt changed") {
		t.Fatalf("commit after a same-size edit = %+v, want refused", perr)
	}
	if got := repoGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("head moved to %s", got)
	}

	commit = mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: run, Paths: []string{"b.txt"}, Message: "Turn debug on"})
	out, perr := runCheckoutCard(t, e, commit)
	if perr != nil || out.Commit == nil || !out.Commit.Committed {
		t.Fatalf("commit = %+v, %+v", out, perr)
	}
	remove = mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: run, Paths: []string{"b.txt"}})
	if _, perr = runCheckoutCard(t, e, remove); perr != nil {
		t.Fatal(perr)
	}
	if _, err := os.Stat(filepath.Join(checkout, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt after its card ran: %v", err)
	}
}

func TestDailyCheckoutRechecksPermissionAtConfirm(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt",
		Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}})
	member, err := e.store.GetMember(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	member.Role = domain.RoleViewer
	if err = e.store.UpdateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("run after the role was lowered = %+v, want denied", perr)
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "a.txt")); string(got) != "one\ntwo\nthree\n" {
		t.Fatalf("a.txt = %q, want unchanged", got)
	}
}

// TestAssistantPushRefusesTheWorkspaceBaseFromASubsession: the push card
// refuses the workspace's base branch and the destination's default
// branch, whatever branch the session started from.
func TestAssistantPushRefusesTheWorkspaceBaseFromASubsession(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	e.ws.BaseBranch = "develop"
	if err := e.store.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	e.run.BaseBranch = "cloudfield/x"
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	dest := pushDest(t)
	repoGit(t, dest, "init", "--bare", "-b", "main")
	repoGit(t, checkout, "remote", "add", "dest", dest)
	repoGit(t, checkout, "push", "-q", "dest", "HEAD:refs/heads/main")
	repoGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "Session work")
	run := string(e.run.ID)
	push := func(branch string) protocol.DailyCheckoutParams {
		return protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutPush, RunID: run, Target: &protocol.RunGitPushTarget{Remote: "dest", Repository: dest, HeadBranch: branch}}
	}
	for _, branch := range []string{"develop", "main"} {
		if _, perr := checkoutCard(t, e, e.member.ID, push(branch)); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "The Assistant does not push to "+branch+". Open a pull request instead." {
			t.Errorf("push to %s = %+v, want refused", branch, perr)
		}
	}
	card := mustCheckoutCard(t, e, push("feature"))
	if card.Card.Body == nil || len(card.Card.Body.Rows) != 2 || card.Card.Body.Rows[1][1] != "Session work" {
		t.Fatalf("push card = %+v, want the one commit it adds", card.Card)
	}
	repoGit(t, dest, "branch", "feature", "main")
	repoGit(t, dest, "symbolic-ref", "HEAD", "refs/heads/feature")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "does not push to feature") {
		t.Fatalf("push once feature is the default = %+v, want refused", perr)
	}
	repoGit(t, dest, "symbolic-ref", "HEAD", "refs/heads/main")
	repoGit(t, dest, "branch", "-D", "feature")
	e.ws.BaseBranch = "feature"
	if err := e.store.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "does not push to feature") {
		t.Fatalf("push once feature is the workspace's base = %+v, want refused", perr)
	}
	e.ws.BaseBranch = "develop"
	if err := e.store.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	repoGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "More work")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "the branch head moved") {
		t.Fatalf("push after the head moved = %+v, want refused", perr)
	}
	card = mustCheckoutCard(t, e, push("feature"))
	out, perr := runCheckoutCard(t, e, card)
	if perr != nil || out.Push == nil || !out.Push.Pushed {
		t.Fatalf("push = %+v, %+v", out, perr)
	}
	if got := repoGit(t, dest, "rev-parse", "refs/heads/feature"); got != repoGit(t, checkout, "rev-parse", "HEAD") {
		t.Fatalf("feature at the destination = %s", got)
	}
}

func TestDailyCheckoutRemovesTwoHundredFiles(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	var paths []string
	for i := range protocol.DailyRemoveMaxFiles {
		name := fmt.Sprintf("gen/f%03d.txt", i)
		paths = append(paths, name)
	}
	if err := os.MkdirAll(filepath.Join(checkout, "gen"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range paths {
		writeFile(t, checkout, name, name+"\n")
	}
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: string(e.run.ID), Paths: paths})
	if card.Card.Body == nil || strings.Count(card.Card.Body.Text, "\n")+1 != 200 || !strings.Contains(card.Card.Body.Text, "gen/f199.txt") {
		t.Fatalf("remove card body is a %s of %d rows, want a line for each of the 200 files", card.Card.Body.Kind, len(card.Card.Body.Rows))
	}
	if err := protocol.ValidateDailyCard(protocol.MethodDailyCheckoutChange, &card.Card); err != nil {
		t.Fatalf("card refused: %v", err)
	}
	if _, perr := runCheckoutCard(t, e, card); perr != nil {
		t.Fatal(perr)
	}
	if left, _ := os.ReadDir(filepath.Join(checkout, "gen")); len(left) != 0 {
		t.Fatalf("%d files left", len(left))
	}
}

// goneBeforeRemove is a files engine under which name is deleted by hand
// just before the card removes it.
type goneBeforeRemove struct {
	*gitengine.Engine
	checkout, name string
}

func (g goneBeforeRemove) FilesRemovePinned(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name, sum string) error {
	if name == g.name {
		if err := os.Remove(filepath.Join(g.checkout, name)); err != nil {
			return err
		}
	}
	return g.Engine.FilesRemovePinned(ctx, workspace, run, name, sum)
}

// TestRemoveCardStoppedMidwayNamesTheFilesItRemoved: a removal of several
// files that stops at one says how many files it removed before it, and
// which.
func TestRemoveCardStoppedMidwayNamesTheFilesItRemoved(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "c.txt", "three\n")
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRemove, RunID: string(e.run.ID), Paths: []string{"a.txt", "b.txt", "c.txt"}})
	e.srv.cfg.Services.Files = goneBeforeRemove{Engine: e.srv.cfg.Services.Files.(*gitengine.Engine), checkout: checkout, name: "c.txt"}
	_, perr := runCheckoutCard(t, e, card)
	want := "Stopped at c.txt: " + protocol.MethodDailyCheckoutChange + ": the file or folder does not exist. Files removed before it (2): a.txt, b.txt."
	if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != want {
		t.Fatalf("remove stopped at c.txt = %+v, want %q", perr, want)
	}
}

func TestDailyCheckoutCreatesAnEmptyFile(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	empty := ""
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "pkg/__init__.py", Content: &empty})
	if card.Card.Confirm != "Create file" || card.Card.Body == nil || card.Card.Body.Text != "An empty file." {
		t.Fatalf("card = %+v, want an empty file created", card.Card)
	}
	if _, perr := runCheckoutCard(t, e, card); perr != nil {
		t.Fatal(perr)
	}
	if info, err := os.Stat(filepath.Join(checkout, "pkg/__init__.py")); err != nil || info.Size() != 0 {
		t.Fatalf("pkg/__init__.py = %v, %v", info, err)
	}
}

func TestDailyRenameRunsOnlyWhileFromAndToAreAsPinned(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutRename, RunID: string(e.run.ID), Path: "a.txt", To: "c.txt"})
	if card.Card.Confirm != "Rename" || card.Card.Body == nil || card.Card.Body.Text != "a.txt → c.txt" {
		t.Fatalf("rename card = %+v", card.Card)
	}
	writeFile(t, checkout, "c.txt", "other\n")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("rename once c.txt exists = %+v, want refused", perr)
	}
	if err := os.Remove(filepath.Join(checkout, "c.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, checkout, "a.txt", "one\ntwo\nthree\nfour\n")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "a.txt changed") {
		t.Fatalf("rename after a.txt changed = %+v, want refused", perr)
	}
	writeFile(t, checkout, "a.txt", "one\ntwo\nthree\n")
	if _, perr := runCheckoutCard(t, e, card); perr != nil {
		t.Fatal(perr)
	}
	if got, _ := os.ReadFile(filepath.Join(checkout, "c.txt")); string(got) != "one\ntwo\nthree\n" {
		t.Fatalf("c.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(checkout, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("a.txt after the rename: %v", err)
	}
}

func TestDailyCommitHeadMovedRefused(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "b.txt", "debug=1\n")
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: string(e.run.ID), Paths: []string{"b.txt"}, Message: "Turn debug on"})
	repoGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "Other work")
	head := repoGit(t, checkout, "rev-parse", "HEAD")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "the branch head moved") {
		t.Fatalf("commit after the head moved = %+v, want refused", perr)
	}
	if got := repoGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("head = %s, want %s", got, head)
	}
}

// TestCommitCardInASHA256Repository: in a repository that names objects by
// SHA-256, a commit card shows its head commit as its first 40 hex digits,
// so nothing on it is a run the secret screen refuses, and it commits.
func TestCommitCardInASHA256Repository(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	if err := os.RemoveAll(filepath.Join(checkout, ".git")); err != nil {
		t.Fatal(err)
	}
	repoGit(t, checkout, "init", "-q", "--object-format=sha256", "--initial-branch=main")
	repoGit(t, checkout, "config", "user.name", "Native Author")
	repoGit(t, checkout, "config", "user.email", "native@example.test")
	repoGit(t, checkout, "add", ".")
	repoGit(t, checkout, "commit", "-q", "-m", "Base")
	head := repoGit(t, checkout, "rev-parse", "HEAD")
	if len(head) != 64 {
		t.Fatalf("head = %q, want 64 hex digits", head)
	}
	dest := pushDest(t)
	repoGit(t, dest, "init", "-q", "--bare", "--object-format=sha256", "-b", "main")
	repoGit(t, checkout, "remote", "add", "dest", dest)
	repoGit(t, checkout, "push", "-q", "dest", "HEAD:refs/heads/main", "HEAD:refs/heads/feature")
	writeFile(t, checkout, "b.txt", "debug=1\n")
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: string(e.run.ID), Paths: []string{"b.txt"}, Message: "Turn debug on"})
	showsNoLongRun(t, "commit", card.Card)
	if !slices.Contains(card.Card.Facts, protocol.DailyFact{Name: "head", Label: "Head commit", Value: head[:40]}) {
		t.Errorf("commit card facts = %+v, want the head's first 40 hex digits", card.Card.Facts)
	}
	out, perr := runCheckoutCard(t, e, card)
	if perr != nil || out.Commit == nil || !out.Commit.Committed {
		t.Fatalf("commit = %+v, %+v", out, perr)
	}
	push := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutPush, RunID: string(e.run.ID),
		Target: &protocol.RunGitPushTarget{Remote: "dest", Repository: dest, HeadBranch: "feature"}})
	showsNoLongRun(t, "push", push.Card)
	if pushed, perr := runCheckoutCard(t, e, push); perr != nil || pushed.Push == nil || !pushed.Push.Pushed {
		t.Fatalf("push = %+v, %+v", pushed, perr)
	}
	if got, want := repoGit(t, dest, "rev-parse", "refs/heads/feature"), repoGit(t, checkout, "rev-parse", "HEAD"); got != want {
		t.Fatalf("feature at the destination = %s, want %s", got, want)
	}
}

// TestDailyCommitShowsAndPinsBothSidesOfRename:a commit card selects a
// staged rename only with both its paths; it shows and pins both, and
// runs only while both are as pinned.
func TestDailyCommitShowsAndPinsBothSidesOfRename(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	run := string(e.run.ID)
	repoGit(t, checkout, "mv", "a.txt", "c.txt")
	want := checkoutMethod + ": a.txt and c.txt are the two sides of a rename; a commit selects both"
	for _, paths := range [][]string{{"c.txt"}, {"a.txt"}} {
		if _, perr := checkoutCard(t, e, e.member.ID, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: run, Paths: paths, Message: "Rename"}); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
			t.Errorf("commit of %v = %+v, want %q", paths, perr, want)
		}
	}
	p := protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutCommit, RunID: run, Paths: []string{"c.txt", "a.txt"}, Message: "Rename"}
	card := mustCheckoutCard(t, e, p)
	rows := [][]string{{"Path", "Change", "Size"}, {"c.txt", "renamed from a.txt", "14 bytes"}, {"a.txt", "renamed to c.txt", "-"}}
	if card.Card.Body == nil || !reflect.DeepEqual(card.Card.Body.Rows, rows) {
		t.Fatalf("commit card body = %+v, want rows %v", card.Card.Body, rows)
	}
	head := repoGit(t, checkout, "rev-parse", "HEAD")
	writeFile(t, checkout, "a.txt", "new\n")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "a.txt changed") {
		t.Fatalf("commit after a.txt came back = %+v, want refused", perr)
	}
	if got := repoGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("head moved to %s", got)
	}
	if err := os.Remove(filepath.Join(checkout, "a.txt")); err != nil {
		t.Fatal(err)
	}
	out, perr := runCheckoutCard(t, e, card)
	if perr != nil || out.Commit == nil || !out.Commit.Committed {
		t.Fatalf("commit = %+v, %+v", out, perr)
	}
	if got := repoGit(t, checkout, "ls-tree", "--name-only", "HEAD"); got != "b.txt\nc.txt" {
		t.Fatalf("committed tree = %q", got)
	}
}

// TestDailyPushRangeChangedRefused:a push runs only while it adds the
// commits its card listed, so a destination branch that moved refuses it.
func TestDailyPushRangeChangedRefused(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	dest := pushDest(t)
	repoGit(t, dest, "init", "--bare", "-b", "main")
	repoGit(t, checkout, "remote", "add", "dest", dest)
	repoGit(t, checkout, "push", "-q", "dest", "HEAD:refs/heads/main", "HEAD:refs/heads/feature")
	repoGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "First")
	first := repoGit(t, checkout, "rev-parse", "HEAD")
	repoGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "Second")
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutPush, RunID: string(e.run.ID),
		Target: &protocol.RunGitPushTarget{Remote: "dest", Repository: dest, HeadBranch: "feature"}})
	if card.Card.Body == nil || len(card.Card.Body.Rows) != 3 {
		t.Fatalf("push card = %+v, want two commits", card.Card.Body)
	}
	repoGit(t, checkout, "push", "-q", "dest", first+":refs/heads/feature")
	if _, perr := runCheckoutCard(t, e, card); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "the commits to push changed") {
		t.Fatalf("push after the destination moved = %+v, want refused", perr)
	}
	if got := repoGit(t, dest, "rev-parse", "refs/heads/feature"); got != first {
		t.Fatalf("feature at the destination = %s, want %s", got, first)
	}
}

// TestRetitledSessionKeepsItsCheckoutCard: a checkout card names its
// session by id and shows the title only as the target's label, so a new
// title changes nothing else on the card.
func TestRetitledSessionKeepsItsCheckoutCard(t *testing.T) {
	t.Parallel()
	e, _ := newCheckoutEnv(t)
	p := protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt", Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}}
	before := mustCheckoutCard(t, e, p)
	e.run.Title = "A title the agent chose later"
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	after := mustCheckoutCard(t, e, p)
	if after.Card.Target.Label != e.run.Title || after.Card.Target.ID != string(e.run.ID) {
		t.Fatalf("target = %+v, want the session's id and new title", after.Card.Target)
	}
	after.Card.Target.Label = before.Card.Target.Label
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("card after a retitle = %+v, want %+v but for the label", after.Card.Lines, before.Card.Lines)
	}
}

// TestCheckoutCardNamesTheSessionByItsTitle: a checkout card names the
// session by its title, or the first line of its task while it has none,
// with secret-shaped text screened, and says whose session it is.
func TestCheckoutCardNamesTheSessionByItsTitle(t *testing.T) {
	t.Parallel()
	e, _ := newCheckoutEnv(t)
	p := protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt", Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}}
	for _, tc := range []struct{ title, task, want string }{
		{"", "Fix the login redirect\nthen the tests", "Fix the login redirect"},
		{"Rotate " + madeUpKey, "x", "Rotate [secret]"},
	} {
		e.run.Title, e.run.Task = tc.title, tc.task
		if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
			t.Fatal(err)
		}
		card := mustCheckoutCard(t, e, p)
		if card.Card.Target.Label != tc.want || card.Card.Target.ID != string(e.run.ID) || card.Card.Lines[0] != (protocol.DailyLine{Label: "Session", Value: "yours"}) {
			t.Errorf("card of title %q task %q = %+v, %+v; want label %q", tc.title, tc.task, card.Card.Target, card.Card.Lines, tc.want)
		}
	}
}

// TestCheckoutWriteReadsBackItsRevisionAsACardDigest: a write reads back
// the file's new SHA-256 by its first 32 hex digits, which the text screen
// keeps whole.
func TestCheckoutWriteReadsBackItsRevisionAsACardDigest(t *testing.T) {
	t.Parallel()
	e, _ := newCheckoutEnv(t)
	card := mustCheckoutCard(t, e, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: string(e.run.ID), Path: "a.txt",
		Edits: []protocol.DailyEdit{{Old: "one", New: "1"}}})
	out, perr := runCheckoutCard(t, e, card)
	if perr != nil {
		t.Fatal(perr)
	}
	if want := cardDigest(sha256Hex([]byte("1\ntwo\nthree\n"))); out.Revision != want || secretscreen.Text(out.Revision) != want {
		t.Fatalf("revision = %q, want %q", out.Revision, want)
	}
}

// pushDest is a bare repository at a path short enough for a card to show.
func pushDest(t *testing.T) string {
	t.Helper()
	dest, err := os.MkdirTemp("", "dest")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dest) })
	return dest
}
