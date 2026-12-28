package coord

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
		st, err := h.svc.ownStatus(context.Background(), mine, protocol.CoordStatusParams{Full: true})
		if err != nil {
			t.Fatalf("Status (disabled %v): %v", disabled, err)
		}
		if !slices.Equal(st.VMHeldBack, held.lines[mine]) || !slices.Equal(held.asked, []domain.RunID{mine}) {
			t.Fatalf("disabled %v: held = %q after asking for %v, want only %s's lines", disabled, st.VMHeldBack, held.asked, mine)
		}
		if !disabled && !slices.ContainsFunc(st.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(peer) }) {
			t.Fatalf("status peers = %+v, want the peer listed", st.Peers)
		}
		if hook, hookErr := h.svc.hookRunStatus(context.Background(), mine); hookErr != nil || hook.VMHeldBack != nil || len(held.asked) != 1 {
			t.Fatalf("disabled %v: a hook's status = %q (err %v) after asking for %v, want no lines and nothing asked", disabled, hook.VMHeldBack, hookErr, held.asked)
		}

		held.lines = nil
		if st, err = h.svc.ownStatus(context.Background(), mine, protocol.CoordStatusParams{Full: true}); err != nil || st.VMHeldBack != nil {
			t.Fatalf("disabled %v: held = %q (err %v) with no lines, want none", disabled, st.VMHeldBack, err)
		}
		if out, _ := json.Marshal(st); strings.Contains(string(out), `"vm_held_back"`) {
			t.Fatalf("status = %s, want no held field", out)
		}
	}

	h := newHarness(t, 1)
	if st, err := h.svc.ownStatus(context.Background(), h.run(0), protocol.CoordStatusParams{}); err != nil || st.VMHeldBack != nil {
		t.Fatalf("held = %q (err %v) without a seam, want none", st.VMHeldBack, err)
	}
}
