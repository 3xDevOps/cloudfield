package tools

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// switchedReads are the reads served only while a server option switch is
// on; a wake is offered none of them.
var switchedReads = []string{protocol.MethodAssistantMyMemorySearch, protocol.MethodAssistantMyMemoryRead}

func TestWakeMethodsAreToolMethods(t *testing.T) {
	t.Parallel()
	offered := map[string]bool{}
	for _, m := range wake.Methods {
		if _, ok := tiers[m]; !ok {
			t.Errorf("a wake is offered %s, which is not a method of the Assistant's tools", m)
		}
		offered[m] = true
	}
	for _, m := range switchedReads {
		if tiers[m] != tierRead {
			t.Errorf("%s is listed as a switched read but is not a read of the Assistant's tools", m)
		}
		if offered[m] {
			t.Errorf("a wake is offered %s, a read served only behind a server option", m)
		}
	}
	for m, tier := range tiers {
		if tier == tierRead && !offered[m] && !slices.Contains(switchedReads, m) {
			t.Errorf("a wake is not offered the read method %s", m)
		}
		if tier == tierReversible && offered[m] {
			t.Errorf("a wake is offered the reversible method %s", m)
		}
	}
}
