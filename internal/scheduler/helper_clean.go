package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// helperCleanAfterHanded is how long a subsession beside its session
	// keeps its tree once its parent's agent was handed its report, and
	// helperCleanAfterReport how long one whose report was not handed over
	// keeps it. Both count again from a person's use of the subsession.
	helperCleanAfterHanded = 15 * time.Minute
	helperCleanAfterReport = time.Hour
	// helperCleanRetry is how long a cleanup that could not publish the
	// subsession's work, and left it running, waits before the next.
	helperCleanRetry = time.Hour

	helperCleanHandedReason = "its parent's agent had read its report"
	helperCleanReportReason = "nobody had read its report for an hour"

	helperCleanedNote = "Removed this subsession's tree from the sandbox of session %s: %s. Its next message starts it again, beside that session or in a sandbox of its own."
)

// helperCleanDue reports why the tree of a subsession that reported at
// reported and was last used at used is removed at now, given delivery,
// what the store holds of its latest report. A subsession that was sent a
// message since has a new instruction, and one whose latest report the
// scheduler has not been handed yet is judged once it has.
func helperCleanDue(delivery store.ReportDelivery, reported, used, now time.Time) (string, bool) {
	if delivery.ReportedAt.IsZero() || delivery.FollowUp || delivery.ReportedAt.After(reported) {
		return "", false
	}
	if !delivery.HandedAt.IsZero() {
		return helperCleanHandedReason, !now.Before(latest(delivery.HandedAt, used).Add(helperCleanAfterHanded))
	}
	return helperCleanReportReason, !now.Before(latest(reported, used).Add(helperCleanAfterReport))
}

// helperKeptLog is the debug line of a look that leaves the tree of a
// subsession that has reported, with why.
const helperKeptLog = "scheduler: a subsession's tree is kept at this look"

// cleanHoldLocked names what keeps the tree of e, a subsession, from a
// cleanup at now, and is empty for one beside its session that has
// reported and done nothing since, beside a session whose VM answers and
// that nothing holds. The caller holds s.mu.
func (s *Scheduler) cleanHoldLocked(e *supervised, now time.Time) string {
	switch {
	case e.helper == nil || e.gone:
		return "it has no tree beside a session"
	case e.idleReportID == "" || !reportedIdleReason(e.idleReason):
		return "it has not reported since its last turn"
	case e.end != nil || !e.status.Live() || !e.launchMode.Interactive():
		return "it is ending or is no interactive session"
	case e.changeHoldLocked() != "":
		return e.changeHoldLocked()
	case now.Before(e.helper.cleanAfter):
		return "its last cleanup did not publish its work and the next one waits"
	case s.heldLocked(e.runID) != nil:
		return "an operator holds it"
	}
	host := s.runs[e.helper.host]
	switch {
	case host == nil || !host.runsHelpersLocked():
		return "its session's VM does not run"
	case host.diskHeld || s.heldLocked(host.runID) != nil:
		return "its session is held"
	}
	return ""
}

// cleanHelpers starts, off the supervisor loop, at most one cleanup: of a
// subsession beside its session whose report is old enough at now. It
// publishes the subsession's work first and removes its tree only once
// that is done, so the subsession stays open with no sandbox and its
// place in the session's VM is free. None starts while an end or a release
// runs. A subsession it leaves is looked at again at the next call.
func (s *Scheduler) cleanHelpers(ctx context.Context, now time.Time) {
	if s.cfg.Helpers == nil || s.cfg.HelperSlots == nil {
		return
	}
	type candidate struct {
		e, session     *supervised
		report         string
		reported, used time.Time
	}
	var open []candidate
	s.mu.Lock()
	for _, e := range s.runs {
		if e.endDone != nil {
			s.mu.Unlock()
			return
		}
		if e.helper == nil || e.gone || e.idleReportID == "" || !reportedIdleReason(e.idleReason) {
			continue
		}
		if hold := s.cleanHoldLocked(e, now); hold != "" {
			slog.Debug(helperKeptLog, "run", e.runID, "reason", hold)
			continue
		}
		open = append(open, candidate{e, s.runs[e.helper.host], e.idleReportID, e.idleReportAt, e.lastUsed})
	}
	s.mu.Unlock()
	for _, c := range open {
		delivery, err := s.cfg.Store.ReportDelivery(ctx, c.e.runID, c.session.runID)
		if err != nil {
			slog.Warn("scheduler: read when a subsession's report was handed over", "run", c.e.runID, "error", err)
			continue
		}
		reason, due := helperCleanDue(delivery, c.reported, c.used, now)
		var hold string
		switch {
		case !due:
			hold = "its report is not old enough or a message followed it"
		case s.agentAtWork(c.e):
			hold = "its agent is at work"
		// The session's lock before the subsession's, as a publish and
		// the session's end take them.
		case !c.session.lifecycleMu.TryLock():
			hold = "another operation on its session is under way"
		case !c.e.lifecycleMu.TryLock():
			c.session.lifecycleMu.Unlock()
			hold = "another operation on it, as the publish of its report, is under way"
		}
		if hold != "" {
			slog.Debug(helperKeptLog, "run", c.e.runID, "reason", hold,
				"reported", delivery.ReportedAt, "handed", delivery.HandedAt, "follow_up", delivery.FollowUp, "used", c.used)
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.cleanHelper(s.superCtx, c.e, c.session, c.report, reason, now)
		}()
		return
	}
}

