package children

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/linear"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// dispatch starts queued children while their parent has free slots, the
// oldest request first, the parents in the order awake sessions go to
// their first child. Only a child it can try now takes a place in that
// order: one that waits on its parent's or its owner's limit, or behind an
// older sibling, holds up no other start.
func (s *Service) dispatch(ctx context.Context) error {
	queued, err := s.cfg.Store.ChildrenInState(ctx, domain.ChildQueued)
	if err != nil {
		return err
	}
	settings, err := s.cfg.Runs.AwakeSettings(ctx)
	if err != nil {
		return err
	}
	waitLimit := settings.Wait()
	parents := map[domain.RunID][]*domain.ChildReservation{}
	var known []domain.RunID
	for _, c := range queued {
		if _, ok := parents[c.ParentRunID]; !ok {
			known = append(known, c.ParentRunID)
		}
		parents[c.ParentRunID] = append(parents[c.ParentRunID], c)
	}
	triable := map[domain.RunID][]*domain.ChildReservation{}
	var asks []domain.StartAsk
	for _, parent := range known {
		if triable[parent], err = s.triable(ctx, parents[parent], waitLimit); err != nil {
			return err
		}
		for _, c := range triable[parent] {
			// One whose wait is over is tried only to be refused.
			if c.Error == "" || s.cfg.Now().Sub(c.CreatedAt) < waitLimit {
				asks = append(asks, domain.StartAsk{Run: c.RunID, Member: c.OwnerID, Unattended: true, AskedAt: c.CreatedAt})
			}
		}
	}
	first, err := s.cfg.Runs.StartOrder(ctx, "subsessions", asks)
	if err != nil {
		return err
	}
	var order []domain.RunID
	for _, id := range first {
		parent := queued[slices.IndexFunc(queued, func(c *domain.ChildReservation) bool { return c.RunID == id })].ParentRunID
		if !slices.Contains(order, parent) {
			order = append(order, parent)
		}
	}
	// A parent with none but subsessions whose wait is over comes last.
	for _, parent := range known {
		if len(triable[parent]) > 0 && !slices.Contains(order, parent) {
			order = append(order, parent)
		}
	}
	for _, parent := range order {
		for _, c := range triable[parent] {
			// The launch that queued it again has yet to end, or it waits
			// for room and its attempt is not due.
			if s.held(c.RunID) || c.Error != "" && !s.retryDue() {
				break
			}
			s.setInFlight(c.RunID, true)
			// A subsession tried again keeps the refusal it waits on in sight.
			if err := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildLaunching, c.Error, domain.ChildQueued); err != nil {
				s.setInFlight(c.RunID, false)
				if c.Error != "" {
					s.retryNow()
				}
				if errors.Is(err, store.ErrConflict) {
					continue
				}
				return err
			}
			go s.launch(ctx, c, waitLimit)
		}
	}
	return nil
}

// triable is the head of one parent's queued children, the oldest first,
// that dispatch can try now: as many as the parent has free slots, up to
// and with the first that waits for room or whose launch has yet to end,
// since a younger one does not start ahead of it. It takes no retry.
func (s *Service) triable(ctx context.Context, list []*domain.ChildReservation, waitLimit time.Duration) ([]*domain.ChildReservation, error) {
	limits, err := s.cfg.Store.WorkspaceChildLimits(ctx, list[0].WorkspaceID)
	if err != nil {
		return nil, err
	}
	counts, err := s.cfg.Store.ChildCounts(ctx, list[0].ParentRunID)
	if err != nil {
		return nil, err
	}
	var out []*domain.ChildReservation
	for _, c := range list[:max(0, min(len(list), limits.MaxLive-counts.Busy))] {
		held := s.held(c.RunID)
		// A waiting subsession whose owner is still at their live
		// session limit is not tried, and takes no server-wide retry
		// that another member's subsession waits for; it shows the
		// limit as what it waits on. Once its wait has run out it is
		// tried, to be refused.
		if c.Error != "" && !held && s.cfg.Now().Sub(c.CreatedAt) < waitLimit {
			var limit *store.LiveSessionLimitError
			if err = s.cfg.Store.CheckLiveSessionLimit(ctx, c.OwnerID); errors.As(err, &limit) {
				if limit.Error() != c.Error {
					if err = s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildQueued, limit.Error(), domain.ChildQueued); err != nil && !errors.Is(err, store.ErrConflict) {
						return nil, err
					}
					s.publish(ctx, c.ParentRunID, "")
				}
				break
			} else if err != nil {
				return nil, err
			}
		}
		out = append(out, c)
		if held || c.Error != "" {
			break
		}
	}
	return out, nil
}

// launch starts a reserved child, again while its attempt asks for that.
func (s *Service) launch(ctx context.Context, c *domain.ChildReservation, waitLimit time.Duration) {
	defer s.setInFlight(c.RunID, false)
	for s.attempt(ctx, c, waitLimit) {
	}
}

