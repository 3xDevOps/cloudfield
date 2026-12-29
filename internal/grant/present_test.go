package grant

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestPresentIsUngranted(t *testing.T) {
	if !Acts(protocol.MethodAssistantPresent) {
		t.Fatal("assistant.present does not act")
	}
	if c, restricted, ok := Capability(protocol.MethodAssistantPresent, false); ok || restricted || c != "" {
		t.Fatalf("Capability = %q, %v, %v; want no capability", c, restricted, ok)
	}
}
