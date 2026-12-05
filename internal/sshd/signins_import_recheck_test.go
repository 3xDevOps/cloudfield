package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func sealSignIns(t *testing.T, ins ...signinfile.SignIn) []byte {
	t.Helper()
	testSealing <- struct{}{}
	defer func() { <-testSealing }()
	sealed, err := signinfile.Seal(signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now(), SignIns: ins}, importPass)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

var (
	importedCodex  = signinfile.SignIn{Agent: signinfile.Codex, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"OPENAI_API_KEY": json.RawMessage(`"made-up-imported-key"`)}}
	importedWork   = signinfile.SignIn{Agent: signinfile.Claude, Slot: "work", Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-work"}`)}}
	importedClaude = signinfile.SignIn{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-imported"}`)}}
)

// The plan holds the file and each outcome: another file with the same
// sign-ins, and a place signed in since the preview, are refused with
// nothing written.
func TestSignInsImportPlanHoldsTheFileAndEachPlace(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	first, second := sealSignIns(t, importedCodex), sealSignIns(t, importedCodex)
	codex := filepath.Join(e.home, signinfile.CodexFile)

	preview := e.preview(t, first)
	if _, err := e.confirm(second, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("another file under the first one's plan = %v, want a conflict", err)
	}
	pat := `{"personal_access_token":"made-up-pat"}`
	writeFixture(t, e.home, signinfile.CodexFile, pat)
	if _, err := e.confirm(first, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("an import over a login signed in since the preview = %v, want a conflict", err)
	}
	if data, _ := os.ReadFile(codex); string(data) != pat || len(e.notices.notices()) != 0 {
		t.Fatalf("~/%s = %s after refused imports, told %d", signinfile.CodexFile, data, len(e.notices.notices()))
	}

	if err := os.Remove(codex); err != nil {
		t.Fatal(err)
	}
	preview = e.preview(t, first)
	if _, err := e.confirm(first, preview.Plan); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(codex)
	if mode, modeErr := signinfile.CodexMode(data); err != nil || modeErr != nil || mode != signinfile.CodexAPIKey || !strings.Contains(string(data), "made-up-imported-key") {
		t.Fatalf("~/%s = %s uses %q (%v, %v); want the imported API key", signinfile.CodexFile, data, mode, err, modeErr)
	}
}

// The write rechecks each home place under its lock: one signed in since
// the plan is left as it is; an empty one, or a hosts.yml without a
// github.com token, is written.
func TestHomeSignInWriteRefusesAChangedPlace(t *testing.T) {
	if _, err := homeSignInWrite(importedCodex, signinfile.CodexFile)([]byte(`{"OPENAI_API_KEY":"made-up-here"}`)); !errors.Is(err, errSignInChanged) {
		t.Errorf("a Codex login signed in since = %v, want refused", err)
	}
	gh := signinfile.SignIn{Agent: signinfile.GitHub, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`)}}
	if _, err := homeSignInWrite(gh, signinfile.GitHubFile)([]byte("github.com:\n    user: other\n    oauth_token: made-up-here\n")); !errors.Is(err, errSignInChanged) {
		t.Errorf("a gh login signed in since = %v, want refused", err)
	}
	if out, err := homeSignInWrite(importedCodex, signinfile.CodexFile)(nil); err != nil || !strings.Contains(string(out), "made-up-imported-key") {
		t.Fatalf("a write into an empty file = %s, %v", out, err)
	}
	if out, err := homeSignInWrite(gh, signinfile.GitHubFile)([]byte("ghe.example.com:\n    oauth_token: made-up-ghe\n")); err != nil || !strings.Contains(string(out), "made-up-gh\n") || !strings.Contains(string(out), "made-up-ghe") {
		t.Fatalf("a gh write beside another host = %s, %v", out, err)
	}
}

// Under the lock a role change and a removal take, the write checks the
// member may still launch sessions: a member made a viewer while being
// told gets nothing written or added (-32001), and so does a member
// removed meanwhile (-32000).
func TestSignInsImportRechecksTheMemberBeforeWriting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	sealed := sealSignIns(t, importedCodex, importedWork)
	preview := e.preview(t, sealed)
	e.notices.then = func() {
		if _, err := e.db.SetMemberRole(ctx, e.member.ID, domain.RoleViewer, ""); err != nil {
			t.Error(err)
		}
	}
	if _, err := e.confirm(sealed, preview.Plan); rpcCode(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "nothing was imported") {
		t.Fatalf("an import by a member made a viewer meanwhile = %v, want denied", err)
	}
	if _, err := os.Stat(filepath.Join(e.home, signinfile.CodexFile)); !os.IsNotExist(err) || len(e.seam.added) != 0 {
		t.Fatalf("a refused import wrote: %v, added %+v", err, e.seam.added)
	}
	entries, auditErr := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Limit: 2})
	if auditErr != nil || len(entries) != 2 || entries[0].Code != protocol.CodeDenied || entries[0].Security || !entries[1].Security || entries[1].Method != protocol.MethodMemberSignInsImport {
		t.Fatalf("audit = %+v, %v; want the refusal after the security entry", entries, auditErr)
	}

	removed := newImportEnv(t)
	preview = removed.preview(t, sealed)
	removed.notices.then = func() {
		if err := removed.db.DeleteMember(ctx, removed.member.ID, ""); err != nil {
			t.Error(err)
		}
	}
	if _, err := removed.confirm(sealed, preview.Plan); rpcCode(err) != protocol.CodeNotFound {
		t.Fatalf("an import by a member removed meanwhile = %v, want -32000", err)
	}
	if _, err := os.Stat(filepath.Join(removed.home, signinfile.CodexFile)); !os.IsNotExist(err) || len(removed.seam.added) != 0 {
		t.Fatalf("an import by a removed member wrote: %v, added %+v", err, removed.seam.added)
	}
}

// A member whose account is shared gets no default Claude Code login
// written, since their teammates' sessions on it mount that file: the
// preview counts it, the file stays empty, and a share made after the
// preview fails the write. Their other sign-ins are written.
func TestSignInsImportKeepsASharedDefaultLogin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	writeFixture(t, e.home, signinfile.ClaudeFile, "")
	// Bob's session on Alice's account mounts this file as this holds it.
	mount, err := os.Open(filepath.Join(e.home, signinfile.ClaudeFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mount.Close() }()
	mounted := func() string {
		data, readErr := io.ReadAll(io.NewSectionReader(mount, 0, 1<<20))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(data)
	}
	if _, err = e.db.ShareAccount(ctx, e.member.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	sealed := sealSignIns(t, importedClaude, importedCodex)
	reason := "your account is shared with 1 teammate, whose sessions on it can use your default Claude Code login; an import must not hand them a new sign-in, so stop sharing it (Share my account in Members, or cloudfield account revoke <member-id>), then import again"
	preview := e.preview(t, sealed)
	res, err := e.confirm(sealed, preview.Plan)
	if want := []string{"claude default skip " + reason, "codex default write "}; err != nil || !slices.Equal(signInOutcomes(res), want) || preview.Shared != 1 || res.Shared != 1 {
		t.Fatalf("an import with a shared account = %q (shared %d, %d), %v; want %q, one shared", signInOutcomes(res), preview.Shared, res.Shared, err, want)
	}
	if got := mounted(); got != "" {
		t.Fatalf("a teammate's mount of the default login reads %q; want it empty", got)
	}

	if _, err = e.db.RevokeAccountShare(ctx, e.member.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	claudeOnly := sealSignIns(t, importedClaude)
	preview = e.preview(t, claudeOnly)
	e.notices.then = func() {
		if _, shareErr := e.db.ShareAccount(ctx, e.member.ID, bob.ID); shareErr != nil {
			t.Error(shareErr)
		}
	}
	res, err = e.confirm(claudeOnly, preview.Plan)
	if err != nil || len(res.SignIns) != 1 || res.SignIns[0].Outcome != protocol.SignInFailed || res.SignIns[0].Reason != reason {
		t.Fatalf("an import after a share made since the preview = %+v, %v; want the default login failed as shared", res.SignIns, err)
	}
	if got := mounted(); got != "" {
		t.Fatalf("a teammate's mount of the default login reads %q after a share made since the preview; want it empty", got)
	}
}

// No home login is written while the member's environment terminal runs,
// where a sign-in could write the same file: the preview skips it, and a
// terminal started after the preview fails the write.
func TestSignInsImportWaitsForTheEnvironmentTerminal(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	codex := filepath.Join(e.home, signinfile.CodexFile)
	running := func(on bool) {
		e.runs.mu.Lock()
		e.runs.terminalRunning = on
		e.runs.mu.Unlock()
	}
	sealed := sealSignIns(t, importedCodex)
	running(true)
	preview := e.preview(t, sealed)
	if got := signInOutcomes(preview); !slices.Equal(got, []string{"codex default skip " + terminalReason}) {
		t.Fatalf("an import while the terminal runs = %q", got)
	}
	running(false)
	preview = e.preview(t, sealed)
	e.notices.then = func() { running(true) }
	res, err := e.confirm(sealed, preview.Plan)
	if err != nil || len(res.SignIns) != 1 || res.SignIns[0].Outcome != protocol.SignInFailed || res.SignIns[0].Reason != terminalReason {
		t.Fatalf("an import after the terminal started = %+v, %v; want it failed", res.SignIns, err)
	}
	if _, err = os.Stat(codex); !os.IsNotExist(err) {
		t.Fatalf("~/%s was written while the terminal ran: %v", signinfile.CodexFile, err)
	}
	e.notices.then = nil
	running(false)
	preview = e.preview(t, sealed)
	if _, err = e.confirm(sealed, preview.Plan); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(codex); !strings.Contains(string(data), "made-up-imported-key") {
		t.Fatalf("~/%s = %s once the terminal stopped", signinfile.CodexFile, data)
	}
}

// A Claude Code credentials file that holds no sign-in, such as one with
// only MCP tokens, is kept without being called a sign-in.
func TestSignInsImportKeepsANonEmptyClaudeFile(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	mcp := `{"mcpOAuth":{"srv":"made-up-mcp"}}`
	writeFixture(t, e.home, signinfile.ClaudeFile, mcp)
	sealed := sealSignIns(t, importedClaude)
	preview := e.preview(t, sealed)
	if got := signInOutcomes(preview); !slices.Equal(got, []string{"claude default skip ~/.claude/.credentials.json here is not empty, and an import keeps it"}) {
		t.Fatalf("an import over a file of MCP tokens = %q", got)
	}
	if _, err := e.confirm(sealed, preview.Plan); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(e.home, signinfile.ClaudeFile)); string(data) != mcp {
		t.Fatalf("~/%s = %s; want it kept", signinfile.ClaudeFile, data)
	}
}

// A gh login whose token is kept only for a user who is not the active one
// is a sign-in already here, which an import keeps.
func TestSignInsImportKeepsAnyGitHubToken(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	hosts := "github.com:\n    user: active\n    users:\n        other:\n            oauth_token: made-up-other\n"
	writeFixture(t, e.home, signinfile.GitHubFile, hosts)
	gh := signinfile.SignIn{Agent: signinfile.GitHub, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`), "user": json.RawMessage(`"octo-test"`)}}
	sealed := sealSignIns(t, gh)
	preview := e.preview(t, sealed)
	if got := signInOutcomes(preview); !slices.Equal(got, []string{"github octo-test skip you are signed in here; to import this one, run gh auth logout in cloudfield terminal first"}) {
		t.Fatalf("an import over a kept gh token = %q", got)
	}
	if _, err := e.confirm(sealed, preview.Plan); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(e.home, signinfile.GitHubFile)); string(data) != hosts {
		t.Fatalf("hosts.yml = %s; want it kept", data)
	}
}

// A member with no home here gets none made: each home sign-in is left
// out, saying why.
func TestSignInsImportMakesNoHome(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	bobKey, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	bobC := controlAs(t, e.testEnv, bobKey)
	sealed := sealSignIns(t, importedCodex)
	var preview, res protocol.MemberSignInsImportResult
	if err := bobC.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, DryRun: true}, &preview); err != nil {
		t.Fatal(err)
	}
	if err := bobC.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, Plan: preview.Plan}, &res); err != nil {
		t.Fatal(err)
	}
	if got := signInOutcomes(res); !slices.Equal(got, []string{"codex default skip you have no home on this server yet; it is made when you first start a session or your environment terminal here"}) {
		t.Fatalf("an import with no home = %q", got)
	}
	if preview.NoHome != 1 || res.NoHome != 1 {
		t.Fatalf("no-home counts = %d, %d; want 1 in the preview and the result", preview.NoHome, res.NoHome)
	}
	if has, err := e.homes.HasHome(bob.ID); err != nil || has {
		t.Fatalf("Bob's home was made: %v, %v", has, err)
	}
}
