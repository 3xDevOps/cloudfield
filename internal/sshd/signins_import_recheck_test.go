package sshd

import (
	"context"
	"encoding/json"
	"errors"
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
	sealed, err := signinfile.Seal(signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now(), SignIns: ins}, importPass)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

var (
	importedCodex = signinfile.SignIn{Agent: signinfile.Codex, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"OPENAI_API_KEY": json.RawMessage(`"made-up-imported-key"`)}}
	importedWork  = signinfile.SignIn{Agent: signinfile.Claude, Slot: "work", Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-work"}`)}}
	importedLin   = signinfile.SignIn{Agent: signinfile.Linear, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"api_key": json.RawMessage(`"made-up-linear"`)}}
)

// The plan holds the file and whether each place held a sign-in: another
// file with the same sign-ins, and a place signed in since the preview,
// are refused with nothing written. An overwrite of a Codex login keeps no
// selector that would choose another login.
func TestSignInsImportPlanHoldsTheFileAndEachPlace(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	first, second := sealSignIns(t, importedCodex), sealSignIns(t, importedCodex)
	codex := filepath.Join(e.home, signinfile.CodexFile)

	preview := e.preview(t, first, true)
	if _, err := e.confirm(second, true, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("another file under the first one's plan = %v, want a conflict", err)
	}
	pat := `{"personal_access_token":"made-up-pat"}`
	writeFixture(t, e.home, signinfile.CodexFile, pat)
	if _, err := e.confirm(first, true, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("an import over a login signed in since the preview = %v, want a conflict", err)
	}
	if data, _ := os.ReadFile(codex); string(data) != pat || len(e.notices.notices()) != 0 {
		t.Fatalf("~/%s = %s after refused imports, told %d", signinfile.CodexFile, data, len(e.notices.notices()))
	}

	preview = e.preview(t, first, true)
	if _, err := e.confirm(first, true, preview.Plan); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(codex)
	if mode, modeErr := signinfile.CodexMode(data); err != nil || modeErr != nil || mode != signinfile.CodexAPIKey || !strings.Contains(string(data), "made-up-imported-key") {
		t.Fatalf("~/%s = %s uses %q (%v, %v); want the imported API key", signinfile.CodexFile, data, mode, err, modeErr)
	}
}

