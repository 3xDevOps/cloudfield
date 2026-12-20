package vm

import (
	"strings"
	"testing"
)

// TestMonitorTakesOnlyAUnitID checks that the monitor refuses, before it
// changes anything, an id outside the unit ids, and says what to do about
// a launch file without one.
func TestMonitorTakesOnlyAUnitID(t *testing.T) {
	for _, id := range []int{-1, 1000, firstUnitID - 1, lastUnitID + 1, 1 << 32} {
		if _, err := takeUnitID(id); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("takeUnitID(%d) = %v, want it refused", id, err)
		}
	}
	if _, err := takeUnitID(0); err == nil || !strings.HasPrefix(err.Error(), "vm monitor: restart the server:") {
		t.Errorf("takeUnitID(0) = %v, want it refused, naming the restart", err)
	}
}