// cleanHelper publishes what the tree of entry's helper holds, as a report
// does and with the helper running on, and then records the release that
// removes the helper. A publish that fails leaves the subsession as it
// was. The caller holds the lifecycle lock of host, the session, which
// goes once the helper runs on, and then entry's, which the release's job
// lets go of.
func (s *Scheduler) cleanHelper(ctx context.Context, entry, host *supervised, report, reason string, now time.Time) {
	thawed := sync.OnceFunc(host.lifecycleMu.Unlock)
	defer thawed()
	slot, err := s.cfg.HelperSlots.GetHelperSlot(ctx, entry.runID)
	if err == nil {
		err = s.publishHelperLocked(ctx, entry, host, slot, report, commitPrefix(domain.RunRunning)+taskLine(entry.task), thawed)
	}
	s.mu.Lock()
	if err != nil {
		if entry.helper != nil {
			entry.helper.cleanAfter = now.Add(helperCleanRetry)
		}
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		slog.Warn("scheduler: a subsession's tree is kept: its work was not published", "run", entry.runID, "error", err)
		return
	}
	// The publish took its time: only a subsession that still waits on the
	// same report is cleaned.
	hold := s.cleanHoldLocked(entry, now)
	if s.runs[entry.runID] != entry || hold != "" || entry.idleReportID != report || s.superCtx.Err() != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		slog.Debug(helperKeptLog, "run", entry.runID, "reason", cmp.Or(hold, "it reported again, is another's by now, or the server stops"))
		return
	}
	done, err := s.recordReleaseLocked(entry, endIntent{Reason: reason, LastUsed: entry.lastUsed}, s.runJob)
	if done == nil {
		entry.lifecycleMu.Unlock()
	}
	if err != nil {
		slog.Warn("scheduler: record the cleanup of a subsession's tree", "run", entry.runID, "error", err)
	}
}

// helperReturns decides where entry, a subsession whose tree a cleanup
// removed, gets its next sandbox, by the rule its launch was placed by. It
// reports true with a place held beside its session, and false once entry
// is a session that takes a VM of its own: the session ended, takes no
// helper now, or moved the subsession's branch in its checkout, from which
// the guest then cuts no tree.
func (s *Scheduler) helperReturns(ctx context.Context, entry *supervised) (bool, error) {
	s.mu.Lock()
	host := entry.helper.host
	s.mu.Unlock()
	var reason string
	if slots := s.cfg.HelperSlots; slots != nil {
		slot, err := slots.GetHelperSlot(ctx, entry.runID)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return false, err
		case slot.State != store.HelperRemoved:
			return false, fmt.Errorf("%w: the subsession still has a place in the VM of session %s", ErrInvalidTransition, slot.Host)
		case slot.KeptRef != "":
			reason = "the session moved or removed the subsession's branch in its checkout"
		}
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return false, err
	}
	parent, err := s.cfg.Store.GetRun(ctx, host)
	switch {
	case reason != "":
	case errors.Is(err, store.ErrNotFound):
		reason = "the session it ran beside has ended"
	case err != nil:
		return false, err
	default:
		// The subsession was among its parent's live ones all along.
		reason = s.HelperPlacement(ctx, parent, run.MemberID, run.Account(), run.Harness, run.Mode, run.Permission, math.MaxInt)
		if reason == "" && !s.holdHelperPlace(host) {
			reason = "the session takes no subsession beside it now"
		}
	}
	s.mu.Lock()
	if reason == "" {
		entry.helper.held = true
	} else {
		entry.helper = nil
	}
	err = s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if err != nil {
		return false, fmt.Errorf("record where the subsession starts again: %w", err)
	}
	if reason != "" {
		slog.Info("scheduler: subsession starts again in a VM of its own", "run", entry.runID, "session", host, "reason", reason)
	}
	return reason == "", nil
}
