package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", false, func(domain.AgentLogin) { t.Error("a cancelled sign-in reported a login added") })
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
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", false, func(domain.AgentLogin) { t.Error("a cancelled sign-in reported a login added") })
	if err != nil {
		t.Fatal(err)
	}
	dir, saved := e.startSaving(t, id)
	<-saved
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) || e.rt.byName("login-"+string(id)) != nil {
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
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", false, func(l domain.AgentLogin) { added = append(added, l) })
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

// A sign-in whose transcript cannot be removed adds nothing and keeps its
// directory, through which a later reconcile removes the transcript; a
// reconcile that fails to remove it too keeps the directory.
func TestASignInWhoseTranscriptStaysAddsNothing(t *testing.T) {
	e := newSignInEnv(t)
	var dir string
	id, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
		dir, _ = e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		e.pty.mu.Lock()
		e.pty.removeTranscriptErr = errors.New("test: transcript unavailable")
		e.pty.mu.Unlock()
	})
	if err == nil || !strings.Contains(err.Error(), "its terminal transcript could not be removed") {
		t.Fatalf("sign-in error = %v; want the kept transcript named", err)
	}
	if logins, _ := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); len(logins) != 0 {
		t.Fatalf("logins = %+v; want none added", logins)
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("the directory of a sign-in whose transcript stays: %v; want it kept", statErr)
	}
	if err := e.sched.ReconcileLogins(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "test: transcript unavailable") {
		t.Fatalf("reconcile while the transcript stays = %v; want its failure", err)
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("the directory after a reconcile that kept the transcript: %v; want it kept", statErr)
	}
	e.pty.mu.Lock()
	e.pty.removeTranscriptErr = nil
	e.pty.mu.Unlock()
	if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	removed := slices.Contains(e.pty.removedTranscripts, ptyhost.LoginSignInSession(e.member.ID, id))
	e.pty.mu.Unlock()
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) || !removed {
		t.Fatalf("after reconcile: directory %v, transcript removed %v; want both gone", statErr, removed)
	}
}

// A sign-in whose cleanup ran out of time while the runtime failed to
// answer a removal it went on to finish keeps its directory, a cancel names
// what was left, and the next reconcile removes the transcript.
func TestASignInWhoseCleanupRanOutOfTimeKeepsItsDirectory(t *testing.T) {
	e := newSignInEnv(t)
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
		return newSignInAttachment(), nil
	}
	e.rt.mu.Unlock()
	if _, err = e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); err != nil {
		t.Fatal(err)
	}
	dir, err := e.logins.Path(e.member.ID, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New("test: destroy timed out")
	e.rt.destroyHook = func(cid runtime.ID) {
		e.rt.mu.Lock()
		delete(e.rt.containers, cid)
		e.rt.mu.Unlock()
	}
	e.rt.mu.Unlock()
	e.sched.mu.Lock()
	sign := e.sched.loginSignIns[id]
	e.sched.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	e.sched.endLoginSignIn(sign, domain.AgentLogin{}, e.sched.cleanUpSignIn(ctx, sign))
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err == nil || !strings.Contains(err.Error(), "its container could not be removed") {
		t.Fatalf("cancel = %v; want the kept container named", err)
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("the directory of a sign-in whose container may live: %v; want it kept", statErr)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = nil
	e.rt.mu.Unlock()
	if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	removed := slices.Contains(e.pty.removedTranscripts, ptyhost.LoginSignInSession(e.member.ID, id))
	e.pty.mu.Unlock()
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) || !removed {
		t.Fatalf("after reconcile: directory %v, transcript removed %v; want both gone", statErr, removed)
	}
}
