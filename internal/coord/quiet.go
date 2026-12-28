package coord

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// boundedWaker is a SessionWaker that answers Wakeable within a limit and
// says when it could not tell, as the scheduler does.
type boundedWaker interface {
	WakeableWithin(ctx context.Context, run domain.RunID) (bool, error)
}

// SleepHolds reports what a stopped server would leave owed here, one
// line each: the sessions with unread mail that the server still means to
// start a turn for, as sweepEnhancedWakes would try again. Mail a turn was
// started for, that an agent took, or that is kept for a protected
// session holds nothing, nor does mail that starts no turn (quietMail). Mail or a session it cannot read within ctx is a
// hold.
func (s *Service) SleepHolds(ctx context.Context) []string {
	mail, ok := s.cfg.Mail.(store.UnackedRunMessageIDsStore)
	if !ok || s.cfg.Waker == nil || s.cfg.WakeAdmission == nil {
		return nil
	}
	s.mu.Lock()
	runs := make(map[domain.RunID]struct{}, len(s.listeners))
	for key := range s.listeners {
		runs[key.run] = struct{}{}
	}
	s.mu.Unlock()
	wakeable := func(_ context.Context, run domain.RunID) (bool, error) { return s.cfg.Waker.Wakeable(run), nil }
	if w, bounded := s.cfg.Waker.(boundedWaker); bounded {
		wakeable = w.WakeableWithin
	}
	owed := 0
	for run := range runs {
		ids, err := mail.ListUnackedRunMessageIDs(ctx, run, protocol.CoordMaxUnread)
		if err != nil {
			return []string{"state unknown: unread mail could not be read: " + err.Error()}
		}
		var read map[string]struct{}
		if len(ids) < protocol.CoordMaxUnread {
			read = s.readInTurn(run)
		}
		if !s.owedMail(run, ids, read) {
			continue
		}
		quiet, err := s.quietMail(ctx, run, ids)
		if err != nil {
			return []string{"state unknown: unread mail could not be read: " + err.Error()}
		}
		ids = slices.DeleteFunc(ids, func(id string) bool {
			_, ok := quiet[id]
			return ok
		})
		if !s.owedMail(run, ids, read) {
			continue
		}
		// The server starts no turn for a protected session (WakeAdmission),
		// so its mail is kept for the person who lifts the protection.
		switch r, rerr := s.cfg.Self(ctx, run); {
		case errors.Is(rerr, store.ErrNotFound), rerr == nil && r == nil:
		case rerr != nil:
			return []string{"state unknown: a session with unread mail could not be read: " + rerr.Error()}
		case !r.Protected:
			takes, werr := wakeable(ctx, run)
			if werr != nil {
				return []string{"state unknown: a session with unread mail could not be read: " + werr.Error()}
			}
			if takes {
				owed++
			}
		}
	}
	switch owed {
	case 0:
		return nil
	case 1:
		return []string{"1 session has unread mail it is still to be started for"}
	}
	return []string{fmt.Sprintf("%d sessions have unread mail they are still to be started for", owed)}
}

// owedMail reports whether ids holds a message no turn was started for
// and no agent took, as unwoken does, and changes nothing: the look may
// work from an inbox read before a turn was recorded.
func (s *Service) owedMail(run domain.RunID, ids []string, read map[string]struct{}) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	woken := s.enhancedWoken[run]
	for _, id := range ids {
		_, prompted := woken[id]
		if _, taken := read[id]; !prompted && !taken {
			return true
		}
	}
	return false
}
