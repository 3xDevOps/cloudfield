//go:build linux

package server

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// earlier stores the reservation of generation 2 anew as the team's
// controller at the epoch before this one's left it, changed by change,
// and returns it as this controller reads it: superseded, and not its own.
func (c *parkedCase) earlier(t *testing.T, change func(*workerplacement.Reservation)) workerplacement.Reservation {
	t.Helper()
	c.keep(t, c.stored(t), func(r *workerplacement.Reservation) {
		r.Request.Epoch--
		change(r)
	})
	if _, _, err := c.e.s.placer.Reservation(c.id, 2); !errors.Is(err, workerplacement.ErrSuperseded) {
		t.Fatalf("the reservation of an earlier epoch reads as %v", err)
	}
	r, ok, err := c.e.s.placer.Superseded(c.id, 2)
	if err != nil || !ok {
		t.Fatalf("the superseded reservation of generation 2: %v, %v", ok, err)
	}
	return r
}

// A replacement never goes on a destination the team's controller
// reserved at an earlier epoch. While that create may still start the
// replacement is held, and once its time to start has passed with nothing
// staged for it the next generation is the destination. The earlier
// reservation stays as it was stored, and its worker is asked nothing.
func TestAReplacementNeverTakesUpADestinationOfAnEarlierEpoch(t *testing.T) {
	c := newParkedCase(t)
	s := c.e.s
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
	want := workerplacement.Want{Session: c.id, Generation: 2, Class: "std", EndBy: time.Now().Add(time.Hour)}
	if open, err := s.placer.Select(c.ctx, want, c.specAt(2, "A=2")); err != nil || open.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v", open, err)
	}
	old := c.earlier(t, func(*workerplacement.Reservation) {})
	if g, err := s.destination(c.ctx, src); !errors.Is(err, workerplacement.ErrSuperseded) {
		t.Fatalf("with an earlier epoch's create that may still start the destination is generation %d, %v; want the replacement held", g, err)
	}

	c.keep(t, old, func(r *workerplacement.Reservation) { r.Closed = true })
	closed, _, err := s.placer.Superseded(c.id, 2)
	if err != nil || !closed.Closed {
		t.Fatalf("the closed reservation of an earlier epoch is %+v, %v", closed, err)
	}
	for range 2 {
		if g, nextErr := s.destination(c.ctx, src); nextErr != nil || g != 3 {
			t.Fatalf("with an earlier epoch's create that can no longer start the destination is generation %d, %v; want 3", g, nextErr)
		}
	}
	if now, ok, readErr := s.placer.Superseded(c.id, 2); readErr != nil || !ok || now != closed {
		t.Fatalf("the reservation of an earlier epoch is now %+v, %v, %v; want it as it was stored", now, ok, readErr)
	}
	if calls, _ := c.taking.took(); calls != "" || stagedOn(c.taking) != "" || len(c.taking.refusals()) != 0 {
		t.Fatalf("w1 took the calls %q and the stages %q and refused %d; want it asked nothing", calls, stagedOn(c.taking), len(c.taking.refusals()))
	}
}

// A destination of an earlier epoch that was staged for, or whose create
// left, is passed over only on its worker's confirmed loss. That the epoch
// rose shows nothing of what the create left: whatever its worker lists,
// records or would discard, the replacement is held, nothing is settled
// and no discard is sent under the earlier selection.
func TestADestinationOfAnEarlierEpochIsPassedOverOnlyOnItsWorkersLoss(t *testing.T) {
	for name, state := range map[string]string{
		"staged for and never sent": "",
		"sent and not answered":     workerplacement.Sent,
		"made":                      hostcall.StatusDone,
		"refused":                   hostcall.StatusRefused,
		"failed":                    hostcall.StatusFailed,
	} {
		t.Run(name, func(t *testing.T) {
			c := newParkedCase(t)
			s := c.e.s
			src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 1}
			_, admission := c.selected(t)
			key := linkMade(c.id, 2)
			old := c.earlier(t, func(r *workerplacement.Reservation) { r.Create.State, r.Closed = state, true })
			// The worker shows a whole sandbox with its own record of the
			// create, and takes a discard of one that never left.
			c.taking.set(func(l *linkEnd) {
				l.listed, l.admitted[key], l.made[key] = []*hostpb.VMState{{RunId: c.id, Generation: 2}}, admission, state != ""
			})
			if g, err := s.destination(c.ctx, src); err == nil {
				t.Fatalf("with its worker not confirmed lost the destination is generation %d; want the replacement held", g)
			}
			c.proof.lost = map[string]bool{"w1": true}
			if g, err := s.destination(c.ctx, src); err != nil || g != 3 {
				t.Fatalf("with its worker confirmed lost the destination is generation %d, %v; want 3", g, err)
			}
			if now, ok, err := s.placer.Superseded(c.id, 2); err != nil || !ok || now != old {
				t.Fatalf("the reservation of an earlier epoch is now %+v, %v, %v; want it as it was stored", now, ok, err)
			}
			if calls, _ := c.taking.took(); calls != "" || stagedOn(c.taking) != "" || len(c.taking.refusals()) != 0 {
				t.Fatalf("w1 took the calls %q and the stages %q and refused %d; want it sent nothing", calls, stagedOn(c.taking), len(c.taking.refusals()))
			}
		})
	}
}

func TestReplacementAfterBothReservationsWereSuperseded(t *testing.T) {
	c := newParkedCase(t)
	s := c.e.s
	c.preparing(t)
	src, ok, err := s.placer.Reservation(c.id, 1)
	if err != nil || !ok {
		t.Fatalf("original sandbox: %+v, %v", src, err)
	}
	want := workerplacement.Want{Session: c.id, Generation: 2, Class: "std", EndBy: time.Now().Add(time.Hour)}
	if _, err = s.placer.Select(c.ctx, want, c.specAt(2, "A=2")); err != nil {
		t.Fatal(err)
	}
	previous := c.earlier(t, func(r *workerplacement.Reservation) { r.Closed = true })
	c.keep(t, src, func(r *workerplacement.Reservation) {
		r.Request.Epoch--
		r.Request.Controller = "another-controller"
	})
	if _, err = s.lifecycle.Replace(c.ctx, c.run); err == nil || len(c.proof.losses) != 0 {
		t.Fatalf("another key's source reached the loss check: %v, %v", c.proof.losses, err)
	}
	other, ok, err := s.placer.Superseded(c.id, 1)
	if err != nil || !ok {
		t.Fatalf("the previous source: %+v, %v", other, err)
	}
	c.keep(t, other, func(r *workerplacement.Reservation) { r.Request.Controller = src.Request.Controller })
	c.proof.allow = 99
	if _, err = s.lifecycle.Replace(c.ctx, c.run); err != nil {
		t.Fatal(err)
	}
	if len(c.proof.losses) == 0 || c.proof.losses[0] != createOf(src) {
		t.Fatalf("loss checks: %+v, want the original sandbox", c.proof.losses)
	}
	if kept, readErr := s.db.RunHandover(c.ctx, c.run, 1); readErr != nil || kept.ToGeneration != 3 {
		t.Fatalf("handover after an epoch change: %+v, %v", kept, readErr)
	}
	if calls, _ := c.taking.took(); calls != "create" || stagedOn(c.taking) != "stage 3" {
		t.Fatalf("destination took %q and %q", calls, stagedOn(c.taking))
	}
	if now, found, readErr := s.placer.Superseded(c.id, 2); readErr != nil || !found || now != previous {
		t.Fatalf("the earlier destination changed: %+v, %v", now, readErr)
	}
}
