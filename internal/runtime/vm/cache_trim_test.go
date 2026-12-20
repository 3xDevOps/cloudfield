package vm

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestTrimCacheAsksTheGuestAndTakesAnOlderHelperForDone(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	if err := h.engine.trimCache(t.Context(), "run-a", 8<<30); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	g.trimErr = fmt.Errorf("guest: trim the cache: %w", errors.ErrUnsupported)
	g.mu.Unlock()
	if err := h.engine.trimCache(t.Context(), "run-a", 8<<30); err != nil {
		t.Errorf("the trim of a helper from before the call = %v, want done", err)
	}
	if err := h.engine.holdDisks(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.trimCache(t.Context(), "run-a", 8<<30); err == nil {
		t.Error("the trim of a halted VM succeeded")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if want := []uint64{8 << 30, 8 << 30}; !slices.Equal(g.trims, want) {
		t.Errorf("the guest was asked to trim to %v, want %v", g.trims, want)
	}
}
