package push

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// checkoutNeed is n, or in its place what run's checkout waits on: the
// checkout the server keeps for an ended session, or the diff of an open
// one that a refusal of its objects stopped. Each is told once: kept
// checkouts by the repositories kept, all in one need, refused by the time it became a refusal, and is
// pushed at most once every refusedEvery for a session's repository. An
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
	since := state.RefusedAt()
	key := fmt.Sprintf("refused:%s:%d", repo, since.UnixNano())
	return &need{key: key, body: body, urgency: urgencyHigh, since: since, quiet: s.refusedQuiet(run.ID, repo, key, since)}, nil
}

// refusedEvery is how often a session's refused checkout of one repository
// is pushed at most.
const refusedEvery = time.Hour

// refusedQuiet reports whether the refused checkout key of run's repo, since
// since, began within refusedEvery of the last one told for the same session
// and repository.
func (s *Service) refusedQuiet(run domain.RunID, repo domain.WorkspaceID, key string, since time.Time) bool {
	told := string(run) + "|" + string(repo)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.refusedTold[told]
	if ok && last.key == key {
		return false
	}
	if ok && since.Sub(last.at) < refusedEvery {
		return true
	}
	for k, told := range s.refusedTold {
		if now.Sub(told.at) >= refusedEvery {
			delete(s.refusedTold, k)
		}
	}
	s.refusedTold[told] = refusedTold{key: key, at: now}
	return false
}

type refusedTold struct {
	key string
	at  time.Time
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
	var keys, branches []string
	for _, row := range rows {
		if row.Outcome != domain.PublishCheckoutKept {
			continue
		}
		keys = append(keys, string(row.Key))
		if !slices.Contains(branches, row.Branch) {
			branches = append(branches, row.Branch)
		}
	}
	if len(keys) == 0 {
		return n, nil
	}
	body := "Checkout kept for branch " + branches[0] + ": Resume the session to work in it, or Discard it"
	if len(keys) > 1 {
		named := "branch " + branches[0]
		if len(branches) > 1 {
			named = "branches " + strings.Join(branches, ", ")
		}
		body = fmt.Sprintf("Checkouts kept in %d repositories for %s: Resume the session to work in them, or Discard them", len(keys), named)
	}
	kept := &need{key: "kept:" + strings.Join(keys, ","), urgency: urgencyHigh, body: clip(body, maxBodyRunes)}
	if run.StatusChangedAt != nil {
		kept.since = *run.StatusChangedAt
	}
	return kept, nil
}
