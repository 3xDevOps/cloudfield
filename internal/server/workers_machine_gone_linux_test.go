//go:build linux

package server

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// Two machines are connected, and one holds a running session. The session
// leaves it only once a person removed it, not while the machine is out of
// reach. From then on neither machine is asked for the session's sandbox,
// and the one that had it reaches nothing of the session.
func TestASessionLeavesItsMachineOnlyWhenAPersonRemovedIt(t *testing.T) {
	r := newRemoving(t)
	ctx, s := r.ctx, r.s
	stays := func(when string) {
		t.Helper()
		err := s.LeaveMachine(ctx, r.run)
		p, readErr := s.db.WorkerPlacement(ctx, r.run)
		if err == nil || readErr != nil || p != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "w0", Generation: 1}) {
			t.Fatalf("%s: it left its machine: %v, now at %+v, %v", when, err, p, readErr)
		}
	}
	stays("connected")
	_ = r.lost.client.Close()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, _, err := s.reach(ctx, "w0"); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the closed link is still admitted")
		}
	}
	stays("out of reach")
	if err := s.machineGone(ctx, "w0", "", false); !unsavedNames(err, r.id) {
		t.Fatalf("removing a machine out of reach answered %v; want its session named as unsaved", err)
	}
	stays("a removal that was refused")
	if err := s.machineGone(ctx, "w0", "", true); err != nil {
		t.Fatal(err)
	}
	before, _ := r.lost.took()

	// The runtime destroys the sandbox of a removed machine by letting it go.
	for range 2 {
		if err := r.call("destroy", 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	row, err := s.db.GetRun(ctx, r.run)
	if err != nil || row.Machine != "" || row.ChosenMachine != "" {
		t.Fatalf("the session is %+v, %v; want it this server's", row, err)
	}
	if machine, sessionErr := s.Session(ctx, row); sessionErr != nil || machine != "" {
		t.Fatalf("its next sandbox is asked of %q, %v; want this server", machine, sessionErr)
	}
	if _, _, err = s.served(r.id, 1, "w0"); err == nil {
		t.Fatal("the removed machine is still served the session's streams")
	}
	if after, _ := r.lost.took(); after != before {
		t.Fatalf("the removed machine was asked %q after %q", after, before)
	}
	if calls, stages := r.taking.took(); calls != "" || len(stages) != 0 {
		t.Fatalf("the other machine took %q and %+v", calls, stages)
	}
}
