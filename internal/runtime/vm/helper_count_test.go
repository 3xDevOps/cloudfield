package vm

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

func TestSessionMeterHelpersDisabled(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-a"
	h.createStarted(key, sessionSpec(key))
	writeMeterCPU(t, h.engine, key)
	rec := mustLoad(t, h.engine, key)
	calls := 0
	h.engine.dial = func(string) (helper, error) {
		return meteredGuest{helper: h.guest(key), slots: func(context.Context) ([]guest.HelperSample, error) {
			calls++
			return nil, nil
		}}, nil
	}
	for _, enabled := range []bool{false, true} {
		rec.Helpers = enabled
		if err := h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
		meters, err := host.SessionMeters(t.Context())
		if err != nil || len(meters) != 1 {
			t.Fatalf("meters = %+v, %v", meters, err)
		}
		use, err := meters[0].Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if enabled {
			if calls != 1 || use.Helpers == nil || *use.Helpers != 0 {
				t.Fatalf("enabled: calls = %d, usage = %+v", calls, use)
			}
		} else if calls != 0 || use.Helpers != nil {
			t.Fatalf("disabled: calls = %d, usage = %+v", calls, use)
		}
	}
}
