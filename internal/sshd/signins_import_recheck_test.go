package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	importedCodex  = signinfile.SignIn{Agent: signinfile.Codex, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"auth_mode": json.RawMessage(`"chatgpt"`), "tokens": json.RawMessage(`{"refresh_token":"made-up-imported"}`)}}
	importedWork   = signinfile.SignIn{Agent: signinfile.Claude, Slot: "work", Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-work"}`)}}
	importedClaude = signinfile.SignIn{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-imported"}`)}}
	importedLinear = signinfile.SignIn{Agent: signinfile.Linear, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"api_key": json.RawMessage(`"made-up-linear-imported"`)}}
)

// The plan holds the file and each outcome: another file with the same
// sign-ins, and a login named as the import's since the preview, are
// refused with nothing added.
func TestSignInsImportPlanHoldsTheFileAndEachLogin(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	first, second := sealSignIns(t, importedClaude), sealSignIns(t, importedClaude)
	preview := e.preview(t, first)
	if _, err := e.confirm(second, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("another file under the first one's plan = %v, want a conflict", err)
	}
	e.seam.mu.Lock()
	e.seam.kept[importedDefaultName] = true
	e.seam.mu.Unlock()
	if _, err := e.confirm(first, preview.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("an import after a login named %q was added = %v, want a conflict", importedDefaultName, err)
	}
	if len(e.seam.added) != 0 || len(e.notices.notices()) != 0 {
		t.Fatalf("refused imports added %+v, told %d", e.seam.added, len(e.notices.notices()))
	}
}

// Under the lock a role change and a removal take, the import checks the
// member may still launch sessions: a member made a viewer while being
// told gets nothing added (-32001), and so does a member removed meanwhile
// (-32000).
func TestSignInsImportRechecksTheMemberBeforeAdding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	sealed := sealSignIns(t, importedClaude, importedWork, importedLinear)
	preview := e.preview(t, sealed)
	e.notices.then = func() {
		if _, err := e.db.SetMemberRole(ctx, e.member.ID, domain.RoleViewer, ""); err != nil {
			t.Error(err)
		}
	}
	if _, err := e.confirm(sealed, preview.Plan); rpcCode(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "nothing was imported") {
		t.Fatalf("an import by a member made a viewer meanwhile = %v, want denied", err)
	}
	if _, keyErr := e.keys.Get(e.member.ID); len(e.seam.added) != 0 || !errors.Is(keyErr, api.ErrNotConnected) {
		t.Fatalf("a refused import added %+v, Linear key read %v", e.seam.added, keyErr)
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
	if _, keyErr := removed.keys.Get(removed.member.ID); len(removed.seam.added) != 0 || !errors.Is(keyErr, api.ErrNotConnected) {
		t.Fatalf("an import by a removed member added %+v, Linear key read %v", removed.seam.added, keyErr)
	}
}

// A Linear key saved since the preview, after its plan was checked, is
// kept, and the file's is skipped.
func TestSignInsImportKeepsALinearKeySavedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	sealed := sealSignIns(t, importedLinear)
	preview := e.preview(t, sealed)
	if got, want := signInOutcomes(preview), []string{"linear default add "}; !slices.Equal(got, want) {
		t.Fatalf("preview = %q, want %q", got, want)
	}
	e.notices.then = func() {
		if err := e.keys.Put(e.member.ID, "made-up-linear-here"); err != nil {
			t.Error(err)
		}
	}
	res, err := e.confirm(sealed, preview.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := signInOutcomes(res), []string{"linear default skip " + linearKept}; !slices.Equal(got, want) {
		t.Fatalf("import = %q, want %q", got, want)
	}
	if key, keyErr := e.keys.Get(e.member.ID); key != "made-up-linear-here" || keyErr != nil {
		t.Fatalf("Linear key = %q, %v; want the one saved meanwhile kept", key, keyErr)
	}
}

