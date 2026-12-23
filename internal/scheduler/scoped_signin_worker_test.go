package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type workerSignInCall struct {
	op      string
	member  domain.MemberID
	attempt domain.LoginID
	key     string
}

type workerSignInVM struct {
	id  runtime.ID
	key string
}

// fakeWorkerSignIns is fakeWorkerSessions that also runs sign-ins: their
// VMs are the fake runtime's, which reaches them by ID.
type fakeWorkerSignIns struct {
	*fakeWorkerSessions
	rt *fakeRuntime

	mu      sync.Mutex
	calls   []workerSignInCall
	vms     map[domain.LoginID]workerSignInVM
	spec    runtime.Spec
	expires time.Time
	// starting runs as each StartSignIn begins. startErr is what one
	// answers though its VM runs.
	starting func()
	startErr error
	// removing answers each RemoveSignIn it fails in the worker's place.
	removing func(attempt domain.LoginID) error
}

func (f *fakeWorkerSignIns) StartSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, spec runtime.Spec, expires time.Time) (runtime.ID, error) {
	f.mu.Lock()
	f.calls = append(f.calls, workerSignInCall{"start", member, attempt, spec.CreationKey})
	f.spec, f.expires = spec, expires
	starting, startErr := f.starting, f.startErr
	f.mu.Unlock()
	if starting != nil {
		starting()
	}
	id, err := f.rt.Create(ctx, spec)
	if err != nil {
		return "", err
	}
	if err = f.rt.Start(ctx, id); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[attempt] = workerSignInVM{id, spec.CreationKey}
	if startErr != nil {
		return "", startErr
	}
	return id, nil
}

func (f *fakeWorkerSignIns) RemoveSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, creationKey string) error {
	f.mu.Lock()
	f.calls = append(f.calls, workerSignInCall{"remove", member, attempt, creationKey})
	removing := f.removing
	f.mu.Unlock()
	if removing != nil {
		if err := removing(attempt); err != nil {
			return err
		}
	}
	var gone []runtime.ID
	f.mu.Lock()
	for id, vm := range f.vms {
		if vm.key == creationKey && (attempt == "" || attempt == id) {
			gone = append(gone, vm.id)
			delete(f.vms, id)
		}
	}
	f.mu.Unlock()
	for _, id := range gone {
		if err := f.rt.Destroy(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeWorkerSignIns) failRemovals(removing func(attempt domain.LoginID) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removing = removing
}

func (f *fakeWorkerSignIns) called() []workerSignInCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// removals is how often RemoveSignIn was called for attempt.
func (f *fakeWorkerSignIns) removals(attempt domain.LoginID) int {
	n := 0
	for _, c := range f.called() {
		if c.op == "remove" && c.attempt == attempt {
			n++
		}
	}
	return n
}

func (f *fakeWorkerSignIns) starts() int {
	n := 0
	for _, c := range f.called() {
		if c.op == "start" {
			n++
		}
	}
	return n
}

func (f *fakeWorkerSignIns) running(attempt domain.LoginID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.vms[attempt]
	return ok
}

// newSignInEnvOn is newScopedSignInEnv on a server whose WorkerSessions
// is workers.
func newSignInEnvOn(t *testing.T, workers func(*fakeRuntime) WorkerSessions) *signInEnv {
	t.Helper()
	e := newScopedSignInEnv(t)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.cfg.WorkerSessions = workers(e.rt)
	e.sched = e.newScheduler(t, vmFakeRuntime{e.rt}, e.pty)
	return e
}

func newWorkerSignInEnv(t *testing.T) (*signInEnv, *fakeWorkerSignIns) {
	t.Helper()
	var workers *fakeWorkerSignIns
	e := newSignInEnvOn(t, func(rt *fakeRuntime) WorkerSessions {
		workers = &fakeWorkerSignIns{fakeWorkerSessions: &fakeWorkerSessions{}, rt: rt, vms: map[domain.LoginID]workerSignInVM{}}
		return workers
	})
	return e, workers
}

func (e *signInEnv) sandboxesMade() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return e.rt.seq
}

func (e *signInEnv) sandboxesLeft() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return len(e.rt.containers)
}

func (e *signInEnv) signInHome() string {
	return filepath.Join(e.sched.scratchRoot(), signInScratchTag+string(e.member.ID))
}

func (e *signInEnv) beginDefault(t *testing.T) domain.LoginID {
	t.Helper()
	id, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// startOpen starts the reserved sign-in id, whose command runs until its
// VM goes.
func (e *signInEnv) startOpen(t *testing.T, id domain.LoginID) {
	t.Helper()
	att := newSignInAttachment()
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
		return att, nil
	}
	e.rt.destroyHook = func(runtime.ID) { _ = att.Close() }
	e.rt.mu.Unlock()
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); err != nil {
		t.Fatal(err)
	}
}

