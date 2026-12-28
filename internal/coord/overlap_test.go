package coord

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEnhancedOverlapDoesNotNeedAWakeableMailbox(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.Waker, c.WakeAdmission = waker, allowHookWake
		c.PeerRisks = func(context.Context, domain.RunID, domain.RunID) map[string]string {
			return map[string]string{"shared.go": "conflict"}
		}
	})
	self := h.run(0)
	h.peers.pair(self, h.run(1), "shared.go")
	var got []string
	h.svc.cfg.SteerOverlap = func(_ context.Context, _ domain.RunID, text string) (bool, error) {
		got = append(got, text)
		return true, nil
	}
	h.svc.steerEnhancedOverlap(self)
	if len(got) != 0 {
		t.Fatal("steered an idle session")
	}
	waker.inFlight = true
	h.svc.steerEnhancedOverlap(self)
	check := h.svc.cfg.PeerRisks
	h.svc.cfg.PeerRisks = func(context.Context, domain.RunID, domain.RunID) map[string]string { return nil }
	h.svc.steerEnhancedOverlap(self)
	h.svc.cfg.PeerRisks = check
	h.svc.steerEnhancedOverlap(self)
	if len(got) != 1 || !strings.Contains(got[0], "shared.go") || !strings.Contains(got[0], "send --to") {
		t.Fatalf("want exactly one in-turn alert: %q", got)
	}
}

func TestPendingPeerDoesNotHideAReadyConflict(t *testing.T) {
	h := newHarness(t, 3)
	self, ready, busy := h.run(0), h.run(1), h.run(2)
	h.peers.hub(self, []domain.RunID{ready, busy}, "shared.go")
	h.svc.cfg.PeerRisks = func(_ context.Context, _, peer domain.RunID) map[string]string {
		if peer == busy {
			return nil
		}
		return map[string]string{"shared.go": "conflict"}
	}
	got := h.svc.overlapState(t.Context(), self)
	if !strings.Contains(got, string(ready)) || strings.Contains(got, string(busy)) {
		t.Fatalf("partial alert: %q", got)
	}
	h.svc.enhancedOverlaps[self] = got
	if next := h.svc.overlapState(t.Context(), self); next != got {
		t.Fatalf("same pending peer re-announced the conflict: %q", next)
	}
}

func TestPeerAlertPrioritizesConflictsWithoutAnnouncingDisjointEdits(t *testing.T) {
	h := newHarness(t, 2)
	self, peer := h.run(0), h.run(1)
	h.peers.pair(self, peer, "a", "b", "c", "d")
	findings := map[string]string{"a": "info", "b": "info", "c": "info"}
	h.svc.cfg.PeerRisks = func(context.Context, domain.RunID, domain.RunID) map[string]string { return findings }
	ctx := t.Context()
	for _, level := range []string{"unknown", "info", "warning", "conflict"} {
		findings["d"] = level
		if level == "conflict" {
			findings["c"] = "warning"
		}
		status := discover(t, h, protocol.CoordStatusParams{})
		if len(status.Peers) != 1 || status.Peers[0].Risk != level || len(status.Peers[0].Files) != 2 {
			t.Fatalf("compact %s: %+v", level, status.Peers)
		}
		state := h.svc.overlapState(ctx, self)
		if level == "info" || level == "unknown" {
			if state != "" {
				t.Fatalf("passive overlap interrupted the session: %s", state)
			}
			continue
		}
		if status.Peers[0].Files[0] != "d" || !strings.Contains(state, `"files":["d"]`) || !strings.Contains(state, string(peer)) || !strings.Contains(state, "task 1") || !strings.Contains(state, level) {
			t.Fatalf("%s: strongest risk missing from %s or %+v", level, state, status.Peers)
		}
		t.Log(protocol.CoordOverlapContext(state))
	}
}
