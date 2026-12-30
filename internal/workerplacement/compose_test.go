package workerplacement

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// Parts that are not switched on make nothing, whatever else they hold,
// and parts switched on without the controller's links or a directory for
// its reservations make no Placer either.
func TestComposeMakesNothingUnlessItIsSwitchedOnAndWhole(t *testing.T) {
	s := newSite(t)
	parts := Parts[*machine]{Scope: s.scope(teamA), Key: s.key, Reservations: Dir(t.TempDir()), Path: "/test/select"}
	if p, err := Compose(parts); !errors.Is(err, ErrOff) || p != nil {
		t.Fatalf("Compose of parts that are off = %v, %v", p, err)
	}
	parts.On = true
	if p, err := Compose(parts); err == nil || errors.Is(err, ErrOff) || p != nil {
		t.Fatalf("Compose with no links = %v, %v", p, err)
	}
}

func TestReservationStoresImageDigestOnlyForCheckedDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check func(context.Context, Reservation) error
	}{
		{"joined machine", nil},
		{"checked worker", func(context.Context, Reservation) error { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newSite(t).holding(newHolds()).cfg
			dir := Dir(t.TempDir())
			p, err := Compose(Parts[*machine]{
				On: true, Scope: cfg.Scope, Key: cfg.Key, Selector: cfg.Selector, Holder: cfg.Holder,
				Reservations: dir, Links: new(workeradmission.Links[*machine]), Check: tc.check,
				Limits: cfg.Limits, Unused: cfg.Unused, Called: cfg.Called, Now: cfg.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
			p.cfg.Authorized = cfg.Authorized
			spec := vmSpec()
			spec.ImageDigest = refX
			r, err := p.Select(t.Context(), wanted(), spec)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(dir.path(r.key()))
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err = json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if _, stored := fields["image_digest"]; stored != (tc.check != nil) {
				t.Fatalf("image_digest present = %v", stored)
			}
			saved, ok, err := dir.Load(r.key())
			if err != nil || !ok || (tc.check != nil && saved.ImageDigest != spec.ImageDigest) {
				t.Fatalf("reservation lost its image binding, err %v", err)
			}
			spec.ImageDigest = refY
			if _, err = p.Select(t.Context(), wanted(), spec); !errors.Is(err, ErrReserved) {
				t.Fatalf("changed image digest on retry = %v", err)
			}
		})
	}
}