// attempt re-admits a reserved child exactly as a run launch is admitted,
// then hands it to the scheduler under its reserved ID. It reports whether
// the launch is to be tried again at once. A subsession asked for waitLimit
// ago no longer waits for room.
func (s *Service) attempt(ctx context.Context, c *domain.ChildReservation, waitLimit time.Duration) (again bool) {
	// An attempt that ended any other way than waiting again did not show
	// the server full: the next one waiting is tried without the delay.
	waits := false
	defer func() {
		if c.Error != "" && !waits {
			s.retryNow()
		}
	}()
	// A spare the child was reserved under goes with a child that ends here.
	cancel := func(reason string) {
		if s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildCancelled, reason, domain.ChildLaunching) == nil {
			s.cfg.Runs.DropReservedSpare(c.OwnerID, c.RunID)
			s.countWaitEnd(ctx, c, "cancelled", s.cfg.Now())
		}
	}
	refuse := func(reason string) {
		if err := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildRefused, reason, domain.ChildLaunching); err != nil {
			slog.Warn("subsessions: refuse subsession", "child", c.RunID, "error", err)
			return
		}
		s.cfg.Runs.DropReservedSpare(c.OwnerID, c.RunID)
		s.countWaitEnd(ctx, c, "refused", s.cfg.Now())
		s.publish(ctx, c.ParentRunID, "")
		// A child that never started has no run to send from.
		_ = s.notify(ctx, c.ParentRunID, c.ParentRunID,
			fmt.Sprintf("Subsession %s (%s) did not start: %s", c.RunID, c.Purpose, reason), "child-refused:"+string(c.RunID))
	}
	// Room that comes after its wait is over starts it no more.
	waitOver := func() string {
		if c.Error == "" || s.cfg.Now().Sub(c.CreatedAt) < waitLimit {
			return ""
		}
		return fmt.Sprintf("no room within %s; the last refusal: %s", domain.WaitText(waitLimit), c.Error)
	}
	if over := waitOver(); over != "" {
		refuse(over)
		return
	}
	p, err := s.resolve(ctx, c.ParentRunID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		cancel("the parent session was deleted")
		return
	case err != nil:
		refuse(err.Error())
		return
	case p.parent.Status.Terminal() && !c.Detached:
		cancel("the parent session ended before it started")
		return
	case p.refusal != "":
		refuse(p.refusal)
		return
	case p.owner != c.OwnerID:
		refuse(fmt.Sprintf("the parent session now belongs to %s, not %s, who asked for it", p.owner, c.OwnerID))
		return
	case p.settings.Off.Covers(c.Harness, c.AccountID):
		refuse(fmt.Sprintf("%s on account %s was turned off for subsessions after this one was queued", c.Harness, c.AccountID))
		return
	}
	if s.cfg.Cost != nil {
		if cost := s.cfg.Cost(); cost != nil {
			if admitErr := cost.Admit(ctx, c.WorkspaceID, c.OwnerID); admitErr != nil {
				refuse(admitErr.Error())
				return
			}
		}
	}
	unlock := func() {}
	defer func() { unlock() }()
	var lead *domain.Run
	account, opts, err := s.launchOf(ctx, p, c, func() (*domain.Run, error) {
		s.cfg.AuthorizationMu.Lock()
		unlock = sync.OnceFunc(s.cfg.AuthorizationMu.Unlock)
		// The lock can be a long wait: the subsession's own may have ended.
		if over := waitOver(); over != "" {
			return nil, errors.New(over)
		}
		// A handoff takes this lock, so the parent read here is the one the
		// launch runs under.
		parent, getErr := s.cfg.Store.GetRun(ctx, c.ParentRunID)
		if getErr != nil || parent.MemberID != c.OwnerID || parent.Status.Terminal() {
			return nil, errors.New("the parent session ended or changed owner before this subsession started")
		}
		lead = parent
		return parent, nil
	})
	if err != nil {
		unlock()
		refuse(err.Error())
		return
	}
	// Decided with the account the launch fell back to and the parent as
	// read under the lock a handoff takes, so the answer holds until the
	// launch has recorded where the subsession runs.
	if ownVM := s.cfg.Runs.HelperPlacement(ctx, lead, c.OwnerID, domain.Account{Member: account, Login: opts.AccountLogin}, c.Harness, c.Mode, opts.Permission, p.limits.MaxLive); ownVM == "" {
		opts.HelperHost = lead.ID
	} else if ownVM != domain.HelpersOff {
		slog.Info("subsessions: subsession takes a VM of its own", "run", c.RunID, "session", c.ParentRunID, "reason", ownVM)
	}
	created := false
	var startedAt time.Time
	opts.ReservedRunID, opts.Retry, opts.Admitted = c.RunID, c.Error != "", unlock
	opts.Unattended, opts.AskedAt = true, c.CreatedAt
	opts.Created = func(domain.RunID) {
		created, startedAt = true, s.cfg.Now()
		if stateErr := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildLaunching); stateErr != nil {
			slog.Warn("subsessions: mark subsession started", "child", c.RunID, "error", stateErr)
		}
	}
	_, err = s.cfg.Runs.LaunchWithOptions(ctx, c.WorkspaceID, c.OwnerID, account, c.Task, c.Harness, c.Mode, opts)
	if err != nil && !created && s.cfg.Runs.SpareMissed(err) && s.cfg.Now().Sub(c.CreatedAt) < waitLimit {
		// The removal of the spare it missed is waited for with the lock
		// released: every launch on the server takes that lock.
		unlock()
		s.cfg.Runs.AwaitSpare(ctx, c.RunID)
		return ctx.Err() == nil
	}
	if err != nil && !created {
		// A member at their live session limit waits as for room, with
		// the limit's own words.
		var limit *store.LiveSessionLimitError
		if errors.As(err, &limit) {
			err = limit
		}
		// Queued again before the lock goes, so a cancel behind it finds
		// the subsession in the queue.
		waits = (limit != nil || s.cfg.Runs.CapacityRefused(err)) && s.cfg.Now().Sub(c.CreatedAt) < waitLimit && s.wait(ctx, c, err.Error())
		unlock()
		if waits {
			s.toldWaiting(ctx, c, err.Error(), waitLimit)
			return
		}
		refuse(err.Error())
		return
	}
	if created {
		// Counted here and not in Created, which runs under the launch lock.
		s.countWaitEnd(ctx, c, "started", startedAt)
	}
	s.Kick()
	return false
}

