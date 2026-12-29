//go:build linux

package server

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// selected reserves generation 2 of the case's session on w1, with the
// checkout its create names kept as a create does, and returns the
// reservation and the worker's own record of that create.
func (c *parkedCase) selected(t *testing.T) (workerplacement.Reservation, workercheck.Admission) {
	t.Helper()
	s := c.e.s
	spec := c.specAt(2, "A=2")
	r, err := s.placer.Select(c.ctx, workerplacement.Want{Session: c.id, Generation: 2, Class: "std", EndBy: time.Now().Add(time.Hour)}, spec)
	if err != nil || r.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v", r, err)
	}
	if err = s.packs.name(c.id, 2, spec.GetCheckouts()[0]); err != nil {
		t.Fatal(err)
	}
	statement, ok := r.Statement()
	if !ok {
		t.Fatal("the selection has no statement")
	}
	return r, workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: r.OrderRef, Epoch: statement.Epoch, Seq: statement.Seq,
		CreateID: statement.CreateID, CreatedAt: signed.At(time.Now()),
	}
}

// stored is the reservation of generation 2 as it is stored now.
func (c *parkedCase) stored(t *testing.T) workerplacement.Reservation {
	t.Helper()
	r, ok, err := c.e.s.placer.Reservation(c.id, 2)
	if err != nil || !ok {
		t.Fatalf("the reservation of generation 2: %v, %v", ok, err)
	}
	return r
}

// A replacement that already made its destination's sandbox and started
// it, and then failed, goes on from there at its next attempt: the create
// that is stored as made is not sent again, also once its time to start
// has passed, and the sandbox is booted as before.
func TestAnUnparkedReplacementDoesNotCreateItsSandboxTwice(t *testing.T) {
	c := newParkedCase(t)
	ctx, s := c.ctx, c.e.s
	c.preparing(t)
	c.proof.allow = 99
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
	guest := func() error {
		t.Helper()
		lostAt, err := s.lost(ctx, src)
		if err != nil {
			t.Fatal(err)
		}
		target, replacement, err := s.replacement(ctx, src, lostAt)
		if err != nil {
			return err
		}
		held, err := replacement.Worker.Guest(ctx, target)
		if err != nil {
			return err
		}
		return held.Close()
	}
	if err := guest(); err != nil {
		t.Fatalf("the first attempt's sandbox: %v", err)
	}
	if calls, _ := c.taking.took(); calls != "create boot" {
		t.Fatalf("the first attempt sent w1 %q; want a create and a boot", calls)
	}
	if r := c.stored(t); r.Create.State != hostcall.StatusDone {
		t.Fatalf("the create is stored as %q", r.Create.State)
	}
	for name, closed := range map[string]bool{"within its time to start": false, "past its time to start": true} {
		if closed {
			c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Closed = true })
		}
		if err := guest(); err != nil {
			t.Fatalf("the next attempt, %s: %v", name, err)
		}
		if calls, _ := c.taking.took(); strings.Count(calls, "create") != 1 || !strings.HasSuffix(calls, " boot") {
			t.Fatalf("after the next attempt, %s, w1 was sent %q in all; want one create and a boot each time", name, calls)
		}
	}
}

