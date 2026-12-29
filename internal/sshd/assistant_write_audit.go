package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// AuditAssistantWrite runs a write of member's Assistant that the
// Assistant's own service answers, outside dispatch, under the audit a
// dispatched write gets: its entry is written pending before run, which
// does not run without it, and its outcome is recorded after.
func (s *Server) AuditAssistantWrite(ctx context.Context, member domain.MemberID, method string, params json.RawMessage,
	run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error) {
	ctx = context.WithValue(context.WithValue(ctx, assistantCallKey{}, true), auditNoteKey{}, &auditNote{})
	if perr := s.auditIntent(ctx, member, method, params); perr != nil {
		return nil, perr
	}
	raw, perr := run()
	s.auditCall(ctx, member, method, params, raw, perr, perr == nil)
	return raw, perr
}