// capacityRetryEvery is the least time between two attempts to start any
// subsession the server had no room for: each attempt may reclaim disk or
// save idle VMs under the launch lock. How long after it was asked for a
// subsession still waits for room is the awake setting start_wait_seconds;
// after it a capacity refusal is final.
const capacityRetryEvery = 30 * time.Second

// wait returns a subsession the server had no room for to the queue, to be
// tried again after capacityRetryEvery, and reports whether it did.
func (s *Service) wait(ctx context.Context, c *domain.ChildReservation, reason string) bool {
	s.mu.Lock()
	s.retryAt = s.cfg.Now().Add(capacityRetryEvery)
	s.mu.Unlock()
	if err := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildQueued, reason, domain.ChildLaunching); err != nil {
		slog.Warn("subsessions: queue a subsession the server had no room for", "child", c.RunID, "error", err)
		return false
	}
	slog.Info("subsessions: no room to start a subsession; it waits", "child", c.RunID, "parent", c.ParentRunID, "reason", reason)
	return true
}

// waitOp names subsessions in the capacity counters.
const waitOp = "subsession"

// countWaitEnd counts how the wait for room of c ended at the time at, if
// it waited, with how long: since the parent was told it waits, or since it
// was asked for when that notice was never sent.
func (s *Service) countWaitEnd(ctx context.Context, c *domain.ChildReservation, cause string, at time.Time) {
	if c.Error == "" {
		return
	}
	since := c.CreatedAt
	if notice, err := s.cfg.Store.GetRunMessageByIdempotency(ctx, c.ParentRunID, waitingNoticeKey+string(c.RunID)); err == nil {
		since = notice.CreatedAt
	}
	s.count(ctx, domain.CapacityEvent{Kind: domain.CapacityWaitEnd, Op: waitOp, Cause: cause, Run: c.RunID, Waited: at.Sub(since)})
}

// count logs e as the scheduler logs its capacity events and adds it to
// its counter. Never called under the launch lock.
func (s *Service) count(ctx context.Context, e domain.CapacityEvent) {
	e.At = s.cfg.Now()
	slog.Info("subsessions: capacity: "+e.Kind, "op", e.Op, "cause", e.Cause, "run", e.Run, "waited", e.Waited, "text", e.Text)
	if err := s.cfg.Store.CountCapacityEvent(ctx, e); err != nil {
		slog.Warn("subsessions: capacity: count "+e.Kind, "child", e.Run, "error", err)
	}
}

const waitingNoticeKey = "child-waiting:"

// toldWaiting tells subscribers a subsession waits for room, and its parent
// the first time it does.
func (s *Service) toldWaiting(ctx context.Context, c *domain.ChildReservation, reason string, waitLimit time.Duration) {
	if c.Error == "" {
		s.count(ctx, domain.CapacityEvent{Kind: domain.CapacityWait, Op: waitOp, Run: c.RunID, Text: reason})
	}
	s.publish(ctx, c.ParentRunID, "")
	key := waitingNoticeKey + string(c.RunID)
	if _, err := s.cfg.Store.GetRunMessageByIdempotency(ctx, c.ParentRunID, key); !errors.Is(err, store.ErrNotFound) {
		return
	}
	// A cancel may have taken it from the queue since the launch lock went.
	if now, err := s.cfg.Store.GetChild(ctx, c.RunID); err != nil || now.State == domain.ChildCancelled {
		return
	}
	_ = s.notify(ctx, c.ParentRunID, c.ParentRunID,
		fmt.Sprintf("Subsession %s (%s) is waiting to start: %s\nIt starts by itself when the server has room, and is refused if it has none within %s of your request. To stop waiting: %s subsession cancel --run-id %s",
			c.RunID, c.Purpose, reason, domain.WaitText(waitLimit), s.cfg.Runs.RunCLI(ctx, c.ParentRunID), c.RunID), key)
}

// retryDue reports whether a subsession that waits for room may be tried
// now, and if so puts the next attempt capacityRetryEvery away.
func (s *Service) retryDue() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	if now.Before(s.retryAt) {
		return false
	}
	s.retryAt = now.Add(capacityRetryEvery)
	return true
}

