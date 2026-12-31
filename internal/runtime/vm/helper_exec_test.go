package vm

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/devexec"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestAHelpersRuntimeIDNamesItsVMAndItsLife(t *testing.T) {
	ref := guest.HelperRef{Run: "run-b", Generation: 3, Incarnation: "life"}
	id := HelperID("run-a", ref)
	place, ok := helperPlace(id)
	if !ok || place.key != "run-a" || place.helper != ref || place.id != id {
		t.Fatalf("helperPlace(%s) = %+v, %v", id, place, ok)
	}
	if _, isVM := vmKey(id); isVM {
		t.Fatalf("%s reads as a VM's ID", id)
	}
	for _, other := range []runtime.ID{"vm-run-a", "run-a", helperIDPrefix + "run-a/run-b/3", helperIDPrefix + "run-a//3/life", helperIDPrefix + "run-a/run-b/x/life"} {
		if _, ok := helperPlace(other); ok {
			t.Errorf("%s reads as a helper's ID", other)
		}
	}
}

// A guest that reaches a helper's sockets is asked for the supervisor of a
// helper's command, and for a socket the server dials, by the helper's
// name, and never for one in the VM's own view.
func TestASocketOfAHelperIsReachedInTheHelper(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	g.mu.Lock()
	g.sockets, g.helperSockets = true, true
	g.mu.Unlock()
	r := &Runtime{vms: h.engine}
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	m, err := r.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	managed := len(g.helperConnects)
	g.mu.Unlock()
	conn, err := r.DialSocket(t.Context(), id, devexec.ControlSocket("acp-1"))
	if err != nil {
		t.Fatalf("dial a socket of the helper: %v", err)
	}
	_ = conn.Close()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.helperConnects) != managed+1 {
		t.Fatalf("%d connects in the helper after a dial, want one more than %d", len(g.helperConnects), managed)
	}
	if len(g.helperConnects) == 0 || g.connects != len(g.helperConnects) || slices.ContainsFunc(g.helperConnects, func(got guest.HelperRef) bool { return got != ref }) {
		t.Fatalf("%d connects, of which in a helper: %+v; want every one in %+v", g.connects, g.helperConnects, ref)
	}
}

// A command started for a helper runs in that helper, as do the processes
// that ask its supervisor where the guest reaches no socket of a helper:
// it is never asked to connect to the supervisor's socket, which it would
// look for in the VM's own view.
func TestACommandOfAHelperRunsInTheHelper(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	g.mu.Lock()
	g.sockets = true
	g.mu.Unlock()
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	place, _ := helperPlace(HelperID("run-a", ref))
	if err := (&Runtime{vms: h.engine}).StartHelperMain(t.Context(), place.id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	m, err := h.engine.startExecIn(t.Context(), place, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Identity(); got.ContainerID != place.id || got.User != "0" {
		t.Fatalf("identity = %+v, want the helper's runtime ID and user 0", got)
	}
	if _, err = h.engine.recoverExecIn(t.Context(), place, m.Identity()); err != nil {
		t.Fatalf("recover the helper's command: %v", err)
	}
	if _, err = m.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.connects != 0 {
		t.Errorf("the guest was asked %d times to connect to a socket of a helper's command", g.connects)
	}
	if len(g.procs) < 2 {
		t.Fatalf("processes = %d, want the supervisor and the processes that asked it", len(g.procs))
	}
	for id, p := range g.procs {
		if id != guest.MainID && p.spec.Helper != ref {
			t.Errorf("process %s runs in %+v, want the helper %+v", id, p.spec.Helper, ref)
		}
	}
}

// A server that starts later gives a helper's processes the environment the
// helper started with. Once the helper is forgotten, or where no server
// kept its environment, no process of it starts: none gets the VM's
// environment, which names the session.
func TestAHelpersEnvironmentOutlivesTheServerThatStartedIt(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := (&Runtime{vms: h.engine}).StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	later := &Runtime{vms: h.newEngine(filepath.Dir(h.engine.root))}
	env := func(key string) []string {
		t.Helper()
		if _, err := later.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: key}); err != nil {
			t.Fatal(err)
		}
		g := h.guest("run-a")
		g.mu.Lock()
		defer g.mu.Unlock()
		for pid, p := range g.procs {
			if pid != guest.MainID && pid != helperMainID(ref) && slices.Contains(p.spec.Argv, "keeper") {
				got := p.spec.Env
				delete(g.procs, pid)
				return got
			}
		}
		t.Fatal("the guest started no keeper")
		return nil
	}
	if got := env("acp-1"); !slices.Contains(got, "CLOUDFIELD_RUN_ID=run-b") {
		t.Fatalf("a later server started the helper's process with %v, want the helper's CLOUDFIELD_RUN_ID=run-b", got)
	}
	if kept, err := later.HelperEnvKept(id); err != nil || !kept {
		t.Fatalf("the helper's environment is kept = %v, %v; want it kept", kept, err)
	}
	if err := later.ForgetHelper(id); err != nil {
		t.Fatal(err)
	}
	if kept, err := later.HelperEnvKept(id); err != nil || kept {
		t.Fatalf("a forgotten helper's environment is kept = %v, %v; want it gone", kept, err)
	}
	if _, err := later.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-2"}); !errors.Is(err, ErrNoHelperEnv) {
		t.Fatalf("a process of a helper with no environment kept: %v, want it refused", err)
	}
}

