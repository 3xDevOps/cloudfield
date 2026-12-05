package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
)

// An imported login is only ever added: off for shares whatever the member
// chose for new logins, last in the order, its kind read from its bytes,
// and the account the file says recorded. A name or an account the member
// has keeps it out, and bytes that are no subscription sign-in leave
// nothing behind.
func TestAnImportedLoginIsOnlyAdded(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	if err := e.db.SetShareNewLogins(ctx, e.member.ID, true); err != nil {
		t.Fatal(err)
	}
	second := memberhome.LoginIdentity{Email: "ada@second.example.test", OrganizationID: "org-second", OrganizationName: "Second Org"}
	if _, err := e.sched.ImportLogin(ctx, e.member.ID, "claude", "second", nil, second, true); err != nil {
		t.Fatalf("a dry run = %v, want it would add", err)
	}
	if stored, err := e.logins.List(e.member.ID); err != nil || len(stored) != 0 {
		t.Fatalf("a dry run left %+v, %v", stored, err)
	}
	login, err := e.sched.ImportLogin(ctx, e.member.ID, "claude", "second", []byte(addedLoginFile), second, false)
	if err != nil {
		t.Fatal(err)
	}
	logins, err := e.db.ListAgentLogins(ctx, e.member.ID, "claude")
	if err != nil || len(logins) != 2 || logins[0].ID != domain.DefaultLogin || logins[1].ID != login.ID || logins[1].Shared || logins[1].Name != "second" {
		t.Fatalf("logins = %+v, %v; want the default login, then %q off for shares", logins, err, "second")
	}
	recorded, err := e.logins.Identity(e.member.ID, "claude", login.ID)
	if want := (memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max", Email: second.Email, OrganizationID: second.OrganizationID, OrganizationName: second.OrganizationName}); err != nil || recorded != want {
		t.Fatalf("recorded %+v, %v; want %+v", recorded, err, want)
	}
	dir, err := e.logins.Path(e.member.ID, "claude", login.ID)
	if err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(filepath.Join(dir, memberhome.LoginCredentials)); readErr != nil || string(data) != addedLoginFile {
		t.Fatalf("the login's credentials = %q, %v", data, readErr)
	}

	for name, tc := range map[string]struct {
		name     string
		recorded memberhome.LoginIdentity
	}{
		"its name":                 {"second", memberhome.LoginIdentity{Email: "ada@third.example.test", OrganizationID: "org-third"}},
		"the default's account":    {"third", memberhome.LoginIdentity{Email: "ada@example.test", OrganizationID: "org-default"}},
		"an added login's account": {"third", second},
	} {
		for _, dry := range []bool{true, false} {
			if _, err = e.sched.ImportLogin(ctx, e.member.ID, "claude", tc.name, []byte(addedLoginFile), tc.recorded, dry); !errors.Is(err, ErrLoginKept) {
				t.Errorf("a login with %s (dry run %v) = %v, want ErrLoginKept", name, dry, err)
			}
		}
	}
	if _, err = e.sched.ImportLogin(ctx, e.member.ID, "claude", "console", []byte(`{"claudeAiOauth":{"scopes":["user:inference"]}}`), memberhome.LoginIdentity{}, false); err == nil {
		t.Fatal("bytes with no subscription sign-in were added")
	}
	if logins, err = e.db.ListAgentLogins(ctx, e.member.ID, "claude"); err != nil || len(logins) != 2 {
		t.Fatalf("logins = %+v, %v; want only the two", logins, err)
	}
	if stored, err := e.logins.List(e.member.ID); err != nil || len(stored) != 1 || stored[0].ID != login.ID {
		t.Fatalf("login directories = %+v, %v; want only %s", stored, err, login.ID)
	}
	if data, _ := os.ReadFile(filepath.Join(e.home, ".claude", ".credentials.json")); string(data) != defaultLoginFile {
		t.Fatalf("the default login was touched: %q", data)
	}
}

// A home is in use while any session mounts it, whatever login the session
// spends: one on an added login and one on a teammate's account mount it as
// much as one on the default login. A teammate's session on the member's
// default login uses the member's login, not their home.
func TestHomeInUseCountsEverySessionOnTheHome(t *testing.T) {
	e := newLoginShareEnv(t)
	ctx := t.Context()
	work := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
	onAdded := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: work.Login, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	borrowed := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.owner.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	startScheduler(t, e.sched)
	waitFor(t, "recovery", func() bool {
		select {
		case <-e.sched.recoveryReady:
			return true
		default:
			return false
		}
	})
	for _, r := range []*domain.Run{onAdded, borrowed} {
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	inUse, err := e.sched.HomeInUse(ctx, e.member.ID)
	if err != nil || len(inUse) != 2 || inUse[onAdded.ID] != e.member.ID || inUse[borrowed.ID] != e.member.ID {
		t.Fatalf("Ada's home is in use by %v, %v; want her sessions on her added login and on Grace's account", inUse, err)
	}
	inUse, err = e.sched.HomeInUse(ctx, e.owner.ID)
	if err != nil || len(inUse) != 1 || inUse[borrowed.ID] != e.member.ID {
		t.Fatalf("Grace's home and default login are in use by %v, %v; want Ada's session on her account alone", inUse, err)
	}
}