// retryNow lets the next subsession that waits for room be tried at once.
func (s *Service) retryNow() {
	s.mu.Lock()
	s.retryAt = time.Time{}
	s.mu.Unlock()
}

// held reports whether a launch goroutine holds run's reservation.
func (s *Service) held(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight[run]
}

// setInFlight records whether a launch goroutine holds run's reservation.
func (s *Service) setInFlight(run domain.RunID, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.inFlight[run] = true
	} else {
		delete(s.inFlight, run)
	}
}

// maxNoticeSummary bounds the report summary in a parent's notice, which a
// message cuts at 4 KiB, so the child's branch after it survives.
const maxNoticeSummary = 3000

// successEndsChildrenSince is when a parent's success report began to end
// its live subsessions. A parent that reported success before it keeps
// them as it did then; the zero Unix time would end those too.
var successEndsChildrenSince = time.Date(2026, time.December, 19, 0, 0, 0, 0, time.UTC)

// settle ends the attached children of ended parents and of parents whose
// success report stands, and tells a parent once when a child ended without
// a final report. A parent a person closed takes its children with it:
// finished ones are closed as it was, live ones are stopped and closed. A
// parent whose success report stands has its live children ended in the
// background (endUnderSuccess). A completed parent not yet accepted keeps
// children that already reported, to close with it; any other ended
// parent's children are stopped.
func (s *Service) settle(ctx context.Context) error {
	list, err := s.cfg.Store.ChildrenToSettle(ctx, successEndsChildrenSince)
	if err != nil {
		return err
	}
	for _, c := range list {
		parent, err := s.cfg.Store.GetRun(ctx, c.ParentRunID)
		gone := errors.Is(err, store.ErrNotFound)
		if err != nil && !gone {
			return err
		}
		child, childErr := s.cfg.Store.GetRun(ctx, c.RunID)
		childLive := childErr == nil && !child.Status.Terminal()
		// A person closed the parent when they chose its final disposition
		// or accepted its completion; a kill also ends a run abandoned, and
		// its children are stopped below.
		closed := !gone && (parent.Status == domain.RunMerged ||
			(parent.Status == domain.RunAbandoned && parent.Reason != "killed") ||
			(parent.Status == domain.RunCompleted && parent.Review == domain.ReviewAccepted))
		if !gone && !c.Detached && childLive && !closed && !parent.Status.Final() {
			succeeded, err := s.successStands(ctx, c.ParentRunID)
			if err != nil {
				return err
			}
			if succeeded {
				s.endUnderSuccess(ctx, c)
				continue
			}
		}
		parentEnded := gone || parent.Status.Terminal()
		if childLive && !parentEnded {
			// Listed under a success that no longer stands.
			continue
		}
		if !c.Detached && parentEnded && closed && childErr == nil {
			// A child still provisioning cannot be closed; stop it first.
			if child.Status == domain.RunQueued || child.Status == domain.RunProvisioning {
				if stopErr := s.stop(ctx, c); stopErr != nil {
					slog.Warn("subsessions: stop the subsession of a closed session", "child", c.RunID, "parent", c.ParentRunID, "error", stopErr)
				}
				continue
			}
			// A child already in a final state has nothing to close.
			if child.Status.Final() {
				if _, err := s.cfg.Store.MarkChildEndNotified(ctx, c.RunID); err != nil {
					return err
				}
				continue
			}
			// The child's result was delivered to the parent and is part of
			// its work: close it as the parent was.
			if closeErr := s.cfg.Runs.CloseForParent(ctx, c.RunID, c.OwnerID, parent.Status, s.stillAttached(ctx, c.RunID)); closeErr != nil {
				slog.Warn("subsessions: close the subsession of a closed session", "child", c.RunID, "parent", c.ParentRunID, "error", closeErr)
				continue
			}
			if _, err := s.cfg.Store.MarkChildEndNotified(ctx, c.RunID); err != nil {
				return err
			}
			s.publish(ctx, c.RunID, "")
			continue
		}
		if !c.Detached && parentEnded && (c.State == domain.ChildQueued || childLive) {
			// A child that already delivered its result stays with a parent
			// someone can still close, whose state is what a person sees, and
			// closes with it. One whose parent is final or deleted is stopped.
			reported, err := s.cfg.Store.ChildReported(ctx, c.RunID)
			if err != nil {
				return err
			}
			if childLive && !gone && !parent.Status.Final() && (reported || finished(child)) {
				continue
			}
			if stopErr := s.stop(ctx, c); stopErr != nil {
				slog.Warn("subsessions: stop the subsession of an ended session", "child", c.RunID, "parent", c.ParentRunID, "error", stopErr)
			}
			continue
		}
		if childErr != nil {
			return childErr
		}
		// A parent whose success stands is done with its subsessions, and a
		// notice would wake it out of that success.
		quiet := false
		if !c.Detached && !gone && !c.EndNotified {
			if quiet, err = s.successStands(ctx, c.ParentRunID); err != nil {
				return err
			}
		}
		if c.Detached || gone || c.EndNotified || quiet {
			if _, err := s.cfg.Store.MarkChildEndNotified(ctx, c.RunID); err != nil {
				return err
			}
			continue
		}
		if _, err := s.cfg.Store.LatestCoordReport(ctx, c.RunID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		} else if err != nil {
			// The notice's key makes a resend after a failed mark a no-op.
			msg := fmt.Sprintf("Subsession %s (%s) ended %s without a final report", c.RunID, c.Purpose, child.Status)
			if child.Reason != "" {
				msg += ": " + child.Reason
			}
			if latest, err := s.cfg.Store.LatestReportOfAnyOutcome(ctx, c.RunID); err == nil {
				msg += fmt.Sprintf("\nIts latest report, %s at %s: %s", latest.Outcome, latest.CreatedAt.UTC().Format(time.RFC3339), truncateSummary(latest.Summary))
			}
			if child.Branch != "" {
				msg += "\nIts branch: " + child.Branch
			}
			key := "child-ended:" + string(c.RunID)
			// The notice of an end the subsession was resumed after told the
			// parent of that end, not of this one.
			if prior, priorErr := s.cfg.Store.GetRunMessageByIdempotency(ctx, c.RunID, key); priorErr == nil && child.StartedAt != nil && child.FinishedAt != nil && prior.CreatedAt.Before(*child.StartedAt) {
				key += ":" + child.FinishedAt.UTC().Format(time.RFC3339Nano)
			}
			// A notice saved under this key with an older body still told the parent.
			if err := s.notify(ctx, c.RunID, c.ParentRunID, msg, key); err != nil && !errors.Is(err, store.ErrIdempotencyConflict) {
				continue
			}
		}
		if _, err := s.cfg.Store.MarkChildEndNotified(ctx, c.RunID); err != nil {
			return err
		}
	}
	return nil
}