// A create that left and whose answer is not stored is settled as made
// only where its worker lists the session's sandbox whole at exactly that
// generation and its own record is of that create. The record alone, a
// sandbox that is partial or of another generation, and a sandbox with
// another create's record each leave the replacement held on it, with
// nothing stored.
func TestAnUncertainCreateIsSettledOnlyFromItsWorkersWholeSandbox(t *testing.T) {
	c := newParkedCase(t)
	s := c.e.s
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
	r, admission := c.selected(t)
	key := linkMade(c.id, 2)
	other := admission
	other.CreateID = "another-create"
	whole := &hostpb.VMState{RunId: c.id, Generation: 2}
	for _, state := range []string{workerplacement.Sent, hostcall.StatusInterrupted} {
		c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Create.State = state })
		c.taking.set(func(l *linkEnd) {
			l.listed = []*hostpb.VMState{whole}
			l.admitted = map[string]workercheck.Admission{key: admission}
			l.incomplete = true
		})
		if _, err := s.admissionOf(c.ctx, c.stored(t)); err != nil {
			t.Fatalf("the worker should confirm admission: %v", err)
		}
		if g, err := s.destination(c.ctx, src); err == nil || c.stored(t).Create.State != state {
			t.Fatalf("settled %s without a completed create: generation %d, %v", state, g, err)
		}
		c.taking.set(func(l *linkEnd) { l.incomplete = false })
		for name, answers := range map[string]func(*linkEnd){
			"nothing":                   func(l *linkEnd) { l.listed, l.admitted = nil, map[string]workercheck.Admission{} },
			"its record and no sandbox": func(l *linkEnd) { l.listed, l.admitted = nil, map[string]workercheck.Admission{key: admission} },
			"a sandbox and no record":   func(l *linkEnd) { l.listed, l.admitted = []*hostpb.VMState{whole}, map[string]workercheck.Admission{} },
			"a partial sandbox": func(l *linkEnd) {
				l.listed, l.admitted = []*hostpb.VMState{{RunId: c.id, Generation: 2, Partial: true}}, map[string]workercheck.Admission{key: admission}
			},
			"a sandbox of another generation": func(l *linkEnd) {
				l.listed, l.admitted = []*hostpb.VMState{{RunId: c.id, Generation: 3}}, map[string]workercheck.Admission{key: admission}
			},
			"another session's sandbox": func(l *linkEnd) {
				l.listed, l.admitted = []*hostpb.VMState{{RunId: "run-other", Generation: 2}}, map[string]workercheck.Admission{key: admission}
			},
			"a sandbox another create's record": func(l *linkEnd) {
				l.listed, l.admitted = []*hostpb.VMState{whole}, map[string]workercheck.Admission{key: other}
			},
		} {
			c.taking.set(answers)
			if g, err := s.destination(c.ctx, src); err == nil {
				t.Fatalf("a create stored as %s was settled or passed over on %s: generation %d", state, name, g)
			}
			if now := c.stored(t); now.Create.State != state {
				t.Fatalf("on %s the create stored as %s is now stored as %q", name, state, now.Create.State)
			}
		}
	}
	c.taking.set(func(l *linkEnd) {
		l.listed, l.admitted = []*hostpb.VMState{whole}, map[string]workercheck.Admission{key: admission}
	})
	if g, err := s.destination(c.ctx, src); err != nil || g != 2 {
		t.Fatalf("with the sandbox whole and its record the destination is generation %d, %v; want 2", g, err)
	}
	if now := c.stored(t); now.Create.State != hostcall.StatusDone || now.Request.CreateID != r.Request.CreateID {
		t.Fatalf("the settled create is stored as %q for %s", now.Create.State, now.Request.CreateID)
	}
	if calls, stages := c.taking.took(); calls != "" || len(stages) != 0 {
		t.Fatalf("settling sent w1 the calls %q and %d stages; want nothing", calls, len(stages))
	}
}

// A create its worker refused, or answered as failed, made no sandbox and
// is never stored as made, whatever that worker lists or records. Its
// generation is passed over only once that worker answered that it
// discarded what was staged for exactly that create, or is confirmed
// lost: a discard the worker does not take leaves the replacement held.
func TestARefusedCreateIsPassedOverOnlyOnItsWorkersDiscard(t *testing.T) {
	for _, state := range []string{hostcall.StatusRefused, hostcall.StatusFailed} {
		for name, recorded := range map[string]bool{"before its worker recorded it": false, "after its worker recorded it": true} {
			t.Run(state+" "+name, func(t *testing.T) {
				c := newParkedCase(t)
				s := c.e.s
				src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
				_, admission := c.selected(t)
				key := linkMade(c.id, 2)
				c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Create.State = state })
				// The worker shows a whole sandbox, and refuses the discard.
				c.taking.set(func(l *linkEnd) {
					l.listed, l.made[key] = []*hostpb.VMState{{RunId: c.id, Generation: 2}}, true
					if recorded {
						l.admitted[key] = admission
					}
				})
				if g, err := s.destination(c.ctx, src); err == nil {
					t.Fatalf("with its discard refused the destination is generation %d; want the replacement held", g)
				}
				if now := c.stored(t); now.Create.State != state {
					t.Fatalf("the %s create is now stored as %q", state, now.Create.State)
				}
				if left := c.taking.refusals(); len(left) != 1 || left[0].Op != "discard" || left[0].Generation != 2 || left[0].Create != c.stored(t).Request.CreateID {
					t.Fatalf("w1 refused %+v; want one discard of exactly that create", left)
				}
				// The worker takes the discard.
				c.taking.set(func(l *linkEnd) { l.made[key] = false })
				if g, err := s.destination(c.ctx, src); err != nil || g != 3 {
					t.Fatalf("with its stage discarded the destination is generation %d, %v; want 3", g, err)
				}
				if now := c.stored(t); now.Create.State != state {
					t.Fatalf("after the discard the %s create is stored as %q", state, now.Create.State)
				}
				if calls, _ := c.taking.took(); calls != "" || stagedOn(c.taking) != "discard 2" {
					t.Fatalf("w1 took the calls %q and the stages %q; want the one discard", calls, stagedOn(c.taking))
				}
			})
		}
	}
	t.Run("on its worker's confirmed loss", func(t *testing.T) {
		c := newParkedCase(t)
		s := c.e.s
		src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
		c.selected(t)
		c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Create.State = hostcall.StatusRefused })
		_ = c.taking.client.Close()
		if g, err := s.destination(c.ctx, src); err == nil {
			t.Fatalf("with its worker unreachable and not lost the destination is generation %d; want the replacement held", g)
		}
		c.proof.lost = map[string]bool{"w1": true}
		if g, err := s.destination(c.ctx, src); err != nil || g != 3 {
			t.Fatalf("with its worker confirmed lost the destination is generation %d, %v; want 3", g, err)
		}
	})
}

