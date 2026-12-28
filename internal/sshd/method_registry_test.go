package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestServerRegistersEachMethodOnce: the control channel's method table is
// built once, in init, whatever the server's switches; a second handler for
// a method stops the binary before it serves. The member's memory and
// rules methods are each in the table.
func TestServerRegistersEachMethodOnce(t *testing.T) {
	for _, method := range []string{
		protocol.MethodAssistantMemoryList, protocol.MethodAssistantMemoryRead, protocol.MethodAssistantMemoryHistory,
		protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryShare,
		protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryQuarantineDrop,
		protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryReview,
		protocol.MethodMemberRulesList, protocol.MethodMemberRulesRead, protocol.MethodMemberRulesAdd, protocol.MethodMemberRulesEdit,
		protocol.MethodMemberRulesSetState, protocol.MethodMemberRulesUndo, protocol.MethodMemberRulesLiftHold,
		protocol.MethodMemberRulesRemove, protocol.MethodMemberRulesDismiss, protocol.MethodMemberRulesRequest,
	} {
		if methodHandlers[method] == nil {
			t.Errorf("%s has no handler", method)
		}
	}
	for method := range methodHandlers {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a second handler for %s was accepted", method)
				}
			}()
			registerMethod(method, func(*Server, context.Context, domain.MemberID, json.RawMessage) (any, *protocol.Error) {
				return nil, nil
			})
		}()
	}
}
