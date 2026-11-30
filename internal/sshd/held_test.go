package sshd

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type heldLine string

func (h heldLine) Held(domain.RunID) domain.RunHeld {
	return domain.RunHeld{Lines: []string{string(h)}}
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
	}
}
