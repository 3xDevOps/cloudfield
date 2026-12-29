package vm

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// A session whose VM was made again on another machine is reached there
// from then on: the runtime that made the first VM lists, calls and
// attaches to the new one at its generation, over a connection of its
// own, and no longer to the machine and generation it left. A move that
// is not later than what the runtime holds changes nothing.
func TestASessionThatMovedIsReachedOnItsNewMachine(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	m := mustRemote(t, hosts)
	helpers := 0
	m.newHelper = func(guest.Dialer) (helper, error) {
		helpers++
		return h.guest("run-a"), nil
	}
	h.engine.remoteGuest = m.guest
	r := &Runtime{vms: h.engine, remote: m}
	spec := sessionSpec("run-a")
	spec.User, spec.WorkingDir = "1000:1000", "/workspace"
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Attach(t.Context(), id); err != nil || helpers != 1 {
		t.Fatalf("attach on the first machine = %v, over %d connections", err, helpers)
	}

	hosts.move("machine-2", 4)
	if _, err = r.Attach(t.Context(), id); err != nil {
		t.Fatalf("attach after the move: %v", err)
	}
	if helpers != 2 {
		t.Fatalf("the VM that took over was reached over %d connections in all; want one of its own", helpers)
	}
	if code, _, _, execErr := r.Exec(t.Context(), id, []string{"true"}, ""); execErr != nil || code != 0 {
		t.Fatalf("exec after the move = %d, %v", code, execErr)
	}
	// The machines refuse a call for any machine or generation but the
	// one the VM is on now.
	if err = r.Pause(t.Context(), id); err != nil {
		t.Fatalf("pause after the move: %v", err)
	}
	if err = r.Resume(t.Context(), id); err != nil {
		t.Fatalf("resume after the move: %v", err)
	}
	v, _ := m.on("run-a")
	hosts.moved("run-a", "machine-1", 3)
	hosts.moved("run-a", "machine-3", 4)
	if v.host != "machine-2" || v.generation != 4 {
		t.Fatalf("a move that is not later put the VM on %s at generation %d", v.host, v.generation)
	}
	if _, err = r.Attach(t.Context(), id); err != nil || helpers != 2 {
		t.Fatalf("attach after moves that are not later = %v, over %d connections", err, helpers)
	}
	// A session this runtime did not know is known from its move.
	hosts.moved("run-b", "machine-2", 1)
	if moved, ok := m.on("run-b"); !ok || moved.host != "machine-2" || moved.generation != 1 {
		t.Fatalf("a session known only from its move is %+v, %v", moved, ok)
	}
}
