package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// picturesOutOfDate refuses an answer that picks an option whose
// pictures' packet has expired. It reads the question again and judges
// only an answer the question would take: an option of the version it is
// at, named explicitly, that is not a replay, to a question open, or
// defaulted while its session is live. Every other answer is left to
// question.answer's own refusals.
func (s *Server) picturesOutOfDate(ctx context.Context, svc QuestionService, a store.QuestionAnswer) *protocol.Error {
	if a.OptionID == "" || a.Version == 0 {
		return nil
	}
	q, err := svc.Question(ctx, a.ID)
	if err != nil {
		return rpcError(err)
	}
	if a.Version != q.Version || (a.Key != "" && a.Key == q.AnswerKey) || !s.takesAnswer(ctx, q) {
		return nil
	}
	i := slices.IndexFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == a.OptionID })
	if i < 0 || len(q.Options[i].Pictures) == 0 {
		return nil
	}
	option := slices.Clone(q.Options[i : i+1])
	option[0].Pictures = slices.Clone(option[0].Pictures)
	if err = s.markExpiredPictures(ctx, option, map[string]bool{}); err != nil {
		return rpcError(err)
	}
	for j, p := range option[0].Pictures {
		if !p.Expired {
			continue
		}
		data, _ := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesOutOfDate, Version: q.Version, State: q.State})
		return &protocol.Error{Code: protocol.CodeConflict, Data: data, Message: fmt.Sprintf(
			"%s: option %s shows pictures that are out of date (picture %d's packet %s has expired); ask the session for new pictures, or answer in words",
			protocol.MethodQuestionAnswer, a.OptionID, j+1, p.PacketID)}
	}
	return nil
}

func (s *Server) takesAnswer(ctx context.Context, q *store.Question) bool {
	switch q.State {
	case protocol.QuestionOpen:
		return true
	case protocol.QuestionDefaulted:
		run, err := s.cfg.Store.GetRun(ctx, q.RunID)
		return err == nil && !run.Status.Terminal()
	}
	return false
}

// markExpiredPictures marks each picture of options whose packet is gone
// or past its expiry. expired holds what it read by packet, so a reply
// reads each packet once.
func (s *Server) markExpiredPictures(ctx context.Context, options []store.QuestionOption, expired map[string]bool) error {
	now := time.Now()
	for i := range options {
		for j := range options[i].Pictures {
			p := &options[i].Pictures[j]
			gone, read := expired[p.PacketID]
			if !read {
				packet, err := s.cfg.Store.GetEvidencePacket(ctx, p.PacketID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				gone = err != nil || packet == nil || packet.Expired(now)
				expired[p.PacketID] = gone
			}
			p.Expired = gone
		}
	}
	return nil
}
