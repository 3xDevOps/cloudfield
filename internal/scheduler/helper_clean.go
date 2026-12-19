package scheduler

import (
	"context"
	"errors"
	"log/slog"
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

func latest(times ...time.Time) time.Time {
	var last time.Time
	for _, t := range times {
		if t.After(last) {
			last = t
		}
	}
	return last
}

// cleanableLocked reports a subsession beside its session that has
// reported and done nothing since, beside a session whose VM answers and
// that nothing holds. The caller holds s.mu.
func (s *Scheduler) cleanableLocked(e *supervised, now time.Time) bool {
	if e.helper == nil || e.gone || e.end != nil || !e.status.Live() || !e.launchMode.Interactive() ||
		e.idleReportID == "" || !reportedIdleReason(e.idleReason) ||
		e.changeHoldLocked() != "" || now.Before(e.helper.cleanAfter) || s.heldLocked(e.runID) != nil {
		return false
	}
	host := s.runs[e.helper.host]
	return host != nil && host.runsHelpersLocked() && !host.diskHeld && s.heldLocked(host.runID) == nil
}

// cleanHelpers starts, off the supervisor loop, at most one cleanup: of a
// subsession beside its session whose report is old enough at now. It
// publishes the subsession's work first and removes its tree only once
// that is done, so the subsession stays open with no sandbox and its
// place in the session's VM is free. None starts while an end or a release
// runs.
func (s *Scheduler) cleanHelpers(ctx context.Context, now time.Time) {
	if s.cfg.Helpers == nil || s.cfg.HelperSlots == nil {
		return
	}
	type candidate struct {
		e              *supervised
		host           domain.RunID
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
		if s.cleanableLocked(e, now) {
			open = append(open, candidate{e, e.helper.host, e.idleReportID, e.idleReportAt, e.lastUsed})
		}
	}
	s.mu.Unlock()
	for _, c := range open {
		delivery, err := s.cfg.Store.ReportDelivery(ctx, c.e.runID, c.host)
		if err != nil {
			slog.Warn("scheduler: read when a subsession's report was handed over", "run", c.e.runID, "error", err)
			continue
		}
		reason, due := helperCleanDue(delivery, c.reported, c.used, now)
		if !due || s.agentAtWork(c.e) || !c.e.lifecycleMu.TryLock() {
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.cleanHelper(s.superCtx, c.e, c.report, reason, now)
		}()
		return
	}
}

// cleanHelper publishes what the tree of entry's helper holds, as a report
// does and with the helper running on, and then records the release that
// removes the helper. A publish that fails leaves the subsession as it
// was. The caller holds entry's lifecycle lock, which the release's job
// lets go of.
func (s *Scheduler) cleanHelper(ctx context.Context, entry *supervised, report, reason string, now time.Time) {
	head, err := s.publishHelperLocked(ctx, entry, commitPrefix(domain.RunRunning)+taskLine(entry.task))
	if err == nil && head == "" {
		err = errors.New("the subsession's tree gave no commit to publish")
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
	if s.runs[entry.runID] != entry || !s.cleanableLocked(entry, now) || entry.idleReportID != report || s.superCtx.Err() != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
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
