package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestHeldOrderTimes(t *testing.T) {
	end := t0.Add(time.Hour)
	for _, c := range []struct {
		name          string
		first, second time.Time
		want          error
	}{
		{"at entry", end, end, ErrExpired},
		{"after ready", t0, end, ErrExpired},
		{"earlier reading", t0, t0.Add(-signed.ClockTolerance - time.Second), ErrNotYetValid},
		{"before end", t0, end.Add(-time.Second), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldWorld(t, nil)
			envelope := h.order(nil)
			before := h.stored()
			now := c.first
			h.w.cfg.InventoryClock = func() time.Time { return now }
			ready, moved := false, false
			stop := errors.New("stop")
			_, err := h.w.RetireHeldVM(t.Context(), "o", "c", string(signed.MachineOrder), envelope, []ed25519.PublicKey{h.s.placement.Public().(ed25519.PublicKey)}, t0, func(context.Context, HeldVM) error {
				ready = true
				now = c.second
				return nil
			}, func(context.Context, HeldVM) error { moved = true; return stop })
			if ready != c.first.Before(end) {
				t.Fatalf("ready = %v, err = %v", ready, err)
			}
			if c.want != nil {
				if !errors.Is(err, c.want) || moved || !bytes.Equal(before, h.stored()) || len(h.w.retiring) != 0 {
					t.Fatalf("moved = %v, err = %v", moved, err)
				}
				return
			}
			bound := h.state().Retiring[heldTeam]
			if !errors.Is(err, stop) || !moved || !bound.BoundAt.Equal(c.second) || bound.Envelope != envelope {
				t.Fatalf("bound at %v, moved = %v, err = %v", bound.BoundAt, moved, err)
			}
			now = end
			if _, err = h.retire(envelope); !errors.Is(err, ErrExpired) || len(h.asked) != 0 || h.state().Retiring[heldTeam] != bound {
				t.Fatalf("repeat: %v", err)
			}
		})
	}
}

func TestHeldOrderAtBindingTime(t *testing.T) {
	h := newHeldWorld(t, nil)
	before := h.stored()
	end := t0.Add(time.Minute)
	now := t0
	ready, moved := false, false
	placement := h.w.cfg.Placement
	h.w.cfg.InventoryClock = func() time.Time { return now }
	h.w.cfg.Placement = func(at time.Time) []ed25519.PublicKey {
		if !at.Before(end) {
			return nil
		}
		if ready {
			now = end
		}
		return placement(at)
	}
	_, err := h.w.RetireHeldVM(t.Context(), "o", "c", string(signed.MachineOrder), h.order(nil), placement(t0), t0,
		func(context.Context, HeldVM) error { ready = true; return nil },
		func(context.Context, HeldVM) error { moved = true; return nil })
	if !ready || !now.Equal(end) || err == nil || moved || len(h.w.retiring) != 0 || !bytes.Equal(before, h.stored()) {
		t.Fatalf("ready = %v, moved = %v, err = %v", ready, moved, err)
	}
}
