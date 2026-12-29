//go:build linux

package server

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

// held reports whether the streams hold a sandbox in place of id's now.
func (c *parkedCase) held() bool {
	s := c.e.s
	s.routes.mu.Lock()
	defer s.routes.mu.Unlock()
	return s.routes.routes[c.id].Held != nil
}

// A replacement whose handover fails after its destination was made is
// finished by the next attempt on that same destination: nothing is
// staged, made or discarded there a second time, and the session is
// handed over to the sandbox that already exists. Until then the session
// stays on its source, whose record is kept.
func TestAReplacementIsFinishedOnTheSandboxItAlreadyMade(t *testing.T) {
	t.Run("open window", func(t *testing.T) { finishMadeReplacement(t, false) })
	t.Run("closed window", func(t *testing.T) { finishMadeReplacement(t, true) })
}

func finishMadeReplacement(t *testing.T, closed bool) {
	t.Helper()
	c := newParkedCase(t)
	ctx, s, run, id, proof := c.ctx, c.e.s, c.run, c.id, c.proof

	// The pair stops being confirmed once the destination is made and
	// held, which is just before the handover, and is confirmed again
	// right after: the handover fails, and giving up is not refused.
	refused := 0
	inner := s.replace.Confirm
	s.replace.Confirm = func(ctx context.Context, src, dst WorkerCreate, lostAt time.Time) error {
		if refused == 0 && c.held() {
			refused++
			return errors.New("the pair is not confirmed just now")
		}
		return inner(ctx, src, dst, lostAt)
	}
	proof.armed, proof.allow = true, 99
	if _, err := s.lifecycle.Replace(ctx, run); err == nil || refused != 1 {
		t.Fatalf("the first attempt = %v after %d refusals; want it to fail at its handover", err, refused)
	}
	calls, stages := c.taking.took()
	if calls != "create" || len(stages) != 1 || stages[0].Op != linkwire.OpStage {
		t.Fatalf("the first attempt sent w1 the calls %q and the stages %+v; want one stage and the create", calls, stages)
	}
	if left := c.taking.refusals(); len(left) != 0 {
		t.Fatalf("giving up asked w1 to discard a sandbox it made: %+v", left)
	}
	if p, err := s.db.WorkerPlacement(ctx, run); err != nil || p.Worker != "w0" || p.Generation != 1 {
		t.Fatalf("after the failed handover the session is %+v, %v; want it on w0 at generation 1", p, err)
	}
	if _, err := s.db.RunHandover(ctx, run, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a handover was recorded: %v", err)
	}
	s.routes.mu.Lock()
	route := s.routes.routes[id]
	s.routes.mu.Unlock()
	if route.Worker != "w0" || route.Generation != 1 || route.Held != nil || !maps.Equal(route.Sockets, c.ports) {
		t.Fatalf("after the failed handover the route is %+v with %+v; want the source's, nothing held", route, route.Held)
	}
	made, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || made.Worker != "w1" || made.Create.State != hostcall.StatusDone {
		t.Fatalf("the destination's reservation is %+v, %v, %v; want its create stored as made", made, ok, err)
	}

	if closed {
		c.keep(t, made, func(r *workerplacement.Reservation) { r.Closed = true })
	}

	// The next attempt, prepared anew for the same generation.
	proof.armed = true
	restored, err := s.lifecycle.Replace(ctx, run)
	if err != nil {
		t.Fatalf("the next attempt: %v", err)
	}
	if restored.Manifest != c.point.Manifest {
		t.Fatalf("the next attempt was restored from %+v, not the stored point", restored)
	}
	calls, stages = c.taking.took()
	if calls != "create" || len(stages) != 1 || len(c.taking.refusals()) != 0 {
		t.Fatalf("the next attempt sent w1 the calls %q, %d stages and %d refused ones in all; want nothing more than the first", calls, len(stages), len(c.taking.refusals()))
	}
	again, _, err := s.placer.Reservation(id, 2)
	if err != nil || again.Request.CreateID != made.Request.CreateID || again.Worker != "w1" {
		t.Fatalf("the next attempt went on %+v, %v; want the same create on w1", again.Request, err)
	}
	if p, placedErr := s.db.WorkerPlacement(ctx, run); placedErr != nil || p.State != store.WorkerPlaced || p.Worker != "w1" || p.Generation != 2 {
		t.Fatalf("after the next attempt the session is %+v, %v; want placed on w1 at generation 2", p, placedErr)
	}
	s.routes.mu.Lock()
	route = s.routes.routes[id]
	s.routes.mu.Unlock()
	if route.Worker != "w1" || route.Generation != 2 || route.Held != nil || route.Stopped || !maps.Equal(route.Sockets, c.ports) {
		t.Fatalf("after the next attempt the route is %+v with %+v; want w1's own", route, route.Held)
	}
	if err = c.call("boot", 2, nil); err != nil {
		t.Fatalf("the boot of the sandbox that took over: %v", err)
	}
	if calls, _ = c.taking.took(); calls != "create boot" {
		t.Fatalf("w1 took the calls %q; want the one create, then the boot", calls)
	}
}