func received[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	select {
	case v := <-from:
		return v
	case <-time.After(waitTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func agedHome(t *testing.T, home string) {
	t.Helper()
	writeHomeFile(t, home, ".claude/.credentials.json", workLogin)
	old := time.Now().Add(-2 * scratchOrphanAge)
	if err := os.Chtimes(home, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestADefaultSignInRunsOnAWorker(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	begun := time.Now()
	login, layer, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
	})
	if err != nil {
		t.Fatal(err)
	}
	if login.ID != domain.DefaultLogin || e.defaultLogin(t) != addedLoginFile {
		t.Fatalf("login = %+v, saved as %s; want the default login the sign-in saved", login, e.defaultLogin(t))
	}
	id := domain.LoginID(strings.TrimPrefix(workers.spec.Name, "login-"))
	key := defaultSignInCreationKey(e.member.ID)
	want := []workerSignInCall{{"remove", e.member.ID, "", key}, {"start", e.member.ID, id, key}, {"remove", e.member.ID, id, key}}
	if got := workers.called(); !slices.Equal(got, want) {
		t.Fatalf("the workers were asked %+v; want %+v", got, want)
	}
	if made := e.sandboxesMade(); made != 1 {
		t.Fatalf("%d sandboxes were made; want the worker's alone", made)
	}
	const whole = loginSignInProvision + loginSignInTimeout
	if workers.expires.Before(begun.Add(whole)) || workers.expires.After(time.Now().Add(whole)) {
		t.Fatalf("the VM expires at %s; want %s after its start", workers.expires, whole)
	}
	if _, ok := workers.spec.Env[envname.New(coordtransport.RoleCardEnv)]; !ok {
		t.Fatal("the worker's spec lacks the names every sandbox gets")
	}
	if len(workers.askedOf()) != 0 {
		t.Fatal("the sign-in was taken for a session")
	}
	if _, err = os.Lstat(layer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the sign-in's home after it ended: %v; want it gone", err)
	}
}

// Workers that take sessions but no sign-ins change nothing of a sign-in.
func TestADefaultSignInStaysOnAServerWhoseWorkersRunNone(t *testing.T) {
	sessions := &fakeWorkerSessions{machine: "worker-a"}
	e := newSignInEnvOn(t, func(*fakeRuntime) WorkerSessions { return sessions })
	if _, _, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
	}); err != nil {
		t.Fatal(err)
	}
	if made := e.sandboxesMade(); made != 1 || e.defaultLogin(t) != addedLoginFile || len(sessions.askedOf()) != 0 {
		t.Fatalf("%d sandboxes, default login %s; want one of this server's and the login it saved", made, e.defaultLogin(t))
	}
	if refusal := e.sched.AddedLoginsRefusal(t.Context(), e.member.ID, "claude"); refusal != "" {
		t.Fatalf("an added login is refused: %q", refusal)
	}
	if sandbox, refusal := e.sched.DefaultSignIn(t.Context(), e.member.ID, "codex"); !sandbox || refusal != "" {
		t.Fatalf("codex signs in in a sandbox: %v, refused with %q; want a sandbox", sandbox, refusal)
	}
}

func TestEveryOtherSignInIsRefusedWhereTheyRunOnWorkers(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	ctx, member := t.Context(), e.member.ID
	const added = domain.LoginID("lgn-added00000")
	if _, err := e.logins.Add(member, "claude", added); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, Agent: "claude", ID: added, Name: "added", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	const only = "only for the default Claude Code login"
	for name, tc := range map[string]struct {
		begin func() error
		want  string
	}{
		"a new login": {func() error {
			_, err := e.sched.BeginLoginSignIn(ctx, member, "claude", "work", false, false, nil)
			return err
		}, only},
		"an added login again": {func() error {
			_, err := e.sched.BeginLoginReplace(ctx, member, "claude", added, false, nil)
			return err
		}, only},
		"the default login with Console": {func() error {
			_, err := e.sched.BeginLoginReplace(ctx, member, "claude", domain.DefaultLogin, true, nil)
			return err
		}, only},
		"the default Codex login": {func() error {
			_, err := e.sched.BeginLoginReplace(ctx, member, "codex", domain.DefaultLogin, false, nil)
			return err
		}, only},
		"a Codex API key": {func() error {
			_, err := e.sched.SignInCodexKey(ctx, member, "key", "", "fixture-key")
			return err
		}, ""},
	} {
		if err := tc.begin(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v; want it refused with %q", name, err, tc.want)
		}
	}
	if sandbox, refusal := e.sched.DefaultSignIn(ctx, member, "claude"); !sandbox || refusal != "" {
		t.Errorf("claude signs in in a sandbox: %v, refused with %q; want a sandbox", sandbox, refusal)
	}
	if sandbox, refusal := e.sched.DefaultSignIn(ctx, member, "codex"); sandbox || !strings.Contains(refusal, only) {
		t.Errorf("codex signs in in a sandbox: %v, refused with %q; want it refused", sandbox, refusal)
	}
	// The added login the member has still starts their sessions.
	if refusal := e.sched.AddedLoginsRefusal(ctx, member, "claude"); refusal != "" {
		t.Errorf("sessions on an added login are refused with %q; want them allowed", refusal)
	}
	e.sched.cfg.ScopedSessions = false
	if sandbox, refusal := e.sched.DefaultSignIn(ctx, member, "claude"); sandbox || !strings.Contains(refusal, "needs scoped sessions") {
		t.Errorf("without scoped sessions: sandbox %v, refused with %q; want it refused", sandbox, refusal)
	}
	if len(workers.called()) != 0 || e.sandboxesMade() != 0 || len(e.sched.loginSignIns) != 0 {
		t.Fatalf("the workers were asked %+v, %d sandboxes made, %d sign-ins reserved; want none", workers.called(), e.sandboxesMade(), len(e.sched.loginSignIns))
	}
}

// A sign-in cancelled while its worker starts it is removed again once
// the start answers, and one cancelled before is never started.
func TestCancellingASignInAWorkerIsStarting(t *testing.T) {
	for name, asked := range map[string]bool{"before the worker is asked": false, "while the worker starts it": true} {
		t.Run(name, func(t *testing.T) {
			e, workers := newWorkerSignInEnv(t)
			reached, held := make(chan struct{}, 1), make(chan struct{})
			release := sync.OnceFunc(func() { close(held) })
			defer release()
			hold := func() {
				reached <- struct{}{}
				<-held
			}
			if asked {
				workers.starting = hold
			} else {
				workers.failRemovals(func(attempt domain.LoginID) error {
					if attempt == "" {
						hold()
					}
					return nil
				})
			}
			e.rt.mu.Lock()
			e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
				t.Error("a cancelled sign-in opened its terminal")
				return nil, errors.New("test: no terminal")
			}
			e.rt.mu.Unlock()
			id := e.beginDefault(t)
			started, cancelled := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24)
				started <- err
			}()
			received(t, "the worker to be asked", reached)
			go func() { cancelled <- e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id) }()
			waitFor(t, "the cancel", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.loginSignIns[id].cancelled != nil
			})
			if asked {
				waitFor(t, "the cancel's removal", func() bool { return workers.removals(id) == 1 })
			}
			release()
			if err := received(t, "the start", started); err == nil || !strings.Contains(err.Error(), "the sign-in was cancelled") {
				t.Fatalf("start = %v; want it cancelled", err)
			}
			if err := received(t, "the cancel's answer", cancelled); err != nil {
				t.Fatal(err)
			}
			starts, removals := 0, 0
			if asked {
				starts, removals = 1, 2
			}
			if workers.starts() != starts || workers.removals(id) != removals || e.sandboxesLeft() != 0 {
				t.Fatalf("the workers were asked %+v, %d VMs left; want %d starts, %d removals of the attempt and none left", workers.called(), e.sandboxesLeft(), starts, removals)
			}
			if got := e.defaultLogin(t); got != defaultLoginFile {
				t.Fatalf("the default login = %s; want it unchanged", got)
			}
		})
	}
}

