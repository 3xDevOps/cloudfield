package tools

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/wake"
)

func TestWakeMethodsAreToolMethods(t *testing.T) {
	t.Parallel()
	offered := map[string]bool{}
	for _, m := range wake.Methods {
		if _, ok := tiers[m]; !ok {
			t.Errorf("a wake is offered %s, which is not a method of the Assistant's tools", m)
		}
		offered[m] = true
	}
	for m, tier := range tiers {
		if tier == tierRead && !offered[m] {
			t.Errorf("a wake is not offered the read method %s", m)
		}
		if tier == tierReversible && offered[m] {
			t.Errorf("a wake is offered the reversible method %s", m)
		}
	}
}
