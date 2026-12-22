package workerplacement

import (
	"errors"
	"testing"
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
