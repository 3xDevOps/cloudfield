package vm

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestSetDiskBudgetAsksTheGuestAndNamesAnOlderHelper(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	r := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	if err := r.SetDiskBudget(t.Context(), id, 1<<30, 1<<29); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	g.budgetErr = fmt.Errorf("guest: set the disk budget: %w", errors.ErrUnsupported)
	g.mu.Unlock()
	if err := r.SetDiskBudget(t.Context(), id, 0, 0); !errors.Is(err, runtime.ErrDiskBudgetUnsupported) {
		t.Errorf("the budget of a helper from before the call = %v, want %v", err, runtime.ErrDiskBudgetUnsupported)
	}
	if froze, err := h.engine.freeze("run-a"); !froze || err != nil {
		t.Fatalf("freeze = %v, %v", froze, err)
	}
	if err := r.SetDiskBudget(t.Context(), id, 1<<30, 1<<29); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Errorf("the budget of a frozen VM = %v, want it refused as frozen", err)
	}
	if err := h.engine.thaw("run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.holdDisks(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDiskBudget(t.Context(), id, 1<<30, 1<<29); err == nil {
		t.Error("the budget of a halted VM was set")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if want := [][2]int64{{1 << 30, 1 << 29}, {0, 0}}; !slices.Equal(g.budgets, want) {
		t.Errorf("the guest was given the budgets %v, want %v", g.budgets, want)
	}
}
