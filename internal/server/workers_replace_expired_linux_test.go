//go:build linux

package server

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// preparing has the case's proof prepare each generation that is asked
// for from the session's own source, as a server's scheduler would.
func (c *parkedCase) preparing(t *testing.T) {
	t.Helper()
	c.e.s.replace.Prepared = func(_ context.Context, run string, source, generation int64) (vm.Prepared, string, error) {
		if run != c.id || source != 1 || generation <= source {
			return vm.Prepared{}, "", errors.New("nothing is prepared for that")
		}
		spec := c.specAt(generation, "A=next")
		layout, err := vm.Layout(spec)
		return vm.Prepared{Spec: spec, Ports: maps.Clone(c.ports), Layout: layout}, c.layout, err
	}
}

// stagedOn is the operations of the stage streams end committed, each with its
// generation.
func stagedOn(end *linkEnd) string {
	_, stages := end.took()
	var got []string
	for _, h := range stages {
		got = append(got, h.Op+" "+string(rune('0'+h.Generation)))
	}
	return strings.Join(got, ", ")
}

// A replacement whose destination's time to start passed before its
// create ever left is not stuck on it: what was staged there is discarded
// on the worker's own answer, and the next generation takes the session
// over. The destination that was given up is never sent a create.
func TestAReplacementMovesOnFromADestinationThatExpired(t *testing.T) {
	c := newParkedCase(t)
	ctx, s, run, id, proof := c.ctx, c.e.s, c.run, c.id, c.proof
	c.preparing(t)

	// The first attempt stages its disks on w1 and is then no longer
	// confirmed, for as long as it runs: nothing is made, and its discard
	// is not sent either.
	failing := false
	inner := s.replace.Confirm
	s.replace.Confirm = func(ctx context.Context, src, dst WorkerCreate, lostAt time.Time) error {
		if _, stages := c.taking.took(); failing || len(stages) != 0 && dst.Generation == 2 {
			failing = true
			return errors.New("the pair is not confirmed any more")
		}
		return inner(ctx, src, dst, lostAt)
	}
	proof.allow = 99
	if _, err := s.lifecycle.Replace(ctx, run); err == nil {
		t.Fatal("the first attempt went through")
	}
	if calls, _ := c.taking.took(); calls != "" || stagedOn(c.taking) != "stage 2" {
		t.Fatalf("the first attempt left w1 with the calls %q and the stages %q; want its disks staged and nothing made", calls, stagedOn(c.taking))
	}
	// Its time to start passes.
	expired, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || expired.Create.State != "" {
		t.Fatalf("the first destination's reservation is %+v, %v, %v", expired, ok, err)
	}
	c.keep(t, expired, func(r *workerplacement.Reservation) { r.Closed = true })
	failing = false
	s.replace.Confirm = inner

	restored, err := s.lifecycle.Replace(ctx, run)
	if err != nil {
		t.Fatalf("the next attempt: %v", err)
	}
	if restored.Manifest != c.point.Manifest {
		t.Fatalf("the next attempt was restored from %+v, not the stored point", restored)
	}
	if calls, _ := c.taking.took(); calls != "create" || stagedOn(c.taking) != "stage 2, discard 2, stage 3" || len(c.taking.refusals()) != 0 {
		t.Fatalf("w1 took the calls %q and the stages %q; want the first destination's stage discarded and the next one staged and made", calls, stagedOn(c.taking))
	}
	if p, placedErr := s.db.WorkerPlacement(ctx, run); placedErr != nil || p.State != store.WorkerPlaced || p.Worker != "w1" || p.Generation != 3 {
		t.Fatalf("after the next attempt the session is %+v, %v; want placed on w1 at generation 3", p, placedErr)
	}
	if kept, keptErr := s.db.RunHandover(ctx, run, 1); keptErr != nil || kept.ToGeneration != 3 {
		t.Fatalf("the handover kept is %+v, %v; want it to generation 3", kept, keptErr)
	}
	if left, _, leftErr := s.placer.Reservation(id, 2); leftErr != nil || !left.Closed || left.Create.State != "" {
		t.Fatalf("the destination that was given up is %+v, %v; want it closed and never sent", left, leftErr)
	}
	if err = c.call("boot", 3, nil); err != nil {
		t.Fatalf("the boot of the sandbox that took over: %v", err)
	}
}

// Which generation a replacement goes on is read from what is stored of
// each one after its source, and a generation is passed over only on its
// own worker's answer or on that worker's confirmed loss: with neither,
// and for a create whose outcome is not known, the replacement is held on
// it. What was once settled stays settled when its worker is gone.
func TestAReplacementPassesOverADestinationOnlyOnProof(t *testing.T) {
	c := newParkedCase(t)
	ctx, s, run, id := c.ctx, c.e.s, c.run, c.id
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: run, Generation: 1}
	next := func() (int64, error) { return s.destination(ctx, src) }
	if g, err := next(); err != nil || g != 2 {
		t.Fatalf("with nothing reserved the destination is generation %d, %v; want 2", g, err)
	}
	spec := c.specAt(2, "A=2")
	open, err := s.placer.Select(ctx, workerplacement.Want{Session: id, Generation: 2, Class: "std", EndBy: time.Now().Add(time.Hour)}, spec)
	if err != nil || open.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v", open, err)
	}
	if g, nextErr := next(); nextErr != nil || g != 2 {
		t.Fatalf("with an open selection the destination is generation %d, %v; want 2", g, nextErr)
	}

	// Its create left and its answer is not known: held, whatever the
	// clock says, until the worker's own record or its loss settles it.
	c.keep(t, open, func(r *workerplacement.Reservation) { r.Create.State = workerplacement.Sent })
	sent, _, _ := s.placer.Reservation(id, 2)
	if g, nextErr := next(); nextErr == nil {
		t.Fatalf("a create whose outcome is not known was passed over or used: generation %d", g)
	}
	c.keep(t, sent, func(r *workerplacement.Reservation) { r.Closed = true })
	if g, nextErr := next(); nextErr == nil {
		t.Fatalf("a closed create whose outcome is not known was passed over or used: generation %d", g)
	}
	c.proof.lost = map[string]bool{"w1": true}
	if g, nextErr := next(); nextErr != nil || g != 3 {
		t.Fatalf("with its worker's loss confirmed the destination is generation %d, %v; want 3", g, nextErr)
	}
	// The loss is no longer confirmed, and the worker's link is gone: what
	// was settled is not asked again.
	c.proof.lost = nil
	_ = c.taking.client.Close()
	if g, nextErr := next(); nextErr != nil || g != 3 {
		t.Fatalf("once settled, the destination is generation %d, %v; want 3", g, nextErr)
	}
	if _, stages := c.taking.took(); len(stages) != 0 {
		t.Fatalf("w1 was sent %d stage streams; want none", len(stages))
	}
	if calls, _ := c.taking.took(); calls != "" {
		t.Fatalf("w1 was sent the calls %q; want none", calls)
	}
}
