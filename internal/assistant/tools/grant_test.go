package tools

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/grant"
)

// TestEveryActionHasAGrantCapability: each method the assistant may call
// that changes state names the capability a grant needs for it, is never
// granted, or is ungranted, so the dispatch backstop sees it; no read is.
func TestEveryActionHasAGrantCapability(t *testing.T) {
	for method, tier := range tiers {
		if acts := grant.Acts(method); acts != (tier != tierRead) {
			t.Errorf("%s (%s): grant.Acts = %v; map it, list it as restricted or ungranted in internal/grant, or remove it there", method, tier, acts)
		}
	}
}
