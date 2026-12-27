//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// unreached closes the lost machine's link and waits until it is not
// admitted any more.
func (r *removing) unreached() {
	r.t.Helper()
	_ = r.lost.client.Close()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, _, err := r.s.reach(r.ctx, "w0"); err != nil {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatal("the closed link is still admitted")
		}
	}
}

// Two machines are connected, and one holds a running session. The session
// may leave it only once a person removed it, not while the machine is out
// of reach, and only its recorded move ends its sandbox. From then on
// neither machine is asked for that, and the one that had it reaches nothing
// of the session.
func TestASessionLeavesItsMachineOnlyWhenAPersonRemovedIt(t *testing.T) {
	r := newRemoving(t)
	ctx, s := r.ctx, r.s
	stays := func(when string) {
		t.Helper()
		stopped := s.StoppedOnMachine(ctx, r.run, 1, "w0")
		p, err := s.db.WorkerPlacement(ctx, r.run)
		if stopped == nil || err != nil || p != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "w0", Generation: 1}) {
			t.Fatalf("%s: it may leave its machine: %v, now at %+v, %v", when, stopped, p, err)
		}
	}
	stays("connected")
	r.files = func() ([]string, error) { return nil, errors.New("no copy") }
	if err := s.machineGone(ctx, "w0", "", false); !unsavedNames(err, r.id) {
		t.Fatalf("removing the machine answered %v; want its session named as unsaved", err)
	}
	r.asItWas("a removal that was refused")
	stays("a removal that was refused")

	// By force it is removed all the same, and the session it confirmed as
	// paused stays so.
	if err := s.machineGone(ctx, "w0", "", true); err != nil {
		t.Fatal(err)
	}
	if err := s.StoppedOnMachine(ctx, r.run, 1, "w0"); err != nil || !r.paused() {
		t.Fatalf("after the removal: %v, paused %v; want it standing still", err, r.paused())
	}
	r.unreached()
	before, _ := r.lost.took()
	if err := r.call("destroy", 1, nil); err == nil {
		t.Fatal("its sandbox was taken for gone with no move recorded")
	}
	if p, err := s.db.WorkerPlacement(ctx, r.run); err != nil || p.Worker != "w0" {
		t.Fatalf("it left its machine with no move recorded: %+v, %v", p, err)
	}
	move := store.RunTransfer{Run: r.run, Machine: "w0", Generation: 1, Work: json.RawMessage("{}")}
	if err := s.db.BeginRunTransfer(ctx, move, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := errors.Join(s.LeftMachine(ctx, r.run, 1, "w0"), r.call("destroy", 1, nil)); err != nil {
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

// A session whose machine did not confirm its pause may still run there
// after a forced removal, until the machine must have frozen it.
func TestASessionThatMayRunOnARemovedMachineWaits(t *testing.T) {
	r := newRemoving(t)
	r.unreached()
	if err := r.s.machineGone(r.ctx, "w0", "", true); err != nil {
		t.Fatal(err)
	}
	stopped := func() error { return r.s.StoppedOnMachine(context.WithoutCancel(r.ctx), r.run, 1, "w0") }
	if err := stopped(); !errors.Is(err, scheduler.ErrInvalidTransition) || !strings.Contains(err.Error(), "may run there until") {
		t.Fatalf("right after the removal: %v; want a time to wait for", err)
	}
	r.s.heard.mu.Lock()
	r.s.heard.last["w0"] = time.Now().Add(-fencedAfter)
	r.s.heard.mu.Unlock()
	if err := stopped(); err != nil {
		t.Fatalf("once the machine froze it: %v", err)
	}
}
