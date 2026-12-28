package tools

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/class/classtest"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEveryStateChangingMethodHasAClass(t *testing.T) {
	methods := []string{protocol.MethodRunAdopt, protocol.MethodRunReview}
	for method, tier := range tiers {
		if tier != tierRead || grant.Acts(method) {
			methods = append(methods, method)
		}
	}
	for _, method := range methods {
		row, ok := classtest.Methods[method]
		if !ok || row.Class == class.Unset {
			t.Errorf("%s changes state and has no class", method)
			continue
		}
		if _, restricted, _ := grant.Capability(method, false); restricted != row.Restricted {
			t.Errorf("%s: restricted %v, its row says %v", method, restricted, row.Restricted)
		}
	}
}

// TestOwnMemberMethodsArePlain: methods that act on the Assistant's own
// member only, reversibly and with nothing outward, are plain and not
// restricted.
func TestOwnMemberMethodsArePlain(t *testing.T) {
	for method, why := range map[string]string{
		protocol.MethodAssistantMyMemoryWrite:  "writes the member's own memory, never team/, undone with assistant.memory.undo",
		protocol.MethodAssistantMyMemoryRetire: "retires an entry of the member's own memory, undone with assistant.memory.undo",
		protocol.MethodAssistantPresent:        "shows a screen to the member, nothing outward",
	} {
		row := classtest.Methods[method]
		if row.Class != class.Plain || row.Restricted || tiers[method] != tierReversible {
			t.Errorf("%s (%s): class %v restricted %v tier %v; want plain, not restricted, reversible", method, why, row.Class, row.Restricted, tiers[method])
		}
	}
}
