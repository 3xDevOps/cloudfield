package assistant

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// auditedPreferences audits remember and forget, which preferenceCaller
// answers without reaching the server's dispatch and its audit.
type auditedPreferences struct {
	tools.Caller
	s *Service
	m *member
}

func (c auditedPreferences) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if c.s.cfg.AuditWrite == nil || method != protocol.MethodAssistantRemember && method != protocol.MethodAssistantForget {
		return c.Caller.Call(ctx, method, params)
	}
	return c.s.cfg.AuditWrite(ctx, c.m.id, method, params, func() (json.RawMessage, *protocol.Error) {
		return c.Caller.Call(ctx, method, params)
	})
}
