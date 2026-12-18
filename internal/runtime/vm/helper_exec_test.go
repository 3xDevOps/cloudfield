package vm

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
	m, err := r.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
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

// Every process of a helper gets the environment of the helper's main
// process over the VM's, which names the session the VM belongs to; and
// stopping a helper ends its main process and leaves the session's alone.
func TestAHelpersProcessesNameTheHelperNotItsSession(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	r := &Runtime{vms: h.engine}
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID("run-a", ref)
	if err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"AETHER_RUN_ID=run-b"}, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1", Env: []string{"EXTRA=1"}}); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	g.mu.Lock()
	for pid, p := range g.procs {
		want := "AETHER_RUN_ID=run-b"
		if pid == guest.MainID {
			want = "AETHER_RUN_ID=run-a"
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
