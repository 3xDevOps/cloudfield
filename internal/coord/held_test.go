package coord

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type fakeHeld struct {
	mu    sync.Mutex
	lines map[domain.RunID][]string
	asked []domain.RunID
}

func (f *fakeHeld) Held(run domain.RunID) domain.RunHeld {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, run)
	return domain.RunHeld{Lines: f.lines[run]}
}

// TestStatusCarriesOnlyTheCallersHeldLines shows an agent what held its
// own VM back, never a peer's, in both status returns.
func TestStatusCarriesOnlyTheCallersHeldLines(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		held := &fakeHeld{}
		h := newHarness(t, 2, func(c *Config) { c.Held, c.Disabled = held, disabled })
		mine, peer := h.run(0), h.run(1)
		held.lines = map[domain.RunID][]string{
			mine: {"This session's VM waited for CPU in 38% of the last minute: the machine is busy."},
			peer: {"This session's VM was saved to disk for memory for 10 min, until 2 min ago."},
		}
		st, err := h.svc.Status(context.Background(), mine)
		if err != nil {
			t.Fatalf("Status (disabled %v): %v", disabled, err)
		}
		if !slices.Equal(st.Held, held.lines[mine]) || !slices.Equal(held.asked, []domain.RunID{mine}) {
			t.Fatalf("disabled %v: held = %q after asking for %v, want only %s's lines", disabled, st.Held, held.asked, mine)
		}
		if !disabled && !slices.ContainsFunc(st.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(peer) }) {
			t.Fatalf("status peers = %+v, want the peer listed", st.Peers)
		}

		held.lines = nil
		if st, err = h.svc.Status(context.Background(), mine); err != nil || st.Held != nil {
			t.Fatalf("disabled %v: held = %q (err %v) with no lines, want none", disabled, st.Held, err)
		}
		if out, _ := json.Marshal(st); strings.Contains(string(out), `"held"`) {
			t.Fatalf("status = %s, want no held field", out)
		}
	}

	h := newHarness(t, 1)
	if st, err := h.svc.Status(context.Background(), h.run(0)); err != nil || st.Held != nil {
		t.Fatalf("held = %q (err %v) without a seam, want none", st.Held, err)
	}
}
