package sshd

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
)

// TestServiceAuditedWritesHaveCoveringTests keeps every write that
// TestAssistantWriteCallsHaveAuditRows leaves to the Assistant service a
// write of the Assistant's tools. TestTheServicesOwnWritesAreAudited in
// internal/assistant asserts an audit for each of the same list, and fails
// unless it asserted one for every method.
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
}
