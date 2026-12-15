package assistant

import (
	"context"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// legacySave runs the rule request's checks on a remember while
// -assistant-memory is on, where a saved preference is a judged rule. The
// person's turn, the quote and the count per message are remember's own;
// here a connector, a replaced rule and a context below server are refused,
// since remember has no chip to park on.
func (c *preferenceCaller) legacySave(ctx context.Context, replaces string) error {
	if !c.s.cfg.Memory {
		return nil
	}
	if origin, _ := c.m.turn(); origin.Door == protocol.AssistantDoorConnector {
		return &protocol.Error{Code: protocol.CodeDenied, Message: notPersonsTurn}
	}
	if replaces != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: "a saved rule is changed only by the member, with Edit in Settings → Rules; save the new words without replaces"}
	}
	level, err := unknownContext{}.Of(ctx)
	if err != nil || levelRank(level) < levelRank(protocol.ContextLevelServer) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: "preferences are saved only from a conversation that has read nothing but the member's words " +
			"and server records; send a rule request with aether_present so the member can tap Save rule"}
	}
	return nil
}