// A removal names its own attempt, so one that comes late leaves the
// member's next sign-in alone.
func TestALateRemovalLeavesTheNextSignInOnAWorker(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	if _, _, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
	}); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	var first *loginSignIn
	for _, sign := range e.sched.loginSignIns {
		first = sign
	}
	e.sched.mu.Unlock()
	next := e.beginDefault(t)
	e.startOpen(t, next)
	if err := e.sched.removeSignIn(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if !workers.running(next) {
		t.Fatal("a late removal of the first sign-in took the next one's VM")
	}
	writeHomeFile(t, e.signInHome(), ".claude/.credentials.json", workLogin)
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", next); err != nil {
		t.Fatal(err)
	}
	if workers.running(next) || e.defaultLogin(t) != addedLoginFile {
		t.Fatalf("after the cancel: VM running %v, default login %s; want it gone and the first sign-in's login", workers.running(next), e.defaultLogin(t))
	}
}

// A start that fails says nothing of the VM, so the attempt is removed.
func TestAWorkerStartOfUnknownOutcomeIsRemoved(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	workers.startErr = errors.New("test: the worker did not answer")
	id := e.beginDefault(t)
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); !errors.Is(err, workers.startErr) {
		t.Fatalf("start = %v; want the worker's error", err)
	}
	if workers.removals(id) != 1 || e.sandboxesLeft() != 0 {
		t.Fatalf("the workers were asked %+v, %d VMs left; want the attempt removed", workers.called(), e.sandboxesLeft())
	}
	if _, err := e.sched.LoginSignInResult(t.Context(), e.member.ID, "claude", id); !errors.Is(err, workers.startErr) {
		t.Fatalf("result = %v; want the worker's error", err)
	}
	if made := e.sandboxesMade(); made != 1 {
		t.Fatalf("%d sandboxes were made; want no second one on this server", made)
	}
}

