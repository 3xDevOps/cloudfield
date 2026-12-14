package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type checkoutReader interface {
	CheckoutState(run domain.RunID) (gitengine.CheckoutState, bool)
}

// currentRevision is run's checkout HEAD now; known is false when its diff
// watch does not know it, and head is empty when the checkout is not
// HEAD's tree or changed since the watch's last snapshot.
func (s *Server) currentRevision(run domain.RunID) (head string, known bool) {
	git, ok := s.cfg.Git.(checkoutReader)
	if !ok {
		return "", false
	}
	state, known := git.CheckoutState(run)
	if !known || !state.Clean || state.Changed.After(state.At) {
		return "", known
	}
	return state.Head, true
}

// picturesOutOfDate refuses an answer that picks an option whose pictures
// can no longer back it: a packet expired, or a picture verified at a
// revision that is not the asking session's clean checkout now, when that
// is known. Words, a replay and an answer to another version pass, the
// last to be refused as version_changed.
func (s *Server) picturesOutOfDate(ctx context.Context, q *store.Question, a store.QuestionAnswer) *protocol.Error {
	if a.OptionID == "" || (a.Version != 0 && a.Version != q.Version) || (a.Key != "" && a.Key == q.AnswerKey) {
		return nil
	}
	i := slices.IndexFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == a.OptionID })
	if i < 0 || len(q.Options[i].Pictures) == 0 {
		return nil
	}
	option := slices.Clone(q.Options[i : i+1])
	option[0].Pictures = slices.Clone(option[0].Pictures)
	if err := s.markExpiredPictures(ctx, option, map[string]bool{}); err != nil {
		return rpcError(err)
	}
	head, known := s.currentRevision(q.RunID)
	for j, p := range option[0].Pictures {
		why := ""
		switch {
		case p.Expired:
			why = fmt.Sprintf("picture %d's packet %s has expired", j+1, p.PacketID)
		case p.Verified && known && head != p.Revision:
			why = fmt.Sprintf("picture %d was taken at %s and the session's checkout has changed since", j+1, p.Revision)
		default:
			continue
		}
		data, _ := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesOutOfDate, Version: q.Version, State: q.State})
		return &protocol.Error{Code: protocol.CodeConflict, Data: data, Message: fmt.Sprintf(
			"%s: option %s shows pictures that are out of date (%s); ask the session for new pictures, or answer in words",
			protocol.MethodQuestionAnswer, a.OptionID, why)}
	}
	return nil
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
