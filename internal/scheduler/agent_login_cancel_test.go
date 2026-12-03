package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// startSaving starts the reserved sign-in id with a stand-in command that
// saves a login as soon as it runs and ends only when its container goes.
func (e *signInEnv) startSaving(t *testing.T, id domain.LoginID) (dir string, saved chan struct{}) {
	t.Helper()
	dir, err := e.logins.Path(e.member.ID, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	saved = make(chan struct{})
	att := newSignInAttachment()
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		close(saved)
		return att, nil
	}
	e.rt.destroyHook = func(runtime.ID) { _ = att.Close() }
	e.rt.mu.Unlock()
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); err != nil {
		t.Fatal(err)
	}
	return dir, saved
}

// A sign-in is listed while it runs, by its member only; cancelled before
// its terminal opened, it ends at once, cannot be opened, and leaves
// nothing.
func TestCancellingASignInThatNeverOpened(t *testing.T) {
	e := newSignInEnv(t)
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", func(domain.AgentLogin) { t.Error("a cancelled sign-in reported a login added") })
	if err != nil {
		t.Fatal(err)
	}
	running := e.sched.RunningLoginSignIn(e.member.ID, "claude")
	if running == nil || running.LoginID != string(id) || running.Name != "work" || time.Until(running.EndsAt) < 9*time.Minute || time.Until(running.EndsAt) > loginSignInOpenWithin {
		t.Fatalf("running sign-in = %+v; want work, ending within ten minutes", running)
	}
	if other := e.sched.RunningLoginSignIn("mem-other", "claude"); other != nil {
		t.Fatalf("another member sees %+v", other)
	}
	if err := e.sched.CancelLoginSignIn(t.Context(), "mem-other", "claude", id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another member cancelling: %v; want not found", err)
	}
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err != nil {
		t.Fatal(err)
	}
	if running := e.sched.RunningLoginSignIn(e.member.ID, "claude"); running != nil {
		t.Fatalf("running sign-in after cancel = %+v; want none", running)
	}
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("opening a cancelled sign-in: %v; want it ended", err)
	}
	if _, err := e.sched.LoginSignInResult(t.Context(), e.member.ID, "claude", id); err == nil || err.Error() != "the sign-in was cancelled; nothing was added" {
		t.Fatalf("result = %v; want cancelled", err)
	}
	if _, err := os.Lstat(e.logins.Root()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("logins after a cancel before opening: %v; want none", err)
	}
}

// A running sign-in cancelled after the agent saved its login adds nothing:
// its container and directory go before cancel returns.
func TestCancellingARunningSignInAddsNothing(t *testing.T) {
	e := newSignInEnv(t)
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", func(domain.AgentLogin) { t.Error("a cancelled sign-in reported a login added") })
	if err != nil {
		t.Fatal(err)
	}
	dir, saved := e.startSaving(t, id)
	<-saved
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) || e.rt.byName("aether-login-"+string(id)) != nil {
		t.Fatalf("after cancel: directory %v; want it and the container gone", err)
	}
	if logins, _ := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); len(logins) != 0 {
		t.Fatalf("logins = %+v; want none added", logins)
	}
	if _, err := e.sched.LoginSignInResult(t.Context(), e.member.ID, "claude", id); err == nil || err.Error() != "the sign-in was cancelled; nothing was added" {
		t.Fatalf("result = %v; want cancelled", err)
	}
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err != nil {
		t.Fatalf("cancelling it again: %v; want nothing to do", err)
	}
}

// Cancelling a sign-in that already added its login removes nothing and
// says so; the login was reported added once.
func TestCancellingAFinishedSignInKeepsItsLogin(t *testing.T) {
	e := newSignInEnv(t)
	var added []domain.AgentLogin
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", func(l domain.AgentLogin) { added = append(added, l) })
	if err != nil {
		t.Fatal(err)
	}
	e.startSaving(t, id)
	if err = e.sched.removeByCreationKey(t.Context(), loginSignInCreationKey(id)); err != nil {
		t.Fatal(err)
	}
	login, err := e.sched.LoginSignInResult(t.Context(), e.member.ID, "claude", id)
	if err != nil || login.ID != id {
		t.Fatalf("result = %+v, %v; want work added", login, err)
	}
	if len(added) != 1 || added[0].ID != id || added[0].Name != "work" {
		t.Fatalf("reported added %+v; want work once", added)
	}
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), `added login "work"; remove that login to undo it`) {
		t.Fatalf("cancel after it added = %v; want refused", err)
	}
	if logins, _ := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); len(logins) != 2 {
		t.Fatalf("logins = %+v; want default and work", logins)
	}
}