// successStands reports whether parent's success report stands, so its
// live subsessions are ended and none starts again under it.
func (s *Service) successStands(ctx context.Context, parent domain.RunID) (bool, error) {
	return s.cfg.Store.SuccessStands(ctx, parent, successEndsChildrenSince)
}

var (
	errSuccessReplaced = errors.New("its parent's success report no longer stands")
	errReportNotHanded = errors.New("its parent has not been handed its latest report yet")
)

// endUnderSuccess ends c, a live subsession of a parent whose success
// report stands, unless an earlier pass is still ending it. It does not
// wait: a save and an end can take seconds, and this loop serves every
// session.
func (s *Service) endUnderSuccess(ctx context.Context, c *domain.ChildReservation) {
	s.mu.Lock()
	if s.ending[c.RunID] {
		s.mu.Unlock()
		return
	}
	s.ending[c.RunID] = true
	s.mu.Unlock()
	s.ends.Add(1)
	go func() {
		defer s.ends.Done()
		defer func() {
			s.mu.Lock()
			delete(s.ending, c.RunID)
			s.mu.Unlock()
		}()
		err := s.endForSuccess(ctx, c)
		switch {
		case err == nil, errors.Is(err, errSuccessReplaced), errors.Is(err, errReportNotHanded):
		default:
			slog.Warn("subsessions: end a subsession under its parent's success", "child", c.RunID, "parent", c.ParentRunID, "error", err)
		}
	}()
}

// endForSuccess saves c's work where subsession fetch reads it, then stops
// c as a cancel does. A save that fails leaves c running, and its parent is
// told why. The stop is refused, as late as the scheduler asks, once c is
// detached, its parent's success no longer stands, or the parent has not
// been handed c's latest report.
func (s *Service) endForSuccess(ctx context.Context, c *domain.ChildReservation) error {
	still := s.successStillEnds(ctx, c)
	if err := still(); err != nil {
		return err
	}
	r, err := s.cfg.Store.GetRun(ctx, c.RunID)
	if err != nil {
		return err
	}
	// As subsession fetch publishes: a released sandbox saved its work then.
	beside, err := s.cfg.Runs.PublishHelper(ctx, c.RunID)
	if !beside && err == nil && r.SandboxReleasedAt == nil {
		_, err = s.cfg.Git.PublishRunBranch(ctx, c.RunID)
	}
	if err != nil && ctx.Err() == nil {
		msg := fmt.Sprintf("Subsession %s (%s) is still running: Cloudfield ends a subsession when its parent reports success, but could not save its work first: %v\nFetch or cancel it yourself, or ask a person to close it.", c.RunID, c.Purpose, err)
		if notifyErr := s.notify(ctx, c.RunID, c.ParentRunID, msg, "child-unsaved:"+string(c.RunID)); notifyErr != nil && !errors.Is(notifyErr, store.ErrIdempotencyConflict) {
			err = errors.Join(err, notifyErr)
		}
		return fmt.Errorf("save its work: %w", err)
	}
	if err != nil {
		return err
	}
	return s.cfg.Runs.StopForParent(ctx, c.RunID, c.ParentRunID, still)
}

