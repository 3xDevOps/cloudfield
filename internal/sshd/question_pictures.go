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
	if a.Version != q.Version || (a.Key != "" && a.Key == q.AnswerKey) {
		return nil
	}
	takes, err := s.takesAnswer(ctx, q)
	if err != nil {
		return rpcError(err)
	}
	if !takes {
		return nil
	}
	i := slices.IndexFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == a.OptionID })
	if i < 0 || len(q.Options[i].Pictures) == 0 {
		return nil
	}
	option := slices.Clone(q.Options[i : i+1])
	option[0].Pictures = slices.Clone(option[0].Pictures)
	if err = s.markExpiredPictures(ctx, q, option, map[string]bool{}); err != nil {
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

// takesAnswer reports whether q would record an answer now: its workspace
// has questions on, and it is open while its session is live or, for mail,
// while that session is an ended attached subsession whose parent is live,
// or it is defaulted while its session is live.
func (s *Server) takesAnswer(ctx context.Context, q *store.Question) (bool, error) {
	if q.State != protocol.QuestionOpen && q.State != protocol.QuestionDefaulted {
		return false, nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, q.WorkspaceID)
	if err != nil || !ws.Questions {
		return false, err
	}
	run, err := s.cfg.Store.GetRun(ctx, q.RunID)
	if err != nil || !run.Status.Terminal() {
		return err == nil, err
	}
	if q.State == protocol.QuestionDefaulted || q.Source == store.QuestionFromNeedsInput || !run.OutcomeHeld() {
		return false, nil
	}
	parent, err := s.cfg.Store.GetRun(ctx, run.ParentRunID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && !parent.Status.Terminal(), err
}

// markExpiredPictures marks each picture of q's options whose packet is
// gone or past its expiry; only q's session's packets in its workspace
// count. expired holds what it read, so a reply reads each packet once.
func (s *Server) markExpiredPictures(ctx context.Context, q *store.Question, options []store.QuestionOption, expired map[string]bool) error {
	now := time.Now()
	for i := range options {
		for j := range options[i].Pictures {
			p := &options[i].Pictures[j]
			key := string(q.RunID) + "/" + p.PacketID
			gone, read := expired[key]
			if !read {
				packet, err := s.cfg.Store.GetRunEvidencePacket(ctx, q.WorkspaceID, q.RunID, p.PacketID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				gone = err != nil || packet == nil || packet.Expired(now)
				expired[key] = gone
			}
			p.Expired = gone
		}
	}
	return nil
}
