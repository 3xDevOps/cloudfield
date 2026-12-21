package push

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// refusedEvery is how often a refusal of a session's checkout is pushed at
// most, whichever of its repositories it stops.
const refusedEvery = time.Hour

// refusedTooLong is a refused checkout's push when its reason would be cut:
// a cut one can lose what to do.
const refusedTooLong = "Diff not current: open the session's Changes tab to see what to do."

// checkoutNeed is n, or in its place what run's checkout waits on: the
// checkouts the server keeps for an ended session, or the refusal of its
// objects that stops an open one's diff. The store keeps whether each was
// told, so each is told once across restarts. An agent's request, a
// question and an open session's status come first, and so does an
// outcome its agent reported while it awaits its owner, as in Needs you.
func (s *Service) checkoutNeed(ctx context.Context, run *domain.Run, n *need, held bool) (*need, error) {
	if held {
		return n, nil
	}
	if run.Status.Terminal() {
		if n != nil && !strings.HasPrefix(n.key, "finished:") && !strings.HasPrefix(n.key, "status:") {
			return n, nil
		}
		return s.keptOf(ctx, run, n)
	}
	if n != nil || !run.Status.Live() {
		return n, nil
	}
	refused, ok, err := s.store.CheckoutRefusal(ctx, run.ID)
	if err != nil || !ok {
		return n, err
	}
	return &need{
		key: fmt.Sprintf("refused:%s:%d", refused.Key, refused.Since.UnixNano()), body: RefusedBody(refused.Error, refused.Reported), urgency: urgencyHigh, since: refused.Since,
		told: refused.Told, quietUntil: refused.LastPushed.Add(refusedEvery),
		stamp: func(ctx context.Context, at time.Time) error {
			return s.store.TellCheckoutRefusal(ctx, run.ID, refused.Key, refused.Since, at)
		},
	}, nil
}

// needClass is the start of a need's key that its member and kind share,
// such as "<member>|refused:".
func needClass(key string) string {
	member, rest, _ := strings.Cut(key, "|")
	kind, _, _ := strings.Cut(rest, ":")
	return member + "|" + kind + ":"
}

// RefusedReason words a diff a refusal of its checkout's objects stopped,
// as Needs you and a push give it: the server's error, then a session VM's
// own, marked as the session's (SessionReported in the dashboard).
func RefusedReason(reason, reported string) string {
	reason = "Diff not current: " + reason
	if reported != "" {
		reason += " Reported by the session: " + reported
	}
	return reason
}

// RefusedBody is the push of a diff a refusal of its checkout's objects
// stopped: RefusedReason whole when it fits a push, else the session VM's
// own words alone, which say what to do, still marked as the session's;
// else refusedTooLong.
func RefusedBody(reason, reported string) string {
	body := RefusedReason(reason, reported)
	if utf8.RuneCountInString(body) > maxBodyRunes && reported != "" {
		body = "Diff not current: Reported by the session: " + reported
	}
	if utf8.RuneCountInString(body) > maxBodyRunes {
		return refusedTooLong
	}
	return body
}

// lineBody is n's body as one line of a grouped or digest push: a
// refusal's whole, or refusedTooLong where that line would cut it.
func lineBody(n *need) string {
	if _, kind, _ := strings.Cut(n.key, "|"); strings.HasPrefix(kind, "refused:") && utf8.RuneCountInString(plain(n.body)) > digestBodyRunes {
		return refusedTooLong
	}
	return n.body
}

// keptOf is the need of the checkouts the server keeps for run, an ended
// session, named by how many are kept, since the oldest of them its owner
// was not told of. A subsession's are its open parent's to settle.
func (s *Service) keptOf(ctx context.Context, run *domain.Run, n *need) (*need, error) {
	if run.Worktree == "" || run.ArchivedAt != nil {
		return n, nil
	}
	under, err := store.KeptUnder(ctx, s.store, run)
	if err != nil || !under.Status.Terminal() {
		return n, err
	}
	rows, err := s.store.ListPublishRefusals(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read session %s's kept checkout: %w", run.ID, err)
	}
	var (
		keys            []domain.RunID
		names, branches []string
		since           time.Time
	)
	told := true
	for _, row := range rows {
		if row.Outcome != domain.PublishCheckoutKept {
			continue
		}
		keys, names = append(keys, row.Key), append(names, string(row.Key))
		if !slices.Contains(branches, row.Branch) {
			branches = append(branches, row.Branch)
		}
		if !row.Told && (told || row.UpdatedAt.Before(since)) {
			since = row.UpdatedAt
		}
		told = told && row.Told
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
	return &need{key: "kept:" + strings.Join(names, ","), urgency: urgencyHigh, body: clip(body, maxBodyRunes), since: since, told: told,
		stamp: func(ctx context.Context, at time.Time) error { return s.store.TellKeptCheckouts(ctx, run.ID, keys, at) },
	}, nil
}

// untold has each session's watcher read it once, after the scheduler
// reconciled the runs a restart found, where the store keeps a refusal or
// a kept checkout its owner was not told of: each such session is pushed
// at most its one need.
func (s *Service) untold(ctx context.Context) {
	if s.recovered != nil {
		select {
		case <-ctx.Done():
			return
		case <-s.recovered:
		}
	}
	runs, err := s.store.UntoldCheckouts(ctx)
	if err != nil {
		slog.Warn("push: list the checkouts whose owner was not told", "error", err)
		return
	}
	for _, id := range runs {
		if _, n, _, err := s.read(ctx, id); err != nil {
			slog.Warn("push: read a session whose checkout its owner was not told of", "run", id, "error", err)
		} else if n != nil && n.stamp != nil {
			s.changed(ctx, id)
		}
	}
}
