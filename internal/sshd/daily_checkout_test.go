package sshd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runrepo"
)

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
	e := newTestEnv(t, func(c *Config) { c.Services.Files, c.Services.RunRepo = engine, fixture })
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
	raw, perr := e.srv.dispatch(t.Context(), member, protocol.MethodDailyCheckoutCard, repoParams(t, p))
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

func runCheckoutCard(t *testing.T, e *testEnv, card protocol.DailyCheckoutCardResult) (protocol.DailyCheckoutResult, *protocol.Error) {
	t.Helper()
	var out protocol.DailyCheckoutResult
	raw, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyCheckoutChange, card.Params)
	if perr == nil {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, perr
}

func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDailyCheckoutRefusesWorkspaceBase(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
	content := "x"
	for _, method := range []string{protocol.MethodDailyCheckoutCard, protocol.MethodDailyCheckoutChange} {
		_, perr := e.srv.dispatch(t.Context(), e.member.ID, method, repoParams(t, protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, Path: "a.txt", Content: &content,
			Pin: &protocol.DailyCheckoutPin{}}))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "The Assistant edits a session's checkout, not a workspace base.") {
			t.Errorf("%s without run_id = %+v, want refused", method, perr)
		}
		_, perr = e.srv.dispatch(t.Context(), e.member.ID, method, repoParams(t, map[string]any{"action": "write", "workspace_id": string(e.ws.ID), "path": "a.txt", "content": content}))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "workspace_id") {
			t.Errorf("%s naming workspace_id = %+v, want refused", method, perr)
		}
	}
}

func TestDailyCheckoutUploadNotOffered(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
	_, perr := checkoutCard(t, e, e.member.ID, protocol.DailyCheckoutParams{Action: "upload", RunID: string(e.run.ID), Path: "logo.png"})
	if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "upload a file yourself") {
		t.Fatalf("upload = %+v, want refused", perr)
	}
}

func TestDailyCheckoutSecretPathRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.Files = &fakeFiles{} })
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

func TestDailyCheckoutEditLimits(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	writeFile(t, checkout, "big.txt", strings.Repeat("x", protocol.DailyEditMaxFileBytes-10)+"\nend\n")
	writeFile(t, checkout, "blob.bin", "a\x00b")
	writeFile(t, checkout, "twice.txt", "same\nsame\n")
	run := string(e.run.ID)
	wide := strings.Repeat("w", 40<<10)
	long := strings.Repeat("line\n", 601)
	for _, tc := range []struct {
		name string
		p    protocol.DailyCheckoutParams
		want string
	}{
		{"diff bytes", protocol.DailyCheckoutParams{Path: "a.txt", Edits: []protocol.DailyEdit{{Old: "two", New: wide}}}, "a card shows at most 32 KiB"},
		{"diff lines", protocol.DailyCheckoutParams{Path: "new.txt", Content: &long}, "a card shows at most 600 lines"},
		{"file size", protocol.DailyCheckoutParams{Path: "big.txt", Edits: []protocol.DailyEdit{{Old: "end", New: strings.Repeat("y", 100)}}}, "the Assistant edits files up to 1 MiB"},
		{"binary", protocol.DailyCheckoutParams{Path: "blob.bin", Edits: []protocol.DailyEdit{{Old: "a", New: "c"}}}, "text files only"},
		{"found twice", protocol.DailyCheckoutParams{Path: "twice.txt", Edits: []protocol.DailyEdit{{Old: "same", New: "other"}}}, "2 times"},
	} {
		tc.p.Action, tc.p.RunID = protocol.DailyCheckoutWrite, run
		if _, perr := checkoutCard(t, e, e.member.ID, tc.p); perr == nil || !strings.Contains(perr.Message, tc.want) {
			t.Errorf("%s = %+v, want refused naming %q", tc.name, perr, tc.want)
		}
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

func TestAssistantPushRefusesBaseAndDefaultBranches(t *testing.T) {
	t.Parallel()
	e, checkout := newCheckoutEnv(t)
	e.run.BaseBranch = "develop"
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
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
