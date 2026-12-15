package push

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// checkoutNeed is n, or in its place what run's checkout waits on: the
// checkout the server keeps for an ended session, or the diff of an open
// one that a refusal of its objects stopped. Each is told once: kept by
// repository, refused by the time the diff stopped being current. An
// agent's request, a question and an open session's status come first.
func (s *Service) checkoutNeed(ctx context.Context, run *domain.Run, n *need, held bool) (*need, error) {
	if held || n != nil && !strings.HasPrefix(n.key, "finished:") && (!run.Status.Terminal() || !strings.HasPrefix(n.key, "status:")) {
		return n, nil
	}
	if run.Status.Terminal() {
		return s.keptOf(ctx, run, n)
	}
	if s.refused == nil || !run.Status.Live() {
		return n, nil
	}
	repo, state, ok := s.refused(run.ID)
	if !ok {
		return n, nil
	}
	body := RefusedReason(state)
	if utf8.RuneCountInString(body) > maxBodyRunes {
		body = refusedTooLong
	}
	return &need{key: fmt.Sprintf("refused:%s:%d", repo, state.Since.UnixNano()), body: body,
		urgency: urgencyHigh, since: state.Since}, nil
}

// refusedTooLong is a refused checkout's push when its reason would be cut:
// a cut one can lose what to do.
const refusedTooLong = "Diff not current: open the session's Changes tab to see what to do."

// RefusedReason words a diff a refusal of its checkout's objects stopped,
// as Needs you and a push give it; a session VM's own error is marked as
// the session's (SessionReported in the dashboard).
func RefusedReason(state events.DiffNotCurrent) string {
	reason := "Diff not current: " + state.Error
	if state.Reported != "" {
		reason += " Reported by the session: " + state.Reported
	}
	return reason
}

func (s *Service) keptOf(ctx context.Context, run *domain.Run, n *need) (*need, error) {
	if run.Worktree == "" || run.ArchivedAt != nil {
		return n, nil
	}
	rows, err := s.store.ListPublishRefusals(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read session %s's kept checkout: %w", run.ID, err)
	}
	for _, row := range rows {
		if row.Outcome != domain.PublishCheckoutKept {
			continue
		}
		kept := &need{key: "kept:" + string(row.Key), urgency: urgencyHigh,
			body: clip("Checkout kept for branch "+row.Branch+": Resume the session to work in it, or Discard it", maxBodyRunes)}
		if run.StatusChangedAt != nil {
			kept.since = *run.StatusChangedAt
		}
		return kept, nil
	}
	return n, nil
}
