package tools

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestEveryActionHasAGrantCapability: each method the assistant may call
// that changes state names the capability a grant needs for it, is never
// granted, or is listed here as one no capability names.
func TestEveryActionHasAGrantCapability(t *testing.T) {
	ungranted := map[string]bool{protocol.MethodMemoryAdd: true}
	for method, tier := range tiers {
		if tier == tierRead {
			continue
		}
		_, restricted, ok := grant.Capability(method, tier == tierConfirmed)
		if !restricted && !ok && !ungranted[method] {
			t.Errorf("%s (%s) names no grant capability: map it in internal/grant or list it as ungranted", method, tier)
		}
	}
}