// successStillEnds is the check that c may still be ended for its parent's
// success.
func (s *Service) successStillEnds(ctx context.Context, c *domain.ChildReservation) func() error {
	attached := s.stillAttached(ctx, c.RunID)
	ctx = context.WithoutCancel(ctx)
	return func() error {
		if err := attached(); err != nil {
			return err
		}
		stands, err := s.successStands(ctx, c.ParentRunID)
		if err != nil {
			return err
		}
		if !stands {
			return errSuccessReplaced
		}
		handed, err := s.cfg.Store.ChildReportHanded(ctx, c.RunID)
		if err != nil {
			return err
		}
		if !handed {
			return errReportNotHanded
		}
		return nil
	}
}

func finished(r *domain.Run) bool {
	switch r.Activity {
	case domain.ActivityFinished, domain.ActivityAnswered, domain.ActivityFailed:
		return true
	}
	return false
}

// idleNoticeAfter is how long a child may sit quiet before its parent is
// told.
const idleNoticeAfter = time.Hour

// stoppedNoticeAfter is how long a child stays stopped before its parent is
// told, so Aether's own restart of a refused or lost agent can settle first.
const stoppedNoticeAfter = time.Minute

// noticeIdle tells each parent once per quiet spell about an attached child
// that has waited, answered or asked its owner for over idleNoticeAfter.
func (s *Service) noticeIdle(ctx context.Context) error {
	quiet := func(activity domain.RunActivity, reason string) bool {
		return activity.Quiet(reason) && !stopped(activity, reason)
	}
	return s.noticeSpells(ctx, "child-idle:", idleNoticeAfter, quiet, nil, func(c store.ChildSpell, now time.Time, cli string) string {
		return fmt.Sprintf("Subsession %s (%s) has been %s for %s.", c.Child.RunID, c.Child.Purpose, c.Run.Activity, now.Sub(c.Since).Round(time.Minute)) +
			"\nCheck what it is doing, then wake it with an instruction: " + cli + " send --to " + string(c.Child.RunID) +
			" --body <text>, or stop it: " + cli + " subsession cancel --run-id " + string(c.Child.RunID)
	})
}

// stopped reports whether a live run in this activity and reason stopped on
// an error with nothing it reported saying so: its agent is not running or
// its sandbox did not start, a turn failed or was cut short, a Standard
// agent's usage limit Aether did not act on included, its wait's wake was
// never delivered, its sandbox was removed at its disk limit, or its VM was
// stopped. A reason is read only in an activity that does not show the
// agent's own summary (domain.Run.ParkedOn).
func stopped(activity domain.RunActivity, reason string) bool {
	if !activity.ShowsSummary() && (strings.HasPrefix(reason, domain.AgentNotRunningReasonPrefix) || strings.HasPrefix(reason, domain.SandboxNotStartedReasonPrefix)) {
		return true
	}
	switch activity {
	case domain.ActivityDisconnected:
		return true
	case domain.ActivityFailed:
		return !strings.HasPrefix(reason, domain.ReportedFailureReason)
	case domain.ActivityNeedsYou:
		return reason == domain.InterruptedReason || strings.HasPrefix(reason, domain.StoppedShortReasonPrefix) ||
			strings.HasPrefix(reason, domain.UsageLimitReasonPrefix) || strings.HasPrefix(reason, domain.WaitBrokenReasonPrefix) || behindTurn(reason) ||
			strings.HasPrefix(reason, domain.DiskLimitReasonPrefix) || strings.HasPrefix(reason, domain.GuestStoppedReasonPrefix) || agentstatus.IsUsageLimitMessage(reason)
	}
	return false
}

// ownerName is the display name of run's owner, its member id when no name
// is known.
func (s *Service) ownerName(ctx context.Context, run *domain.Run) string {
	name, err := s.memberName(ctx, run.MemberID)
	if err != nil {
		slog.Warn("subsessions: read a subsession owner's name", "run", run.ID, "error", err)
	}
	return cmp.Or(name, string(run.MemberID))
}

func behindTurn(reason string) bool {
	return strings.HasPrefix(reason, domain.BehindTurnReasonPrefix) && strings.HasSuffix(reason, domain.InterruptOrWait) ||
		strings.HasPrefix(reason, domain.WaitBrokenReasonPrefix) && strings.HasSuffix(reason, domain.LegacyInterruptOrWait)
}

// Kinds of stop, as noticeStopped words them.
const (
	stopBehindTurn        = "behind-turn"
	stopReadyNotQueued    = "ready-not-queued"
	stopAgentNotRunning   = "agent-not-running"
	stopSandboxNotStarted = "sandbox-not-started"
	stopVMStopped         = "vm-stopped"
	stopDiskLimit         = "disk-limit"
	stopDisconnected      = "disconnected"
	stopError             = "error"
)

// stopKind is the kind of stop a stopped run is in.
func stopKind(r *domain.Run) string {
	switch {
	case r.Activity == domain.ActivityNeedsYou && behindTurn(r.Reason):
		return stopBehindTurn
	case r.Activity == domain.ActivityNeedsYou && strings.HasPrefix(r.Reason, domain.WaitBrokenReasonPrefix) && strings.HasSuffix(r.Reason, domain.MergeOrQueueIt):
		return stopReadyNotQueued
	case r.ParkedOn(domain.AgentNotRunningReasonPrefix):
		return stopAgentNotRunning
	case r.ParkedOn(domain.SandboxNotStartedReasonPrefix):
		return stopSandboxNotStarted
	case r.ParkedOn(domain.GuestStoppedReasonPrefix):
		return stopVMStopped
	case strings.HasPrefix(r.Reason, domain.DiskLimitReasonPrefix):
		return stopDiskLimit
	case r.Activity == domain.ActivityDisconnected:
		return stopDisconnected
	}
	return stopError
}