// A destination that was made and held in place of the lost sandbox, and
// whose worker is then confirmed lost, is given up with what was held for
// it: the lost sandbox's record is kept, nothing is held any more, and the
// next generation can be held in its place. So it is for a hold that came
// back unserved, as after this controller stopped before the handover.
func TestAPassedOverDestinationIsNoLongerHeld(t *testing.T) {
	c := newParkedCase(t)
	ctx, s := c.ctx, c.e.s
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
	r, _ := c.selected(t)
	c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Create.State = hostcall.StatusDone })
	if err := s.streams.Hold(ctx, c.run, 1, "w1", 2, r.Spec); err != nil {
		t.Fatal(err)
	}
	// Reload the stored route through the controller's startup path.
	routes := s.routes
	reopened, openErr := newWorkerStreams(c.e.dir, routes.dir, routes.homes, routes.reach, routes.placed, routes.reserved, routes.handed)
	if openErr != nil {
		t.Fatal(openErr)
	}
	held := reopened.routes[c.id]
	if held.Held == nil || held.Held.Generation != 2 || held.Held.Served {
		t.Fatalf("reopened hold = %+v, want generation 2 unserved", held.Held)
	}
	routes.mu.Lock()
	routes.route(c.id, held)
	routes.mu.Unlock()
	route := func() workerRoute {
		s.routes.mu.Lock()
		defer s.routes.mu.Unlock()
		return s.routes.routes[c.id]
	}

	// Not lost: the made destination is the one to finish on, still held.
	if g, err := s.destination(ctx, src); err != nil || g != 2 || route().Held == nil {
		t.Fatalf("with its worker not lost the destination is generation %d, %v, held %v; want 2, still held", g, err, route().Held)
	}
	c.proof.lost = map[string]bool{"w1": true}
	for range 2 {
		if g, err := s.destination(ctx, src); err != nil || g != 3 {
			t.Fatalf("with its worker confirmed lost the destination is generation %d, %v; want 3", g, err)
		}
	}
	left := route()
	if left.Worker != "w0" || left.Generation != 1 || left.Held != nil || !left.Stopped {
		t.Fatalf("after the destination was passed over the route is %+v with %+v; want the lost sandbox's, stopped, nothing held", left, left.Held)
	}
	// The next generation takes the lost sandbox's place.
	spec := c.specAt(3, "A=3")
	next, err := s.placer.Select(ctx, workerplacement.Want{Session: c.id, Generation: 3, Class: "std", EndBy: time.Now().Add(time.Hour)}, spec)
	if err != nil {
		t.Fatal(err)
	}
	c.keep(t, next, func(r *workerplacement.Reservation) { r.Create.State = hostcall.StatusDone })
	if err = s.streams.Hold(ctx, c.run, 1, next.Worker, 3, next.Spec); err != nil {
		t.Fatalf("holding the next generation: %v", err)
	}
}
