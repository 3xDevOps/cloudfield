package workerplacement

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// later is the controller that follows s's own over the same reservations,
// at the next epoch and under another key when rotated. Its hooks are those
// of s's own, which fail the test when asked for any scope but that one: a
// later controller asks nothing for a reservation it did not make.
func (s *site) later(rotated bool) *Placer {
	s.t.Helper()
	cfg := s.placer(teamA).cfg
	cfg.Scope.Epoch++
	if rotated {
		cfg.Key = seeded(9)
		cfg.Scope.Controller = placementv1.ControllerName(public(cfg.Key))
	}
	p, err := New(cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	return p
}

// A reservation the team's controller stored at an earlier epoch is told
// apart from one reserved for another VM, whether the key changed with the
// epoch or not. It is refused as before, read as it was stored, and
// nothing asks for it or stores it anew.
func TestAReservationOfAnEarlierEpochIsSuperseded(t *testing.T) {
	for _, c := range []struct {
		name          string
		rotated, made bool
	}{
		{"a create that selected nothing, after the epoch rose", false, false},
		{"a create that selected nothing, after the epoch rose under another key", true, false},
		{"a made VM, after the epoch rose", false, true},
		{"a made VM, after the epoch rose under another key", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t)
			if !c.made {
				s.service.down = ErrUnavailable
			}
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); c.made != (err == nil) {
				t.Fatalf("Create at the earlier epoch: %v", err)
			}
			old, saves, asked, stated := s.kept(), s.store.saves, len(s.service.asked), len(s.machine.stated)
			p := s.later(c.rotated)

			refused := map[string]error{}
			_, refused["Create"] = p.Create(t.Context(), wanted(), vmSpec())
			_, refused["Select"] = p.Select(t.Context(), wanted(), vmSpec())
			_, _, refused["Reservation"] = p.Reservation("run-1", 1)
			_, refused["Close"] = p.Close("run-1", 1)
			_, refused["Settle"] = p.Settle("run-1", 1)
			if c.made {
				_, refused["FirstBoot"] = p.FirstBoot(t.Context(), "run-1", 1)
			}
			for call, err := range refused {
				if !errors.Is(err, ErrSuperseded) || !errors.Is(err, ErrReserved) {
					t.Errorf("%s at the later epoch = %v", call, err)
				}
			}
			if r, ok, err := p.Superseded("run-1", 1); err != nil || !ok || r != old {
				t.Errorf("Superseded = %+v, %v, %v, want %+v", r, ok, err, old)
			}
			if s.kept() != old || s.store.saves != saves || len(s.service.asked) != asked || len(s.machine.stated) != stated || s.machine.booted != 0 {
				t.Errorf("after %d saves the reservation is %+v; the service was asked %d times, the worker %d and it started %d", s.store.saves, s.kept(), len(s.service.asked), len(s.machine.stated), s.machine.booted)
			}
		})
	}
}

// Only an earlier epoch is superseded. A controller below the stored
// epoch, and one of another key at the same epoch, are refused as before
// and read nothing: nothing here orders two keys at one epoch. A
// controller's own reservation is not superseded.
func TestOnlyAnEarlierEpochIsSuperseded(t *testing.T) {
	s := newSite(t)
	own := s.placer(teamA)
	if _, err := own.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	old, saves := s.kept(), s.store.saves
	other := seeded(9)
	for name, edit := range map[string]func(*Config){
		"an earlier epoch": func(c *Config) { c.Scope.Epoch-- },
		"another key at the same epoch": func(c *Config) {
			c.Key, c.Scope.Controller = other, placementv1.ControllerName(public(other))
		},
		"another key at an earlier epoch": func(c *Config) {
			c.Key, c.Scope.Controller = other, placementv1.ControllerName(public(other))
			c.Scope.Epoch--
		},
	} {
		cfg := own.cfg
		edit(&cfg)
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		refused := map[string]error{}
		_, refused["Create"] = p.Create(t.Context(), wanted(), vmSpec())
		_, refused["Select"] = p.Select(t.Context(), wanted(), vmSpec())
		_, refused["FirstBoot"] = p.FirstBoot(t.Context(), "run-1", 1)
		_, _, refused["Reservation"] = p.Reservation("run-1", 1)
		_, refused["Close"] = p.Close("run-1", 1)
		_, refused["Settle"] = p.Settle("run-1", 1)
		_, _, refused["Superseded"] = p.Superseded("run-1", 1)
		for call, callErr := range refused {
			if !errors.Is(callErr, ErrReserved) || errors.Is(callErr, ErrSuperseded) {
				t.Errorf("%s at %s = %v", call, name, callErr)
			}
		}
		if r, ok, _ := p.Superseded("run-1", 1); ok || r != (Reservation{}) {
			t.Errorf("Superseded at %s read %+v", name, r)
		}
	}
	if r, ok, err := own.Superseded("run-1", 1); ok || err != nil || r != (Reservation{}) {
		t.Errorf("Superseded of a controller's own reservation = %+v, %v, %v", r, ok, err)
	}
	if _, ok, err := s.later(false).Superseded("run-1", 2); ok || err != nil {
		t.Errorf("Superseded of a generation never asked for = %v, %v", ok, err)
	}
	if s.kept() != old || s.store.saves != saves || len(s.service.asked) != 1 || len(s.machine.stated) != 1 || s.machine.booted != 0 {
		t.Errorf("after %d saves the reservation is %+v; the service was asked %d times and the worker %d", s.store.saves, s.kept(), len(s.service.asked), len(s.machine.stated))
	}
}

// A later controller never takes up a superseded generation. What it
// creates is the next generation: a create ID and calls of its own, under a
// statement at its own epoch, with the earlier reservation left as stored.
func TestASupersededGenerationIsPassedOver(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	old := s.kept()
	cfg := s.placer(teamA).cfg
	cfg.Scope.Epoch++
	next := Assignment{Worker: workerX, Epoch: cfg.Scope.Epoch, Seq: 1, Ref: refY}
	s.service.seq, s.service.ref = next.Seq, next.Ref
	cfg.Authorized = func(context.Context, Scope, string) (Assignment, error) { return next, nil }
	cfg.Limits = func(context.Context, Scope, Request) error { return nil }
	cfg.Unused = func(context.Context, Scope, string, int64) error { return nil }
	cfg.Worker = func(context.Context, Scope, Assignment) (Calls, error) { return s.machine, nil }
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := wanted()
	if _, err = p.Create(t.Context(), want, vmSpec()); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("Create of the superseded generation = %v", err)
	}
	want.Generation++
	reply, err := p.Create(t.Context(), want, vmSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("Create of the next generation = %v, %v", reply, err)
	}
	made, ok, err := p.Reservation("run-1", want.Generation)
	if err != nil || !ok || made.scope() != cfg.Scope {
		t.Fatalf("Reservation of the next generation = %+v, %v, %v", made, ok, err)
	}
	if made.Request.CreateID == old.Request.CreateID || made.Create.ID == old.Create.ID || made.Boot.ID == old.Boot.ID {
		t.Errorf("the next generation's create %+v shares an ID with the superseded one %+v", made, old)
	}
	st, _ := made.Statement()
	if len(s.machine.stated) != 2 || s.machine.stated[1] != st || st.Epoch != cfg.Scope.Epoch || st.Generation != want.Generation || st.Seq != next.Seq {
		t.Errorf("the worker was sent %+v, and the reservation states %+v", s.machine.stated, st)
	}
	if s.kept() != old {
		t.Errorf("the superseded reservation is now %+v, and was %+v", s.kept(), old)
	}
}