// While a worker cannot confirm a removal, the sign-in's login is not
// saved, no other one starts, and the emptied home stays to find the VM by.
func TestAnUnconfirmedRemovalHoldsTheNextSignIn(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	first := e.beginDefault(t)
	e.startOpen(t, first)
	home := e.signInHome()
	writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
	lost := errors.New("test: the worker did not answer")
	workers.failRemovals(func(domain.LoginID) error { return lost })
	keptEmpty := func(when string) {
		t.Helper()
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
			t.Fatalf("the home %s holds %v, %v; want it kept, and empty", when, entries, err)
		}
	}

	e.sched.mu.Lock()
	sign := e.sched.loginSignIns[first]
	e.sched.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	e.sched.endLoginSignIn(sign, domain.AgentLogin{}, e.sched.cleanUpSignIn(ctx, sign))
	if _, err := e.sched.LoginSignInResult(t.Context(), e.member.ID, "claude", first); !errors.Is(err, lost) {
		t.Fatalf("result = %v; want the unconfirmed removal", err)
	}
	keptEmpty("after the first sign-in")

	second := e.beginDefault(t)
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, second, 80, 24); !errors.Is(err, lost) {
		t.Fatalf("the next start = %v; want it refused", err)
	}
	if workers.starts() != 1 || !workers.running(first) {
		t.Fatalf("the workers were asked %+v; want no second start", workers.called())
	}
	keptEmpty("after the refused start")
	if got := e.defaultLogin(t); got != defaultLoginFile {
		t.Fatalf("the default login = %s; want it unchanged", got)
	}

	workers.failRemovals(nil)
	if _, _, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", workLogin)
	}); err != nil {
		t.Fatal(err)
	}
	if workers.running(first) || e.sandboxesLeft() != 0 || e.defaultLogin(t) != workLogin {
		t.Fatalf("%d VMs left, default login %s; want none and the last sign-in's", e.sandboxesLeft(), e.defaultLogin(t))
	}
}

// The sweep after a restart removes the VM a sign-in left before its
// transcript and home, and keeps both until the removal is confirmed. A
// home named for an added login is no member's to ask the workers about.
func TestARestartedServerRemovesTheSignInItLeftOnAWorker(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	const left = domain.LoginID("lgn-left000000")
	key := defaultSignInCreationKey(e.member.ID)
	spec := runtime.Spec{Name: "login-left", Image: "busybox:1.36", Command: []string{"sleep"}, CreationKey: key}
	if _, err := workers.StartSignIn(t.Context(), e.member.ID, left, spec, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	home, added := e.signInHome(), filepath.Join(e.sched.scratchRoot(), signInScratchTag+"lgn-added00000")
	agedHome(t, home)
	agedHome(t, added)
	e.pty.mu.Lock()
	e.pty.leftSignIns = []domain.LoginID{left}
	e.pty.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.sched = e.newScheduler(t, vmFakeRuntime{e.rt}, e.pty)
	transcripts := func() []ptyhost.SessionKey {
		e.pty.mu.Lock()
		defer e.pty.mu.Unlock()
		return slices.Clone(e.pty.removedTranscripts)
	}

	workers.failRemovals(func(domain.LoginID) error { return errors.New("test: the worker did not answer") })
	e.sched.sweepScratch(t.Context())
	if _, err := os.Stat(filepath.Join(home, ".claude/.credentials.json")); err != nil || !workers.running(left) || len(transcripts()) != 0 {
		t.Fatalf("after an unconfirmed removal: home %v, transcripts removed %v; want both kept", err, transcripts())
	}
	if _, err := os.Lstat(added); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the home of an added login's sign-in: %v; want it gone", err)
	}

	workers.failRemovals(nil)
	e.sched.sweepScratch(t.Context())
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) || workers.running(left) {
		t.Fatalf("after the sweep: home %v, VM running %v; want both gone", err, workers.running(left))
	}
	if want := []ptyhost.SessionKey{ptyhost.LoginSignInSession(e.member.ID, left)}; !slices.Equal(transcripts(), want) {
		t.Fatalf("transcripts removed: %v; want %v", transcripts(), want)
	}
	sweep := workerSignInCall{"remove", e.member.ID, "", key}
	if got := workers.called()[1:]; !slices.Equal(got, []workerSignInCall{sweep, sweep}) {
		t.Fatalf("the sweeps asked the workers %+v; want %+v twice", got, sweep)
	}
	e.beginDefault(t)
}

