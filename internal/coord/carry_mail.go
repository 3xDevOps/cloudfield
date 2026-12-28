package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// CarryMail refuses mail from a confined carried session to a session that
// is not confined, and its team memory and knowledge writes, returning the line the
// sender reads. An empty to is the session's person. Confined reports
// whether run's newest sandbox started confined, which coord.status answers
// as carried.
type CarryMail interface {
	RefuseMail(ctx context.Context, run, to domain.RunID, method string) (refused string, err error)
	RefuseMemory(ctx context.Context, run domain.RunID, method string) (refused string, err error)
	Confined(ctx context.Context, run domain.RunID) (bool, error)
}

// refuseCarriedMail applies CarryMail to a send, an ask or a reply of run.
func (s *Service) refuseCarriedMail(ctx context.Context, run domain.RunID, req protocol.Request) *protocol.Error {
	if s.cfg.CarryMail == nil {
		return nil
	}
	var to domain.RunID
	switch req.Method {
	case protocol.MethodMemoryAdd, protocol.MethodKnowledgeWrite, protocol.MethodKnowledgePropose:
		refused, err := s.cfg.CarryMail.RefuseMemory(ctx, run, req.Method)
		if err != nil {
			return &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		}
		if refused != "" {
			return &protocol.Error{Code: protocol.CodeDenied, Message: refused}
		}
		return nil
	case protocol.MethodCoordSend:
		var p protocol.CoordSendParams
		if json.Unmarshal(req.Params, &p) != nil {
			return nil
		}
		to = domain.RunID(p.ToRunID)
	case protocol.MethodCoordAsk:
		var p protocol.CoordAskParams
		if json.Unmarshal(req.Params, &p) != nil {
			return nil
		}
		to = domain.RunID(p.ToRunID)
	case protocol.MethodCoordReply:
		var p protocol.CoordReplyParams
		if json.Unmarshal(req.Params, &p) != nil || p.QuestionID == "" {
			return nil
		}
		question, err := s.cfg.Mail.GetQuestion(ctx, p.QuestionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: read question %s: %v", req.Method, p.QuestionID, err)}
		}
		to = question.FromRun
	default:
		return nil
	}
	refused, err := s.cfg.CarryMail.RefuseMail(ctx, run, to, req.Method)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	if refused != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: refused}
	}
	return nil
}
