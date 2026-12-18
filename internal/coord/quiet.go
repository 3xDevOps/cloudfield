package coord

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// SleepHolds reports what a stopped server would leave owed here, one
// line each: the sessions with unread mail that the server still means to
// start a turn for, as sweepEnhancedWakes would try again. Mail a turn was
// started for, or that an agent took, holds nothing. Mail it cannot read
// is a hold.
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
	owed := 0
	for run := range runs {
		if !s.cfg.Waker.Wakeable(run) {
			continue
		}
		ids, err := mail.ListUnackedRunMessageIDs(ctx, run, protocol.CoordMaxUnread)
		if err != nil {
			return []string{"state unknown: unread mail could not be read: " + err.Error()}
		}
		var read map[string]struct{}
		if len(ids) < protocol.CoordMaxUnread {
			read = s.readInTurn(run)
		}
		if s.unwoken(run, ids, read) {
			owed++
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