// toldAgain is the kind of a stop that only a person or a message ends, and
// empty for any other.
func toldAgain(r *domain.Run) string {
	switch k := stopKind(r); k {
	case stopAgentNotRunning, stopSandboxNotStarted, stopVMStopped:
		return k
	}
	return ""
}

// noticeStopped tells each parent once in a stopped spell about an attached
// child that stopped for over stoppedNoticeAfter, and once more for each
// toldAgain kind the spell turns into, whose notice says what starts the
// child now.
func (s *Service) noticeStopped(ctx context.Context) error {
	return s.noticeSpells(ctx, "child-stopped:", stoppedNoticeAfter, stopped, toldAgain, func(c store.ChildSpell, _ time.Time, cli string) string {
		id := string(c.Child.RunID)
		cancel := "\nTo go on without it: " + cli + " subsession cancel --run-id " + id
		switch stopKind(c.Run) {
		case stopBehindTurn:
			// A message to it would wait behind the same turn.
			return fmt.Sprintf("Subsession %s (%s) has a message waiting behind a turn that shows no progress (%s).", id, c.Child.Purpose, c.Run.Activity) +
				"\nAnother message waits behind that turn too. It goes on when the turn ends, or when a person interrupts the turn." + cancel
		case stopReadyNotQueued:
			// Its wait is healthy: the merge it waits for wakes it.
			return fmt.Sprintf("Subsession %s (%s) waits on a pull request that can merge and that nobody has queued (%s).", id, c.Child.Purpose, c.Run.Activity) +
				"\nIt continues when the pull request merges: merge or queue it, or have the subsession do it: " + cli + " send --to " + id + " --body <text>." + cancel
		case stopAgentNotRunning:
			return fmt.Sprintf("Subsession %s (%s) stopped: its agent is not running, so it will not report, and messages to it wait unread.", id, c.Child.Purpose) +
				"\nIts owner " + s.ownerName(ctx, c.Run) + ", or another member who may steer it, can start the agent again with Resume or Start a new conversation on its page, or cloudfield resume " + id + "." + cancel
		case stopSandboxNotStarted:
			return fmt.Sprintf("Subsession %s (%s) stopped: its sandbox did not start, and Cloudfield does not start it on its own again, so it will not report, and messages to it wait unread.", id, c.Child.Purpose) +
				"\nIts owner " + s.ownerName(ctx, c.Run) + ", or another member who may steer it, can try again with Resume on its page, or cloudfield resume " + id + "." + cancel
		case stopVMStopped:
			return fmt.Sprintf("Subsession %s (%s) stopped: its VM could not start a program, so Cloudfield stopped the VM and kept its disks. It will not report until it starts again.", id, c.Child.Purpose) +
				"\nA message to it starts it again from its disk: " + cli + " send --to " + id + " --body <text>." +
				"\nIts owner " + s.ownerName(ctx, c.Run) + ", or another member who may steer it, can also start it with Resume on its page, or cloudfield resume " + id + "." + cancel
		case stopDiskLimit:
			return fmt.Sprintf("Subsession %s (%s) reached its disk limit: Cloudfield committed its work to its branch and removed its sandbox.", id, c.Child.Purpose) +
				"\nMessages do not start it again; they wait unread until a person resumes it." + cancel
		}
		msg := fmt.Sprintf("Subsession %s (%s) stopped (%s) and does not continue on its own.", id, c.Child.Purpose, c.Run.Activity)
		if c.Run.Activity == domain.ActivityDisconnected {
			msg += "\nIts agent is not running, so messages wait unread until a person reopens it with Retry Enhanced in its Chat view."
		} else {
			msg += "\nOnce the cause below is fixed, wake it with an instruction: " + cli + " send --to " + id + " --body <text>."
		}
		return msg + cancel
	})
}