// A member with no home here gets the file's Claude Code logins added and
// no home made; a Codex ChatGPT sign-in is left out to be signed in again
// with cloudfield agent login codex.
func TestSignInsImportNeedsNoHome(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	bobKey, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	bobC := controlAs(t, e.testEnv, bobKey)
	sealed := sealSignIns(t, importedClaude, importedCodex)
	var preview, res protocol.MemberSignInsImportResult
	if err := bobC.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, DryRun: true}, &preview); err != nil {
		t.Fatal(err)
	}
	if err := bobC.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, Plan: preview.Plan}, &res); err != nil {
		t.Fatal(err)
	}
	if got, want := signInOutcomes(res), []string{"claude imported add ", "codex default skip " + "sign in again here: run cloudfield agent login codex"}; !slices.Equal(got, want) || !slices.Equal(res.SignInAgain, []string{signinfile.Codex}) {
		t.Fatalf("an import with no home = %q, again %q; want %q", got, res.SignInAgain, want)
	}
	if len(e.seam.added) != 1 || e.seam.added[0].name != importedDefaultName {
		t.Fatalf("added %+v, want the default login as %q", e.seam.added, importedDefaultName)
	}
	if has, err := e.homes.HasHome(bob.ID); err != nil || has {
		t.Fatalf("Bob's home was made: %v, %v", has, err)
	}
}

// The plan reserves each added login's name and account in file order: a
// later sign-in under a name or of an account an earlier one takes
// previews as a skip, so the write does what the preview showed.
func TestSignInsImportPlanReservesNamesAndAccounts(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	account := func(email string) signinfile.Account {
		return signinfile.Account{Email: email, OrganizationID: "org-test", OrganizationName: "Test Org"}
	}
	def, named, same := importedClaude, importedWork, importedWork
	def.Account = account("ada@example.com")
	named.Slot, named.Account = importedDefaultName, account("bea@example.com")
	same.Slot, same.Account = "again", account("ada@example.com")
	sealed := sealSignIns(t, def, named, same)
	preview := e.preview(t, sealed)
	want := []string{
		"claude imported add ",
		`claude imported skip the file's login named "imported" comes before this one`,
		`claude again skip the file's login "imported" is the account the file says this one is`,
	}
	if got := signInOutcomes(preview); !slices.Equal(got, want) {
		t.Fatalf("preview = %q, want %q", got, want)
	}
	res, err := e.confirm(sealed, preview.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := signInOutcomes(res); !slices.Equal(got, want) || len(e.seam.added) != 1 || e.seam.added[0].name != importedDefaultName {
		t.Fatalf("import = %q, added %+v; want %q", got, e.seam.added, want)
	}
}

// A Claude Code login whose recorded account breaks the identity policy,
// a field over 256 bytes or holding a control character, is skipped with
// a plain reason and its account never shown or recorded.
func TestSignInsImportSkipsAnAccountItCannotRecord(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	long, ctrl := importedClaude, importedWork
	long.Account = signinfile.Account{Email: "ada@example.com", OrganizationID: strings.Repeat("o", 300)}
	ctrl.Account = signinfile.Account{Email: "bea@example.com", OrganizationName: "Made\x1b[2JUp"}
	sealed := sealSignIns(t, long, ctrl)
	preview := e.preview(t, sealed)
	want := []string{"claude imported skip " + "the file gives its account a field over 256 bytes or with a control character, which this server does not record", "claude work skip " + "the file gives its account a field over 256 bytes or with a control character, which this server does not record"}
	if got := signInOutcomes(preview); !slices.Equal(got, want) {
		t.Fatalf("preview = %q, want %q", got, want)
	}
	for _, in := range preview.SignIns {
		if in.Account != "" {
			t.Fatalf("the preview shows the account %q", in.Account)
		}
	}
	if _, err := e.confirm(sealed, preview.Plan); err != nil || len(e.seam.added) != 0 {
		t.Fatalf("import = %v, added %+v; want nothing added", err, e.seam.added)
	}
}
