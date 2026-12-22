package push

import (
	"context"
	"errors"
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
// session, and for its subsessions, since the oldest of them its owner was
// not told of. A subsession's are its open parent's to settle, and in the
// need of one that ended, or of the oldest such subsession once the parent
// is deleted or archived.
func (s *Service) keptOf(ctx context.Context, run *domain.Run, n *need) (*need, error) {
	under, err := store.KeptUnder(ctx, s.store, run)
	if err != nil || under.ID != run.ID || run.ArchivedAt != nil {
		return n, err
	}
	parent := run.ID
	var own []domain.PublishRefusal
	if run.OutcomeHeld() {
		parent = run.ParentRunID
	} else if run.Worktree != "" {
		if own, err = s.store.ListPublishRefusals(ctx, run.ID); err != nil {
			return nil, fmt.Errorf("read session %s's kept checkout: %w", run.ID, err)
		}
		own = slices.DeleteFunc(own, func(r domain.PublishRefusal) bool { return r.Outcome != domain.PublishCheckoutKept })
	}
	below, err := s.store.KeptSubsessions(ctx, parent)
	if err != nil {
		return nil, fmt.Errorf("read the kept checkouts of session %s's subsessions: %w", parent, err)
	}
	if run.OutcomeHeld() && (len(below) == 0 || below[0].Run != run.ID) {
		return n, nil
	}
	kept := slices.Concat(own, below)
	if len(kept) == 0 {
		return n, nil
	}
	var names []string
	var untold []domain.PublishRefusal
	var since time.Time
	for _, row := range kept {
		names = append(names, string(row.Key))
		if row.Told {
			continue
		}
		if len(untold) == 0 || row.UpdatedAt.Before(since) {
			since = row.UpdatedAt
		}
		untold = append(untold, row)
	}
	told := len(untold) == 0
	if len(below) > 0 && len(untold) < len(kept) && !told {
		// One push tells of a session's subsessions: one kept after it is
		// on the row that push opens.
		if err = s.store.TellKeptCheckouts(ctx, untold, s.now()); err != nil {
			return nil, err
		}
		told = true
	}
	key := "kept:" + strings.Join(names, ",")
	if len(below) > 0 {
		// One need as subsessions come and go: it is told once.
		key = "kept:" + string(parent) + "/"
	}
	return &need{key: key, urgency: urgencyHigh, body: clip(keptBody(own, below), maxBodyRunes), since: since, told: told,
		stamp: func(ctx context.Context, at time.Time) error { return s.store.TellKeptCheckouts(ctx, untold, at) },
	}, nil
}

// passOn has the session that asks for the checkouts kept of a parent's
// subsessions read again when id, the parent or one of them, was: the
// parent or, once it is deleted or archived, the oldest of them. run is id's
// row, nil when it was deleted.
func (s *Service) passOn(ctx context.Context, id domain.RunID, run *domain.Run) error {
	gone := func(r *domain.Run) bool { return r == nil || r.Status.Terminal() && r.ArchivedAt != nil }
	oldest := func(parent domain.RunID) error {
		below, err := s.store.KeptSubsessions(ctx, parent)
		if err != nil {
			return fmt.Errorf("read the kept checkouts of session %s's subsessions: %w", parent, err)
		}
		if len(below) > 0 && below[0].Run != id {
			s.changed(ctx, below[0].Run)
		}
		return nil
	}
	if gone(run) {
		if err := oldest(id); err != nil {
			return err
		}
	}
	var of domain.RunID
	if run != nil {
		of = run.ParentRunID
	} else if child, err := s.store.GetChild(ctx, id); err == nil {
		of = child.ParentRunID
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if of == "" {
		return nil
	}
	parent, err := s.store.GetRun(ctx, of)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("read the parent of session %s: %w", id, err)
	}
	switch {
	case gone(parent):
		return oldest(of)
	case run != nil && run.OutcomeHeld() && run.Status.Terminal():
		s.changed(ctx, of)
	default:
		// Resumed, detached or deleted, it is no longer the parent's need.
		s.signal(of)
	}
	return nil
}

// keptBody words the checkouts kept of a session, own, and of its
// subsessions, below.
func keptBody(own, below []domain.PublishRefusal) string {
	if len(below) > 0 {
		subsessions := map[domain.RunID]bool{}
		for _, row := range below {
			subsessions[row.Run] = true
		}
		switch {
		case len(own) > 0:
			return "Checkouts kept for this session and " + Subsessions(len(subsessions)) + ": Resume or Discard each"
		case len(below) == 1:
			return "Checkout kept for 1 subsession: Resume it to work in it, or Discard it"
		}
		return "Checkouts kept for " + Subsessions(len(subsessions)) + ": Resume or Discard each"
	}
	var branches []string
	for _, row := range own {
		if !slices.Contains(branches, row.Branch) {
			branches = append(branches, row.Branch)
		}
	}
	if len(own) == 1 {
		return "Checkout kept for branch " + branches[0] + ": Resume the session to work in it, or Discard it"
	}
	named := "branch " + branches[0]
	if len(branches) > 1 {
		named = "branches " + strings.Join(branches, ", ")
	}
	return fmt.Sprintf("Checkouts kept in %d repositories for %s: Resume the session to work in them, or Discard them", len(own), named)
}

// Subsessions counts n subsessions in words.
func Subsessions(n int) string {
	if n == 1 {
		return "1 subsession"
	}
	return fmt.Sprintf("%d subsessions", n)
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
		run, n, _, err := s.read(ctx, id)
		if err == nil && n == nil && run != nil && run.OutcomeHeld() {
			id = run.ParentRunID
			_, n, _, err = s.read(ctx, id)
		}
		if err != nil {
			slog.Warn("push: read a session whose checkout its owner was not told of", "run", id, "error", err)
		} else if n != nil && n.stamp != nil {
			s.changed(ctx, id)
		}
	}
}