// noticeSpells tells each parent once per spell about an attached child
// whose states have satisfied in for longer than after; head writes the
// first lines of the message with the command name of the parent's
// container. The notice's key holds the spell's start, so new work starts a
// new spell, and the kind of the child's state, empty when kind is nil. A
// run a person paused, or whose result already reached its parent, is left
// alone.
func (s *Service) noticeSpells(ctx context.Context, prefix string, after time.Duration, in func(domain.RunActivity, string) bool, kind func(*domain.Run) string,
	head func(store.ChildSpell, time.Time, string) string) error {
	now := s.cfg.Now()
	spells, err := s.cfg.Store.ChildrenInSpell(ctx, now.Add(-after), in)
	if err != nil {
		return err
	}
	for _, c := range spells {
		if s.cfg.Runs.Paused(c.Child.RunID) {
			continue
		}
		if reported, err := s.cfg.Store.ChildReported(ctx, c.Child.RunID); err != nil {
			return err
		} else if reported {
			continue
		}
		// An idle body names a growing duration, so a resend under the same
		// key would be refused as a different message.
		key := prefix + string(c.Child.RunID) + ":" + c.Since.UTC().Format(time.RFC3339Nano)
		if kind != nil {
			if k := kind(c.Run); k != "" {
				key += ":" + k
			}
		}
		if _, err := s.cfg.Store.GetRunMessageByIdempotency(ctx, c.Child.RunID, key); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		// The commands come before the reason and report, which a long
		// question can push past the mailbox's body limit.
		msg := head(c, now, s.cfg.Runs.RunCLI(ctx, c.Child.ParentRunID))
		if c.Run.Reason != "" {
			msg += "\nIts status reason: " + truncateSummary(c.Run.Reason)
		}
		if latest, err := s.cfg.Store.LatestReportOfAnyOutcome(ctx, c.Child.RunID); err == nil {
			msg += fmt.Sprintf("\nIts latest report, %s at %s: %s", latest.Outcome, latest.CreatedAt.UTC().Format(time.RFC3339), truncateSummary(latest.Summary))
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		_ = s.mailTo(ctx, c.Child.RunID, c.Child.ParentRunID, msg, key, true)
	}
	return nil
}

func truncateSummary(summary string) string {
	if len(summary) > maxNoticeSummary {
		return strings.ToValidUTF8(summary[:maxNoticeSummary], "") + "…"
	}
	return summary
}

// launchOf chooses the launch c is started with: the account it runs on and
// the options of the launch but for those that tie it to its reservation.
// start reserves a spare session with what it returns and attempt launches
// with it, so the two cannot name different launches while nothing
// changes between them. lead gives the parent the launch runs under, after
// the usage of c's account was read.
func (s *Service) launchOf(ctx context.Context, p *policy, c *domain.ChildReservation, lead func() (*domain.Run, error)) (domain.MemberID, domain.LaunchOptions, error) {
	// The parent's login is checked again here: its owner may have turned
	// it off for shares, or it may have stopped signing in, since the
	// subsession was queued.
	login, err := s.cfg.Runs.ChildLogin(ctx, c.WorkspaceID, c.OwnerID, c.AccountID, c.AccountLogin, c.Harness, c.Mode, p.parent.Permission)
	if err != nil {
		return "", domain.LaunchOptions{}, err
	}
	payer := sync.OnceValues(func() (string, error) {
		return s.cfg.Runs.LoginPayer(ctx, c.WorkspaceID, c.OwnerID, c.Harness, c.Mode)
	})
	// A subsession names no login, so one billed per use, or whose kind
	// cannot be read, serves it only when no login with readable usage left
	// can, unless something else signs the agent in: that pays on every
	// account.
	unknown, err := s.cfg.Runs.LoginUsageUnknown(ctx, c.OwnerID, domain.Account{Member: c.AccountID, Login: login}, c.Harness)
	if err != nil {
		return "", domain.LaunchOptions{}, err
	}
	if unknown {
		paidBy, payerErr := payer()
		if payerErr != nil {
			return "", domain.LaunchOptions{}, payerErr
		}
		unknown = paidBy == ""
	}
	measured, err := fallback.MeasureStart(ctx, s.cfg.Store, s.cfg.Usage, c.OwnerID, domain.Account{Member: c.AccountID, Login: login}, c.Harness, c.Fallback, unknown)
	if err != nil {
		return "", domain.LaunchOptions{}, err
	}
	parent, err := lead()
	if err != nil {
		return "", domain.LaunchOptions{}, err
	}
	workspaces := p.workspaces()
	requested, err := s.cfg.Authorize(ctx, s.cfg.Store, c.OwnerID, string(c.AccountID), workspaces)
	if err != nil {
		return "", domain.LaunchOptions{}, err
	}
	chosen, excluded := fallback.Select(ctx, s.cfg.Store, measured, c.OwnerID, domain.Account{Member: requested, Login: login}, c.Harness, workspaces, c.Fallback, func(ctx context.Context, account domain.Account) (bool, error) {
		if p.settings.Off.Covers(c.Harness, account.Member) {
			return false, nil
		}
		if account.Login.Added() {
			if paidBy, payerErr := payer(); payerErr != nil || paidBy != "" {
				return false, payerErr
			}
		}
		return s.cfg.Runs.FallbackLaunchable(ctx, c.OwnerID, requested, account, c.Harness, c.Mode, parent.Permission)
	})
	if excluded != nil {
		slog.Warn("subsessions: fallback accounts left out of a subsession launch", "child", c.RunID, "error", excluded)
	}
	return chosen.Member, domain.LaunchOptions{
		Model: c.Model, Permission: parent.Permission, PromptParent: parent.ID, RequestedAccount: requested, AccountLogin: chosen.Login, Fallback: c.Fallback,
		FromCommit: c.BaseCommit, FromBranch: c.BaseBranch, ExtraWorkspaces: workspaces[1:],
		LinearIssueURL: cmp.Or(linear.FindIssueURL(c.Task), parent.LinearIssueURL),
	}, nil
}