// Every process of a helper gets the environment of the helper's main
// process over the VM's, which names the session the VM belongs to; and
// stopping a helper ends its main process and leaves the session's alone.
func TestAHelpersProcessesNameTheHelperNotItsSession(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	r := &Runtime{vms: h.engine}
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1", Env: []string{"EXTRA=1"}}); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	g.mu.Lock()
	for pid, p := range g.procs {
		want := "CLOUDFIELD_RUN_ID=run-b"
		if pid == guest.MainID {
			want = "CLOUDFIELD_RUN_ID=run-a"
		}
		if !slices.Contains(p.spec.Env, want) || !slices.Contains(p.spec.Env, "HOME=/root") {
			t.Errorf("process %s has %v, want %s and the VM's HOME", pid, p.spec.Env, want)
		}
	}
	main, session := g.procs[helperMainID(ref)], g.procs[guest.MainID]
	g.mu.Unlock()
	if err := r.Stop(t.Context(), id, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Wait(t.Context(), id); err != nil {
		t.Fatalf("wait for the stopped helper: %v", err)
	}
	if !main.exited() || session.exited() {
		t.Fatalf("helper's main process exited = %v, session's = %v; want only the helper's ended", main.exited(), session.exited())
	}
}

// cutShort runs a command that never ends in a helper of run-a's VM, with
// a caller that stops waiting, after prepare changed the guest. It returns
// the guest, the command's process and what the caller got.
func cutShort(t *testing.T, prepare func(*fakeHelper)) (*fakeHelper, *fakeProc, error) {
	t.Helper()
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	g.output = map[string]string{"hang": "hang"}
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := (&Runtime{vms: h.engine}).StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	prepare(g)
	g.mu.Unlock()
	place, _ := helperPlace(id)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, _, _, err := h.engine.execIn(ctx, place, []string{"hang"}, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exec = %v, want the deadline", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var command *fakeProc
	for _, p := range g.procs {
		if p.spec.Helper == ref && p.spec.Argv[0] == "hang" {
			command = p
		}
	}
	return g, command, err
}

// A command in a helper whose caller stops waiting gets a cgroup of its
// own in the guest and is stopped there as a whole, by its ID.
func TestACommandOfAHelperIsStoppedWhenItsCallerStopsWaiting(t *testing.T) {
	g, command, err := cutShort(t, func(*fakeHelper) {})
	if command == nil || !command.spec.OwnGroup {
		t.Fatalf("the helper's command = %+v, want one in a cgroup of its own", command)
	}
	if !slices.Equal(g.stops, []string{command.spec.ID}) {
		t.Fatalf("stops = %v, want the one command %s", g.stops, command.spec.ID)
	}
	if len(command.signals) != 0 {
		t.Fatalf("the command was also sent %v", command.signals)
	}
	if strings.Contains(err.Error(), "not confirmed stopped") {
		t.Fatalf("a confirmed stop was reported as %v", err)
	}
}

// A spawn whose answer the caller did not wait for is stopped by the ID
// the caller gave it.
func TestAHelperSpawnNobodyWaitedForIsStopped(t *testing.T) {
	g, command, _ := cutShort(t, func(g *fakeHelper) { g.spawnWaits = true })
	if command != nil {
		t.Fatalf("the guest answered the spawn of %s", command.spec.ID)
	}
	if len(g.stops) != 1 || !strings.HasPrefix(g.stops[0], "exec-") {
		t.Fatalf("stops = %v, want the one command", g.stops)
	}
	if !slices.Contains(g.unanswered, g.stops[0]) {
		t.Fatalf("the stop named %s, and the spawns were %v", g.stops[0], g.unanswered)
	}
}

// A guest from before the stop call ends the one process it started.
func TestAnOlderGuestGetsTheSignal(t *testing.T) {
	_, command, err := cutShort(t, func(g *fakeHelper) { g.stopErr = errors.ErrUnsupported })
	if command == nil || !slices.Equal(command.signals, []syscall.Signal{syscall.SIGKILL}) {
		t.Fatalf("the command = %+v, want it sent one kill", command)
	}
	if strings.Contains(err.Error(), "not confirmed stopped") {
		t.Fatalf("the signal was reported as %v", err)
	}
}

// A stop the guest could not confirm is said in the caller's error, beside
// the reason the caller stopped waiting.
func TestAStopThatRunsOutIsReported(t *testing.T) {
	_, _, err := cutShort(t, func(g *fakeHelper) { g.stopErr = errors.New("processes of the command did not end within 5s") })
	if !strings.Contains(err.Error(), "not confirmed stopped: processes of the command did not end within 5s") {
		t.Fatalf("exec = %v, want what the guest said of the stop", err)
	}
}

// A helper's command the guest gave up starting comes back as an error,
// not as the command's exit. The same in the VM itself is an exit, as it
// was.
func TestAHelpersCommandTheGuestGaveUpStartingIsNotAnExit(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := (&Runtime{vms: h.engine}).StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"CLOUDFIELD_RUN_ID=run-b"}, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatal(err)
	}
	place, _ := helperPlace(id)
	g.mu.Lock()
	g.slowStarts = 2
	g.mu.Unlock()
	if start, ok := errors.AsType[*guest.StartError](func() error {
		_, _, _, err := h.engine.execIn(t.Context(), place, []string{"true"}, "")
		return err
	}()); !ok || !start.TimedOut {
		t.Fatalf("a helper's command whose start timed out did not come back as that error: %v, %v", start, ok)
	}
	if code, _, _, err := h.engine.execIn(t.Context(), execPlace{key: "run-a"}, []string{"true"}, ""); err != nil || code != 126 {
		t.Fatalf("the VM's own command whose start timed out = exit %d, %v; want exit 126", code, err)
	}
}

// A command for a helper in a paused VM is refused before the guest is
// asked for anything.
func TestACommandOfAHelperInAPausedVMDoesNotReachTheGuest(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.pause(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	g.mu.Lock()
	before := len(g.procs)
	g.mu.Unlock()
	place, _ := helperPlace(HelperID("run-a", guest.HelperRef{Run: "run-b", Incarnation: "life"}))
	if _, _, _, err := h.engine.execIn(t.Context(), place, []string{"true"}, ""); err == nil || !strings.Contains(err.Error(), "it is paused") {
		t.Fatalf("exec = %v, want the refusal of a paused VM", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.procs) != before {
		t.Fatalf("the guest was asked to start %d processes in a paused VM", len(g.procs)-before)
	}
}

func TestSessionExecStopsWhenCallerLeaves(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	g.output = map[string]string{"hang": "hang"}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, _, _, err := h.engine.exec(ctx, "run-a", []string{"hang"}, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exec = %v", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.stops) != 1 || g.procs[g.stops[0]] == nil || !g.procs[g.stops[0]].spec.OwnGroup {
		t.Fatalf("session command stop = %v", g.stops)
	}
}