// The sweep's removal takes any VM under the member's key, so it never
// overlaps a sign-in of theirs.
func TestASweepAndASignInOnAWorkerNeverOverlap(t *testing.T) {
	e, workers := newWorkerSignInEnv(t)
	home := e.signInHome()
	agedHome(t, home)
	reached, held := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	defer release()
	workers.failRemovals(func(domain.LoginID) error {
		reached <- struct{}{}
		<-held
		return nil
	})
	swept := make(chan struct{}, 1)
	go func() {
		e.sched.sweepScratch(t.Context())
		swept <- struct{}{}
	}()
	received(t, "the sweep to ask the workers", reached)
	if _, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "being removed") {
		t.Fatalf("a sign-in during the sweep = %v; want it refused", err)
	}
	release()
	received(t, "the sweep", swept)
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the home after the sweep: %v; want it gone", err)
	}

	workers.failRemovals(nil)
	id := e.beginDefault(t)
	e.startOpen(t, id)
	agedHome(t, home)
	asked := workers.removals("")
	e.sched.sweepScratch(t.Context())
	if _, err := os.Lstat(home); err != nil || !workers.running(id) || workers.removals("") != asked {
		t.Fatalf("a sweep during a sign-in: home %v, VM running %v; want both kept and no worker asked", err, workers.running(id))
	}
	if err := e.sched.CancelLoginSignIn(t.Context(), e.member.ID, "claude", id); err != nil {
		t.Fatal(err)
	}
}

// A reservation that ends before its terminal opens never took the home
// over, so the one an unconfirmed removal kept stays for the sweep.
func TestAnUnopenedSignInKeepsTheHomeAnEarlierOneLeft(t *testing.T) {
	for name, interrupt := range map[string]func(*signInEnv, domain.LoginID) error{
		"cancelled": func(e *signInEnv, id domain.LoginID) error {
			return e.sched.CancelLoginSignIn(e.t.Context(), e.member.ID, "claude", id)
		},
		"expired": func(e *signInEnv, id domain.LoginID) error {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			e.sched.loginSignIns[id].timer.Reset(0)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, workers := newWorkerSignInEnv(t)
			first := e.beginDefault(t)
			e.startOpen(t, first)
			workers.failRemovals(func(domain.LoginID) error { return errors.New("test: the worker did not answer") })
			e.sched.mu.Lock()
			sign := e.sched.loginSignIns[first]
			e.sched.mu.Unlock()
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			e.sched.endLoginSignIn(sign, domain.AgentLogin{}, e.sched.cleanUpSignIn(ctx, sign))
			home := e.signInHome()
			if _, err := os.Lstat(home); err != nil {
				t.Fatalf("the home after the unconfirmed removal: %v; want it kept", err)
			}

			second := e.beginDefault(t)
			if err := interrupt(e, second); err != nil {
				t.Fatal(err)
			}
			resultCtx, stop := context.WithTimeout(t.Context(), waitTimeout)
			defer stop()
			if _, err := e.sched.LoginSignInResult(resultCtx, e.member.ID, "claude", second); err == nil || resultCtx.Err() != nil {
				t.Fatalf("the unopened sign-in's result = %v; want it ended", err)
			}
			if _, err := os.Lstat(home); err != nil {
				t.Fatalf("the home after the unopened sign-in ended: %v; want it kept", err)
			}
			if !workers.running(first) || workers.starts() != 1 {
				t.Fatalf("the workers were asked %+v; want the first VM alone, still there", workers.called())
			}

			workers.failRemovals(nil)
			old := time.Now().Add(-2 * scratchOrphanAge)
			if err := os.Chtimes(home, old, old); err != nil {
				t.Fatal(err)
			}
			e.sched.sweepScratch(t.Context())
			if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) || workers.running(first) {
				t.Fatalf("after the sweep: home %v, VM running %v; want both gone", err, workers.running(first))
			}
		})
	}
}
