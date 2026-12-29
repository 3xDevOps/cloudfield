package sshd

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type heldLine string

var heldAt = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func (h heldLine) Held(domain.RunID) domain.RunHeld {
	return domain.RunHeld{Lines: []string{string(h)}, Frozen: true, MemorySavedAt: heldAt,
		LastFrozen: &domain.HeldSpan{From: heldAt, To: heldAt.Add(time.Minute)}}
}

// run.held reads like run.get: a member who cannot reach the run is
// refused exactly as for a run that does not exist.
func TestRunHeldIsRefusedAsRunGet(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	for _, who := range []string{"A", "U", "N"} {
		w.sameAsMissing(t, who, protocol.MethodRunHeld, protocol.RunIDParams{RunID: string(w.runB.ID)}, protocol.RunIDParams{RunID: noRun})
	}
	for _, who := range []string{"A", "U", "S"} {
		var got protocol.RunHeld
		if err := w.call(t, who, protocol.MethodRunHeld, protocol.RunIDParams{RunID: string(w.runUA.ID)}, &got); err != nil || !slices.Equal(got.Lines, []string{"held"}) {
			t.Fatalf("%s run.held of a run they reach = %+v, %v", who, got, err)
		}
		if !got.FrozenBeforeRestart || got.FrozenSince != nil || got.MemorySavedAt == nil || *got.MemorySavedAt != "2026-11-30T12:00:00Z" ||
			got.LastFrozen == nil || *got.LastFrozen != (protocol.HeldSpan{From: "2026-11-30T12:00:00Z", To: "2026-11-30T12:01:00Z"}) || got.LastMemorySave != nil {
			t.Fatalf("%s run.held's freeze and save = %+v", who, got)
		}
	}
}
