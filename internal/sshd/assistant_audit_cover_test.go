package sshd

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
)

// TestServiceAuditedWritesHaveCoveringTests keeps every write of the
// Assistant's tools covered by an audit test: one the server answers is
// called by TestAssistantWriteCallsHaveAuditRows, and one the Assistant
// service answers is in assistant.ServiceAudited, for each of which
// TestTheServicesOwnWritesAreAudited in internal/assistant asserts an
// audit and fails unless it asserted one for every method.
func TestServiceAuditedWritesHaveCoveringTests(t *testing.T) {
	t.Parallel()
	if len(assistant.ServiceAudited) == 0 {
		t.Fatal("the Assistant service audits no write")
	}
	writes := tools.WriteMethods()
	for _, method := range assistant.ServiceAudited {
		if !slices.Contains(writes, method) {
			t.Errorf("%s is left to the Assistant service but is not a write of the Assistant's tools", method)
		}
	}
	for _, method := range writes {
		if _, served := methodHandlers[method]; !served && !slices.Contains(assistant.ServiceAudited, method) {
			t.Errorf("%s is a write of the Assistant's tools that neither the server answers nor assistant.ServiceAudited lists", method)
		}
	}
}
