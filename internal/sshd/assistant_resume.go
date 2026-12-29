package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodAssistantResume, (*Server).assistantResume)
}

// assistantResume is the person's own: never the Assistant's, nor a
// connector's. The store records it as a security entry with the door and
// device it came from.
func (s *Server) assistantResume(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodAssistantResume); perr != nil {
		return nil, perr
	}
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantResumeParams](raw)
	if perr != nil {
		return nil, perr
	}
	resumed, err := svc.ResumeHold(ctx, member, p.Digest, grantWriter(ctx, member))
	var changed *assistant.ResumeChangedError
	if errors.As(err, &changed) {
		data, merr := json.Marshal(changed.List)
		if merr != nil {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: merr.Error()}
		}
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: err.Error(), Data: data}
	}
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantResumeResult{Resumed: resumed}, nil
}