// The write rechecks each home place under its lock: one signed in or out
// since the plan, or in use, is left as it is.
func TestHomeSignInWriteRefusesAChangedPlace(t *testing.T) {
	signedIn := []byte(`{"OPENAI_API_KEY":"made-up-here"}`)
	for name, c := range map[string]struct {
		current []byte
		held    bool
		inUse   string
	}{
		"signed in since":  {signedIn, false, ""},
		"signed out since": {nil, true, ""},
		"in use":           {signedIn, true, "in use by your sessions run-made-up"},
	} {
		if _, err := homeSignInWrite(importedCodex, signinfile.CodexFile, c.held, c.inUse)(c.current); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	hosts := []byte("github.com:\n    user: other\n    oauth_token: made-up-here\n")
	gh := signinfile.SignIn{Agent: signinfile.GitHub, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`)}}
	if _, err := homeSignInWrite(gh, signinfile.GitHubFile, false, "")(hosts); !errors.Is(err, errSignInChanged) {
		t.Errorf("a gh login signed in since = %v, want refused", err)
	}
	if out, err := homeSignInWrite(importedCodex, signinfile.CodexFile, true, "")(signedIn); err != nil || !strings.Contains(string(out), "made-up-imported-key") {
		t.Fatalf("an overwrite nothing mounts = %s, %v", out, err)
	}
}

// Under the lock a role change and a removal take, the write checks the
// member may still launch sessions: a member made a viewer while being
// told gets nothing written, added or connected. A member made a viewer or
// removed while Linear checks the key gets no key.
func TestSignInsImportRechecksTheMemberBeforeWriting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	sealed := sealSignIns(t, importedCodex, importedWork, importedLin)
	preview := e.preview(t, sealed, false)
	e.notices.then = func() {
		if _, err := e.db.SetMemberRole(ctx, e.member.ID, domain.RoleViewer, ""); err != nil {
			t.Error(err)
		}
	}
	if _, err := e.confirm(sealed, false, preview.Plan); rpcCode(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "nothing was imported") {
		t.Fatalf("an import by a member made a viewer meanwhile = %v, want denied", err)
	}
	if _, err := os.Stat(filepath.Join(e.home, signinfile.CodexFile)); !os.IsNotExist(err) || len(e.seam.added) != 0 {
		t.Fatalf("a refused import wrote: %v, added %+v", err, e.seam.added)
	}
	if _, err := e.keys.Get(e.member.ID); err == nil {
		t.Fatal("a refused import connected Linear")
	}
	entries, auditErr := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Limit: 2})
	if auditErr != nil || len(entries) != 2 || entries[0].Code != protocol.CodeDenied || entries[0].Security || !entries[1].Security || entries[1].Method != protocol.MethodMemberSignInsImport {
		t.Fatalf("audit = %+v, %v; want the refusal after the security entry", entries, auditErr)
	}

	for name, c := range map[string]struct {
		meanwhile func(e *importEnv) error
		reason    string
	}{
		"made a viewer": {func(e *importEnv) error {
			_, err := e.db.SetMemberRole(ctx, e.member.ID, domain.RoleViewer, "")
			return err
		}, protocol.MethodMemberSignInsImport + ": "},
		"removed": {func(e *importEnv) error { return e.db.DeleteMember(ctx, e.member.ID, "") }, "not found"},
	} {
		other := newImportEnv(t)
		linear := sealSignIns(t, importedLin)
		preview = other.preview(t, linear, false)
		meanwhile := func() {
			if err := c.meanwhile(other); err != nil {
				t.Error(err)
			}
		}
		other.linearCheck.Store(&meanwhile)
		res, err := other.confirm(linear, false, preview.Plan)
		if err != nil || len(res.SignIns) != 1 || res.SignIns[0].Outcome != protocol.SignInFailed || !strings.Contains(res.SignIns[0].Reason, c.reason) {
			t.Fatalf("an import by a member %s while Linear checked = %+v, %v; want Linear failed: %s...", name, res.SignIns, err, c.reason)
		}
		if _, err = other.keys.Get(other.member.ID); err == nil {
			t.Fatalf("a member %s while Linear checked the key got it", name)
		}
		if other.spareDrops() != 0 {
			t.Fatalf("a Linear-only import ended spares")
		}
	}

	// A key saved while Linear checked the imported one is kept.
	there := newImportEnv(t)
	linear := sealSignIns(t, importedLin)
	preview = there.preview(t, linear, false)
	connect := func() {
		if err := there.keys.Put(there.member.ID, "made-up-there"); err != nil {
			t.Error(err)
		}
	}
	there.linearCheck.Store(&connect)
	res, err := there.confirm(linear, false, preview.Plan)
	if err != nil || len(res.SignIns) != 1 || res.SignIns[0].Outcome != protocol.SignInFailed || res.SignIns[0].Reason != errSignInChanged.Error() {
		t.Fatalf("an import over a key saved while Linear checked = %+v, %v; want Linear failed as changed", res.SignIns, err)
	}
	if key, _ := there.keys.Get(there.member.ID); key != "made-up-there" {
		t.Fatalf("the key saved meanwhile became %q; want it kept", key)
	}
}

// A gh login whose token is kept only for a user who is not the active one
// is a sign-in already here: an import without --overwrite keeps it.
func TestSignInsImportKeepsAnyGitHubToken(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	hosts := "github.com:\n    user: active\n    users:\n        other:\n            oauth_token: made-up-other\n"
	writeFixture(t, e.home, signinfile.GitHubFile, hosts)
	gh := signinfile.SignIn{Agent: signinfile.GitHub, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`), "user": json.RawMessage(`"octo-test"`)}}
	sealed := sealSignIns(t, gh)
	preview := e.preview(t, sealed, false)
	if got := signInOutcomes(preview); !slices.Equal(got, []string{"github octo-test skip you are signed in here; --overwrite replaces it"}) {
		t.Fatalf("an import over a kept gh token = %q", got)
	}
	if _, err := e.confirm(sealed, false, preview.Plan); err != nil {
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
