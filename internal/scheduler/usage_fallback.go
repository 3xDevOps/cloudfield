package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/adapter"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// UsageFallback wires reactive usage fallback: a live run whose agent hit
// its account's usage limit continues on another account.
type UsageFallback struct {
	Usage fallback.QuotaReader
	// AuthorizationMu is the mutex the RPC layer holds over a launch until
	// its admission and over a share revocation; a move holds it from
	// choosing the account until the run records it, and not while it
	// replaces the container.
	AuthorizationMu *ctxlock.Mutex
	// Note posts a system note to the run's room; key makes it idempotent.
	Note func(ctx context.Context, run *domain.Run, body, key string) error
}

// UseUsageFallback attaches the seams built after the scheduler.
func (s *Scheduler) UseUsageFallback(f UsageFallback) {
	s.mu.Lock()
	s.usageFallback = &f
	s.mu.Unlock()
}

func (s *Scheduler) usageFallbackSeam() *UsageFallback {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usageFallback
}

// usageLimitReason starts the reason of a run whose account ran out with no
// account to continue on, or whose move to one failed. The dashboard matches
// it (web/src/lib/needs-you.ts).
const usageLimitReason = domain.UsageLimitReasonPrefix

// usageLimitSegment is the reason an account segment records for a move.
const usageLimitSegment = "usage limit"

// usageStreamRetry and usageStreamRetryMax bound the delay before the
// usage-limit stream resubscribes after it failed.
const (
	usageStreamRetry    = 100 * time.Millisecond
	usageStreamRetryMax = 30 * time.Second
)

// usageMoveTimeout bounds a move: removing the container, starting another
// and reopening the agent's session.
const usageMoveTimeout = 5 * time.Minute

// accountSwap is a move to another account the run has recorded but not
// finished. The sidecar keeps it so a restart can tell which account the
// container runs on, and send an Enhanced session the continuation the move
// did not get to.
type accountSwap struct {
	From      domain.MemberID `json:"from"`
	FromLogin domain.LoginID  `json:"from_login,omitempty"`
	To        domain.MemberID `json:"to"`
	ToLogin   domain.LoginID  `json:"to_login,omitempty"`
	// Container is the container created on To, empty until it exists.
	Container string `json:"container,omitempty"`
	// Continuation is the prompt the Enhanced session on To is still owed.
	// Sending records that it is being sent: it is sent at most once, so a
	// restart that finds Sending never sends it again.
	Continuation string `json:"continuation,omitempty"`
	Sending      bool   `json:"sending,omitempty"`
	// perUse is whether To's login is billed per use, read before the old
	// container goes so that no read can fail the move after it.
	perUse bool
}

func (a *accountSwap) to() domain.Account {
	return domain.Account{Member: a.To, Login: a.ToLogin}
}

// noFallbackReason says why no account took over from the one the run is on:
// none other was shared, every one is exhausted or already used by the run,
// or the ones that may have usage left cannot run harness.
func noFallbackReason(owner, harness string, measured fallback.Measured, from domain.Account) string {
	others, exhausted := 0, true
	for account, share := range measured {
		if account == from {
			continue
		}
		others++
		exhausted = exhausted && share >= fallback.ExhaustedPercent
	}
	reason := usageLimitReason + owner + "'s account; "
	switch {
	case !fallback.Reads(harness):
		return reason + "Cloudfield cannot read " + harness + "'s usage, so its sessions do not move to another account"
	case others == 0:
		return reason + "no other account is shared to fall back on"
	case exhausted:
		return reason + "no fallback has usage left"
	}
	return reason + "no account that may have usage left can run " + harness + " here"
}

// usageMovableLocked reports whether entry's run may move to another account
// now: a live run nothing else is changing, in its terminal (Standard) when
// terminal is set and otherwise Enhanced or headless. Caller holds s.mu.
func (s *Scheduler) usageMovableLocked(entry *supervised, terminal bool) bool {
	return s.runs[entry.runID] == entry && entry.containerID != "" && !entry.destroyPending &&
		!entry.killRequested && !entry.paused && entry.switching == "" && entry.switchIntent == nil &&
		!entry.evidencePending && entry.reported == "" && !entry.reportFinishing &&
		(entry.status == domain.RunRunning || entry.status == domain.RunNeedsAttention) &&
		(entry.launchMode == domain.LaunchTUI) == terminal
}

type usageOutcome int

const (
	// usageRefused: the run is not this move's to take; it carries on as
	// it would have without fallback.
	usageRefused usageOutcome = iota
	// usageSkipped: another move holds the run, or the usage limit that
	// triggered this one was already acted on; nothing is reported.
	usageSkipped
	// usageNoFallback: the run stays where it is and stops with the reason.
	usageNoFallback
	usageContinued
	// usageFailed: the move failed with the run's container gone; the
	// caller finalizes the run with the reason.
	usageFailed
	// usageEnded: the run was finalized; there is nothing left to do.
	usageEnded
	// usageShutdown: the server is stopping. The move changed nothing that
	// decides the run's outcome, and leaves its usage-limit mark and any
	// marker for recovery.
	usageShutdown
)

// continueLiveRun moves a run whose live agent hit the usage limit it
// reported as message to the next account. For usageNoFallback it returns
// the reason the run stops with.
func (s *Scheduler) continueLiveRun(entry *supervised, terminal bool, message string) (usageOutcome, string) {
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	skipped := entry.moving || entry.usageLimit != message
	if entry.moving && entry.usageLimit == message {
		entry.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
	}
	claimed := !skipped && s.usageMovableLocked(entry, terminal) && !entry.finalizing && !entry.exitObserved
	if claimed {
		entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	switch {
	case skipped:
		return usageSkipped, ""
	case !claimed:
		return usageRefused, ""
	}
	ctx, cancel := context.WithTimeout(s.superCtx, usageMoveTimeout)
	defer cancel()
	outcome, reason := s.moveAccount(ctx, entry, usageMove)
	switch outcome {
	case usageContinued, usageEnded, usageShutdown:
		return outcome, ""
	case usageFailed:
		s.finalizeWithReason(entry, reason)
		return usageEnded, ""
	}
	if finalized, _ := s.releaseMoveClaim(entry); finalized {
		return usageEnded, ""
	}
	// A revoke recheck that claimed the run during the release's probe
	// would refuse the stop; it follows the limit once it lets go.
	s.mu.Lock()
	reclaimed := entry.moving
	if reclaimed {
		entry.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
	}
	s.mu.Unlock()
	if reclaimed {
		return usageSkipped, ""
	}
	// The claim may have kept an earlier move from sending its continuation.
	if swap := s.acp.owedContinuation(entry); swap != nil {
		s.goContinuation(entry, swap)
	}
	return usageNoFallback, reason
}

// releaseMoveClaim gives up a move's claim on a run that stays where it is.
// The wait for the container's exit leaves an exit it saw while the move held
// the claim to the claim's owner, so a container that exited or was killed
// meanwhile is finalized here. A move that already completed released its
// claim and has nothing left to release. It reports whether it finalized the
// run, and the usage limit the claim held back, which only the release that
// let go of the claim gets.
func (s *Scheduler) releaseMoveClaim(entry *supervised) (bool, *agentstatus.Report) {
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	held := entry.moving
	var limit *agentstatus.Report
	if held {
		entry.finalizing, entry.moving, entry.moveFrom = false, false, ""
		limit, entry.usageHeld = entry.usageHeld, nil
		// A release that holds nothing leaves another release's replay.
		if limit != nil {
			entry.usageReplay = limit
		}
		// A reader that read the run during the claim held its needs back,
		// and cleared them. A container that exited meanwhile stays held.
		if !entry.exitYielded {
			entry.inputPublishPending = true
			if err := s.publishPendingInputLocked(context.Background(), entry); err != nil {
				slog.Warn("scheduler: publish the needs a move's claim held", "run", entry.runID, "error", err)
			}
		}
	}
	cid := entry.containerID
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if !held {
		return false, nil
	}
	// The hand-over of the prompts parked for the conversation stopped at
	// the claim.
	s.unpark(entry.runID)
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ExitProbeTimeout)
	st, err := s.cfg.Runtime.Wait(ctx, cid)
	cancel()
	switch {
	case errors.Is(err, runtime.ErrNotFound):
		st.Code = -1
	case err != nil:
		// A container still running leaves its wait in place. Only a wait
		// that yielded to this move, and so saw an exit this probe could not
		// read, is replaced.
		s.mu.Lock()
		yielded := entry.waitYielded
		if yielded {
			entry.waitStarted, entry.waitYielded = false, false
		}
		s.mu.Unlock()
		if yielded {
			s.startSupervision(entry)
		}
		return false, limit
	}
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	entry.waitYielded = false
	claimed := s.runs[entry.runID] == entry && entry.containerID == cid && !entry.finalizing
	if claimed {
		entry.finalizing = true
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if claimed {
		s.recordExitObserved(entry, st.Code)
		s.finalize(entry, st.Code)
	}
	return true, nil
}

// continueExitedRun moves a headless run whose agent exited on its usage
// limit to the next account, from finalize, which has claimed it. It
// reports whether the run continues; otherwise finalize goes on with the
// reason it set.
func (s *Scheduler) continueExitedRun(entry *supervised, code int) bool {
	s.mu.Lock()
	candidate := code != 0 && entry.launchMode == domain.LaunchHeadless && !entry.acp &&
		!entry.killRequested && entry.reported == "" && entry.failReason == ""
	s.mu.Unlock()
	if !candidate {
		s.clearUsageLimit(entry)
		return false
	}
	ctx, cancel := context.WithTimeout(s.superCtx, usageMoveTimeout)
	defer cancel()
	if !s.awaitUsageLimit(entry) {
		return false
	}
	s.mu.Lock()
	movable := s.usageMovableLocked(entry, false)
	s.mu.Unlock()
	if !movable {
		s.clearUsageLimit(entry)
		return false
	}
	// A successful move already dropped the old container's mark; a mark
	// left now is the new container's.
	s.mu.Lock()
	entry.moving, entry.moveFrom = true, entry.containerID
	s.mu.Unlock()
	outcome, reason := s.moveAccount(ctx, entry, usageMove)
	switch outcome {
	case usageContinued, usageShutdown:
		return true
	}
	s.mu.Lock()
	entry.moving, entry.moveFrom = false, ""
	s.mu.Unlock()
	s.clearUsageLimit(entry)
	s.mu.Lock()
	entry.failReason = reason
	s.mu.Unlock()
	return false
}

// clearUsageLimit drops a usage-limit mark once a move has acted on it, so a
// later exit of the same container, or of a reopened retained one, is not
// taken for it. A move in progress keeps the mark: a limit the replacement
// reports is followed once it is done.
func (s *Scheduler) clearUsageLimit(entry *supervised) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.usageLimit == "" || entry.moving {
		return
	}
	entry.usageLimit = ""
	if s.runs[entry.runID] != entry {
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: clear the usage limit", "run", entry.runID, "error", err)
	}
}

// awaitUsageLimit reports whether the run's adapter saw the usage limit. The
// adapter reads the agent's output beside the exit, so for a harness with
// an adapter it waits briefly for the mark.
func (s *Scheduler) awaitUsageLimit(entry *supervised) bool {
	run, err := s.cfg.Store.GetRun(context.Background(), entry.runID)
	if err != nil {
		return false
	}
	if _, ok := adapter.ForHarness(run.Harness); !ok {
		return false
	}
	deadline := time.Now().Add(exitDrainWait)
	for {
		s.mu.Lock()
		marked := entry.usageLimit != ""
		s.mu.Unlock()
		if marked || time.Now().After(deadline) {
			return marked
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// UsageLimited reports whether the live run's last report, its agent's or a
// usage move's that found no account to continue on, says its turn stopped
// on the account's usage limit.
func (s *Scheduler) UsageLimited(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.agentReport.State == agentstatus.Idle && entry.agentReport.UsageLimit
}

// markUsageLimit records the adapter's usage-limit signal for a headless
// run, in the sidecar too, so a restart that finds the agent exited still
// knows why. A signal read while a move replaces the container, or from a
// container on another login than the run's now, is the replaced one's and
// is dropped.
func (s *Scheduler) markUsageLimit(run domain.RunID, limit events.RunUsageLimitPayload) {
	s.mu.Lock()
	entry := s.runs[run]
	live := entry != nil && entry.launchMode == domain.LaunchHeadless && !entry.acp && !entry.moving &&
		(limit.Account == "" || (domain.Account{Member: limit.Account, Login: limit.Login}) == entry.account)
	newSession := live && domain.ValidAgentSessionID(limit.SessionID) && entry.agentSessionID != limit.SessionID
	if live {
		if newSession {
			entry.agentSessionID = limit.SessionID
		}
		s.setUsageLimitLocked(entry, limit.Message)
	}
	s.mu.Unlock()
	if newSession {
		s.recordAgentSession(context.Background(), entry)
	}
}

// setUsageLimitLocked records the agent's usage-limit message until a move
// has acted on it, in the sidecar too, so a server that stops first moves
// the run after its restart. Caller holds s.mu.
func (s *Scheduler) setUsageLimitLocked(entry *supervised, message string) {
	entry.usageLimit = message
	if s.runs[entry.runID] != entry {
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist the usage limit", "run", entry.runID, "error", err)
	}
}

// continueStandard moves a Standard run whose agent reported message, its
// usage limit. A run that does not move gets the report it would have had
// without fallback, or the reason it cannot move.
func (s *Scheduler) continueStandard(entry *supervised, message string) {
	outcome, stopped := s.continueLiveRun(entry, true, message)
	switch outcome {
	case usageContinued, usageShutdown, usageSkipped:
		return
	}
	s.clearUsageLimit(entry)
	report := agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
	switch outcome {
	case usageEnded:
		return
	case usageNoFallback:
		report.Reason = stopped
	}
	// Applied directly: this run already had its move.
	if _, err := s.applyAgentReport(context.Background(), entry.runID, report); err != nil {
		slog.Warn("scheduler: report the exhausted account", "run", entry.runID, "error", err)
	}
}

// resumeUsageMove starts the move a live run's recorded usage limit still
// owes, after a restart or a revoke recheck that held it back, once recovery
// has reconciled the run's development resources.
func (s *Scheduler) resumeUsageMove(entry *supervised) {
	s.mu.Lock()
	message, mode, acp := entry.usageLimit, entry.launchMode, entry.acp
	s.mu.Unlock()
	if message == "" {
		return
	}
	s.goHandle(usageLimitWork, entry.runID, "usage limit", func() {
		select {
		case <-s.recoveryReady:
		case <-s.superCtx.Done():
			return
		}
		switch {
		case acp:
			s.acp.usageLimit(entry, s.acp.current(entry.runID), mode == domain.LaunchHeadless, acphost.TurnState{Reason: "error", Failed: errors.New(message)}, message)
		case mode == domain.LaunchTUI:
			s.continueStandard(entry, message)
		}
	})
}

// goMove runs a move its trigger cannot wait for, a hook or a session
// callback, where Close waits for it. Close cancels superCtx under s.mu, so
// no move starts once it waits.
func (s *Scheduler) goMove(move func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.superCtx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		move()
	}()
}

const usageLimitWork = "act on a session's usage limit"

// goContinuation sends entry's agent the continuation a move owes it.
func (s *Scheduler) goContinuation(entry *supervised, swap *accountSwap) {
	s.goHandle("continue a session that moved", entry.runID, "move to another account", func() { s.acp.sendContinuation(entry, swap) })
}

// continueTerminalRun takes a Standard run's report that its agent stopped
// on the usage limit, and reports whether it did. The move runs behind the
// agent's hook, which must return at once; when the run is not moved, the
// report applies as it would have without fallback. An error is the input
// updates' alone: the move has started by then. A report for which current,
// if set, does not hold under the same lock is dropped.
func (s *Scheduler) continueTerminalRun(ctx context.Context, run domain.RunID, report agentstatus.Report, current func(*supervised) bool) (bool, error) {
	s.mu.Lock()
	entry := s.runs[run]
	if current != nil && (entry == nil || !current(entry)) {
		s.mu.Unlock()
		return true, nil
	}
	if entry != nil && entry.moving {
		entry.usageReplay = nil
		// The move in flight replaces the agent that reported this, unless
		// the report is the replacement's: the move follows that limit once
		// it is done. A revoke recheck that keeps the agent follows its limit
		// once it lets go.
		newSession, replacing := false, entry.replacing
		if entry.containerID == entry.moveFrom && !replacing {
			entry.usageHeld = &report
		}
		if replacing {
			newSession = s.recordReportedSessionLocked(entry, report.SessionID)
			s.setUsageLimitLocked(entry, report.Reason)
		}
		s.mu.Unlock()
		if newSession {
			s.recordAgentSession(ctx, entry)
		}
		var err error
		if replacing && len(report.InputUpdates) != 0 {
			_, err = s.applyAgentReportIf(ctx, run, agentstatus.Report{InputUpdates: report.InputUpdates}, current)
		}
		return true, err
	}
	movable := entry != nil && s.usageMovableLocked(entry, true) && !entry.finalizing && !entry.exitObserved
	newSession := movable && s.recordReportedSessionLocked(entry, report.SessionID)
	if movable {
		entry.usageReplay = nil
		s.setUsageLimitLocked(entry, report.Reason)
	}
	s.mu.Unlock()
	if !movable {
		return false, nil
	}
	if newSession {
		s.recordAgentSession(ctx, entry)
	}
	// Only the execution report waits for the move.
	var err error
	if len(report.InputUpdates) != 0 {
		_, err = s.applyAgentReport(ctx, run, agentstatus.Report{InputUpdates: report.InputUpdates})
	}
	s.goHandle(usageLimitWork, run, "usage limit", func() { s.continueStandard(entry, report.Reason) })
	return true, err
}

// subscribeUsageLimits replays from after when asked to and the bus keeps a
// log, and otherwise subscribes from now.
func (s *Scheduler) subscribeUsageLimits(ctx context.Context, after uint64, replay bool) (events.Subscription, error) {
	opts := events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunUsageLimit}}}
	if replay && s.cfg.EventSeq != nil {
		replayed := opts
		replayed.Replay, replayed.AfterSeq = true, after
		return s.cfg.Bus.Subscribe(ctx, replayed)
	}
	return s.cfg.Bus.Subscribe(ctx, opts)
}

// watchUsageLimits marks the runs whose adapters read a usage limit in
// their agents' output, until ctx ends. A limit must not be lost: a dropped
// event or a closed stream resubscribes with replay from the last event
// handled, or from start, the log's position when sub began, before any. A
// stream that keeps failing is retried with a growing delay.
func (s *Scheduler) watchUsageLimits(ctx context.Context, sub events.Subscription, start uint64) {
	last := start
	delay := time.Duration(0)
	for {
		handled := s.consumeUsageLimits(ctx, sub, last)
		_ = sub.Close()
		if ctx.Err() != nil {
			return
		}
		switch err := sub.Err(); {
		case err == nil || handled > last:
			delay = 0
		case delay == 0:
			slog.Warn("scheduler: usage-limit stream failed; retrying", "error", err)
			delay = usageStreamRetry
		default:
			delay = min(2*delay, usageStreamRetryMax)
		}
		last = handled
		for {
			if delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			next, err := s.subscribeUsageLimits(ctx, last, true)
			if err == nil {
				sub = next
				break
			}
			if errors.Is(err, events.ErrBusClosed) || ctx.Err() != nil {
				return
			}
			if delay == 0 {
				slog.Warn("scheduler: resubscribe to usage limits; retrying", "error", err)
				delay = usageStreamRetry
			} else {
				delay = min(2*delay, usageStreamRetryMax)
			}
		}
	}
}

// consumeUsageLimits returns at a dropped event, for the caller to replay
// from the last sequence it handled.
func (s *Scheduler) consumeUsageLimits(ctx context.Context, sub events.Subscription, last uint64) uint64 {
	for {
		select {
		case <-ctx.Done():
			return last
		case e, ok := <-sub.Events():
			if !ok || sub.Dropped() > 0 {
				return last
			}
			if p, isLimit := e.Payload.(events.RunUsageLimitPayload); isLimit {
				s.markUsageLimit(e.RunID, p)
			}
			last = max(last, e.Seq)
		}
	}
}

// moveRefused leaves a run whose move removed its sandbox and then could
// not start it again, for err, as a refused wake leaves one: open on the
// account the move recorded, with no sandbox, needing its member. It
// reports false, and leaves the move to end the run, when a stop or kill
// came during the move or the run's sandbox cannot be started again.
func (s *Scheduler) moveRefused(ctx context.Context, entry *supervised, run *domain.Run, from domain.Account, err error) bool {
	s.mu.Lock()
	if entry.killRequested || !resumable(run) {
		s.mu.Unlock()
		return false
	}
	entry.accountSwap = nil
	entry.finalizing, entry.moving, entry.moveFrom, entry.replacing = false, false, "", false
	entry.waitStarted, entry.waitYielded, entry.exitYielded = false, false, false
	entry.usageLimit = ""
	s.mu.Unlock()
	s.publishAccount(ctx, run.ID, from)
	_ = s.startFailed(ctx, entry, err)
	// Unpark only after startFailed, so a prompt parked during the move
	// waits for the next start.
	s.unpark(run.ID)
	return true
}

func (s *Scheduler) finalizeWithReason(entry *supervised, reason string) {
	s.mu.Lock()
	entry.failReason, entry.moving, entry.moveFrom = reason, false, ""
	s.mu.Unlock()
	s.finalize(entry, -1)
}

// moveAccount moves the claimed run to the next account in its fallback
// policy, for the reason m, and resumes the agent's session there. usageNoFallback leaves the
// run where it is, with the reason it stops with; usageFailed means its
// container is gone and the reason is what it fails with.
func (s *Scheduler) moveAccount(ctx context.Context, entry *supervised, m accountMove) (usageOutcome, string) {
	var outcome usageOutcome
	var reason string
	contain.Run("move a session to another account", string(entry.runID), func() {
		outcome, reason = s.tryMove(ctx, entry, m)
	}, func(err error) {
		// The caller lets go of its claim on the run, or ends the run when
		// its container is gone.
		outcome, reason = usageNoFallback, unhandledError("move to another account", err).Error()
	})
	if outcome != usageContinued && s.superCtx.Err() != nil {
		return usageShutdown, ""
	}
	return outcome, reason
}

func (s *Scheduler) tryMove(ctx context.Context, entry *supervised, m accountMove) (usageOutcome, string) {
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return usageNoFallback, m.cannotContinue("the account owner", "load the session: "+err.Error())
	}
	from := run.Account()
	fromName := s.accountLabel(ctx, from, run.Harness)
	stop := func(cause string) (usageOutcome, string) {
		return usageNoFallback, m.cannotContinue(fromName, cause)
	}
	if m.actor == "" && !m.revoked {
		s.noteCreditsSpent(ctx, run, from)
	}
	s.mu.Lock()
	shared := entry.sharedVMRefusalLocked("change account")
	s.mu.Unlock()
	if shared != "" {
		return stop(shared)
	}
	if run.Harness == "codex" && from.Login.Added() {
		return stop("a named Codex login cannot change during a session. Start a new session to use another login")
	}
	f := s.usageFallbackSeam()
	var logins []domain.AgentLogin
	var listErr error
	if run.Harness != "codex" {
		logins, listErr = s.cfg.Store.ListAgentLogins(ctx, from.Member, run.Harness)
	}
	if m.actor == "" && !m.revoked && len(logins) > 0 && f != nil && f.Usage != nil {
		s.noteRunOut(ctx, f, run, from)
	}
	if m.actor == "" && run.Fallback.Disabled {
		return usageNoFallback, m.stopped(fromName) + "fallback is off for this session"
	}
	if f == nil || (m.actor == "" && f.Usage == nil) {
		return stop("usage fallback is not configured on this server")
	}
	if run.HomeMemberID == "" {
		return stop("the session predates narrowed account shares, and its container mounts the account owner's whole home")
	}
	profile, _, err := s.launchProfile(ctx, run.HomeMember(), from.Member, run.Harness)
	if err != nil {
		return stop(err.Error())
	}
	s.mu.Lock()
	session := entry.agentSessionID
	s.mu.Unlock()
	if session == "" {
		session = run.HarnessSessionID
	}
	resume := profile.HeadlessResumeArgs
	if run.Mode == domain.LaunchTUI {
		resume = profile.ResumeArgs
	}
	if !run.ACP {
		switch {
		case len(resume) == 0:
			return stop(profile.Name + " cannot resume its conversation in this mode")
		case !domain.ValidAgentSessionID(session):
			return stop("the agent has not reported a conversation to resume")
		}
	}
	if m.actor != "" {
		if !domain.ValidAgentSessionID(session) {
			return stop("the agent has not reported a conversation to resume")
		}
		release, capErr := s.reserveCapacity(ctx)
		if capErr != nil {
			return stop(capErr.Error())
		}
		defer release()
		var to domain.Account
		run, to, _, err = s.chooseMove(ctx, entry, f, m, run.ID, from, nil)
		if err != nil {
			return stop(err.Error())
		}
		return s.replaceContainer(ctx, entry, f, m, run, from, to, session, "")
	}
	var measured fallback.Measured
	// reported is the vendor's message as a move off an account with added
	// logins keeps it in the item log; it is empty otherwise.
	var reported string
	if m.revoked {
		measured, err = fallback.MeasureAway(ctx, s.cfg.Store, f.Usage, run.MemberID, from, run.Harness, run.Fallback)
	} else {
		var segments []*store.RunAccountSegment
		segments, err = s.cfg.Store.ListRunAccountSegments(ctx, run.ID)
		if err != nil {
			return stop(err.Error())
		}
		// An account counts as used only where the agent signed in with its
		// own login: the home's, or a shared login the runtime confirmed in
		// the container. A shared account whose login never reached the
		// container spent nothing of its own.
		s.mu.Lock()
		verified := slices.Clone(entry.verifiedLogins)
		s.mu.Unlock()
		used := make([]domain.Account, 0, len(segments))
		for i, segment := range segments {
			if i+1 < len(segments) && segments[i+1].Reason == store.RunAccountManualReason {
				continue
			}
			account := segment.Account()
			if account.Member == run.HomeMember() || slices.Contains(verified, account) {
				used = append(used, account)
			}
		}
		s.mu.Lock()
		message := entry.usageLimit
		s.mu.Unlock()
		if listErr != nil {
			return stop(listErr.Error())
		}
		restricted := false
		if len(logins) > 0 {
			reported = vendorLine(message)
			if refusal := s.checkTeammateSignal(ctx, f, run, from); refusal != "" {
				return usageNoFallback, m.stopped(fromName) + refusal
			}
			// A seat, allocation, group or model message is a restriction
			// on the account, not a spent balance: its other logins share it
			// and are no candidates.
			restricted = !agentstatus.IsDepletionMessage(message)
		}
		if restricted {
			s.noteRestricted(entry, from.Member)
			m.restricted = true
		}
		measured, err = fallback.MeasureNext(ctx, s.cfg.Store, f.Usage, run.MemberID, from, used, run.Harness, run.Fallback)
	}
	if err != nil {
		return stop("read fallback usage: " + err.Error())
	}
	s.mu.Lock()
	left := slices.Clone(entry.restricted)
	s.mu.Unlock()
	maps.DeleteFunc(measured, func(account domain.Account, _ float64) bool {
		return account != from && slices.Contains(left, account.Member)
	})
	// Admitted like a launch, and held until the replacement has started.
	release, err := s.reserveCapacity(ctx)
	if err != nil {
		return stop(err.Error())
	}
	defer release()
	run, to, excluded, err := s.chooseMove(ctx, entry, f, m, run.ID, from, measured)
	switch {
	case err != nil:
		return stop(err.Error())
	case to.Member == "" && excluded != nil:
		return stop(excluded.Error())
	case to.Member == "" && m.revoked:
		return usageNoFallback, m.stopped(fromName) + "no other account can run " + run.Harness
	case to.Member == "":
		return usageNoFallback, noFallbackReason(fromName, run.Harness, measured, from) + s.triedLogins(ctx, f, run, m)
	case excluded != nil:
		slog.Warn("scheduler: fallback accounts left out of a move", "run", run.ID, "error", excluded)
	}
	return s.replaceContainer(ctx, entry, f, m, run, from, to, session, reported)
}

// mayLaunch is the launch admission a member's own standing needs in every
// one of workspaces, checked again for a move as for a launch.
func (s *Scheduler) mayLaunch(ctx context.Context, id domain.MemberID, workspaces []domain.WorkspaceID) error {
	member, err := s.cfg.Store.GetMember(ctx, id)
	if err != nil {
		return err
	}
	if member.Pending {
		return fmt.Errorf("%w: %s's membership is pending, never admitted", permissions.ErrDenied, member.DisplayName)
	}
	actor := permissions.ActorOf(member)
	for _, ws := range workspaces {
		if err := permissions.Check(permissions.Launch, actor, permissions.Target{Workspace: ws}); err != nil {
			return fmt.Errorf("%s may not launch in workspace %s: %w", member.DisplayName, ws, err)
		}
	}
	return nil
}

// chooseMove chooses the account under the authorization mutex and writes
// the move's marker. The run is read again under the mutex and authorised
// for both the member whose home its container mounts and its current owner,
// who differ after a handoff; an account measured for an earlier owner but
// not shared with this one is left out. It returns the run as read, and no
// account when none qualifies with excluded joining the candidate checks
// that failed. commitMove records the account once the old container is
// gone.
func (s *Scheduler) chooseMove(ctx context.Context, entry *supervised, f *UsageFallback, m accountMove, id domain.RunID, from domain.Account, measured fallback.Measured) (*domain.Run, domain.Account, error, error) {
	var none domain.Account
	f.AuthorizationMu.Lock()
	defer f.AuthorizationMu.Unlock()
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, none, nil, fmt.Errorf("load the session: %w", err)
	}
	if run.Account() != from {
		return nil, none, nil, fmt.Errorf("the session moved to %s's account meanwhile", s.memberName(ctx, run.AccountMember()))
	}
	if m.actor != "" && run.MemberID != m.actor {
		return nil, none, nil, errors.New("the session was handed off meanwhile")
	}
	home := run.HomeMember()
	workspaces := runWorkspaces(run)
	for _, member := range slices.Compact([]domain.MemberID{home, run.MemberID}) {
		if launchErr := s.mayLaunch(ctx, member, workspaces); launchErr != nil {
			return nil, none, nil, launchErr
		}
	}
	var to domain.Account
	var excluded error
	if m.actor != "" {
		if m.target == from {
			return nil, none, nil, errors.New("the session is already on that subscription")
		}
		if checkErr := s.checkSubscription(ctx, run, m.target); checkErr != nil {
			return nil, none, nil, checkErr
		}
		to = m.target
	} else {
		to, excluded, err = s.selectFallbackMove(ctx, run, from, measured)
		if err != nil {
			return nil, none, nil, err
		}
	}
	if to == from {
		return run, none, excluded, nil
	}
	perUse, err := s.LoginPerUse(ctx, home, to, run.Harness)
	if err != nil {
		return nil, none, nil, err
	}
	swap := &accountSwap{From: from.Member, FromLogin: from.Login, To: to.Member, ToLogin: to.Login, perUse: perUse}
	if run.ACP && m.shouldContinue() {
		swap.Continuation = m.continuation(s.accountLabel(ctx, from, run.Harness), s.accountLabel(ctx, to, run.Harness))
	}
	s.mu.Lock()
	if entry.killRequested {
		s.mu.Unlock()
		return nil, none, nil, errors.New("the session is being killed")
	}
	entry.accountSwap = swap
	err = s.writeSidecar(entry.sidecar())
	if err != nil {
		entry.accountSwap = nil
	}
	s.mu.Unlock()
	if err != nil {
		return nil, none, nil, fmt.Errorf("persist the move: %w", err)
	}
	return run, to, excluded, nil
}

func (s *Scheduler) selectFallbackMove(ctx context.Context, run *domain.Run, from domain.Account, measured fallback.Measured) (domain.Account, error, error) {
	home, workspaces := run.HomeMember(), runWorkspaces(run)
	mode := run.Mode
	if run.ACP {
		mode = domain.LaunchACP
	}
	var off domain.ChildChoicesOff
	if run.ParentRunID != "" && !run.Detached {
		settings, settingsErr := s.cfg.Store.ChildSettings(ctx, run.MemberID)
		if settingsErr != nil {
			return domain.Account{}, nil, fmt.Errorf("read the owner's subsession agents: %w", settingsErr)
		}
		off = settings.Off
	}
	payer := sync.OnceValues(func() (string, error) { return s.LoginPayer(ctx, run.WorkspaceID, home, run.Harness, mode) })
	to, excluded := fallback.Select(ctx, s.cfg.Store, measured, run.MemberID, from, run.Harness, workspaces, run.Fallback, func(ctx context.Context, account domain.Account) (bool, error) {
		if off.Covers(run.Harness, account.Member) {
			return false, nil
		}
		if account.Login.Added() {
			// As at launch: a variable would pay instead of the login.
			if paidBy, payerErr := payer(); payerErr != nil || paidBy != "" {
				return false, payerErr
			}
		}
		if account.Login.Added() && run.Permission == domain.PermissionIsolated {
			if s.cfg.Logins == nil {
				return false, nil
			}
			identity, idErr := s.cfg.Logins.Identity(account.Member, run.Harness, account.Login)
			if idErr != nil || identity.Kind == memberhome.LoginConsole {
				return false, idErr
			}
		}
		if home != run.MemberID {
			if _, authErr := fallback.ResolveLaunchAccountIn(ctx, s.cfg.Store, home, string(account.Member), workspaces); authErr != nil {
				if errors.Is(authErr, permissions.ErrDenied) || errors.Is(authErr, store.ErrNotFound) {
					return false, nil
				}
				return false, authErr
			}
		}
		// FallbackLaunchable does not look for home's own login; a read quota
		// implies one, an Unknown one does not. A workspace variable the agent
		// signs in with in this mode counts as one.
		if account == domain.AccountOf(home) && measured[account] == fallback.Unknown && s.cfg.Homes != nil {
			profile, _, profileErr := s.launchProfile(ctx, home, account.Member, run.Harness)
			if profileErr != nil {
				return false, profileErr
			}
			// The replacement mounts home's whole home, so a login counts even
			// where accountLogins would refuse to share it.
			paths, pathsErr := profile.LoginPaths()
			if pathsErr != nil {
				return false, fmt.Errorf("scheduler: %w", pathsErr)
			}
			signedIn, loginErr := s.cfg.Homes.LoginFound(account.Member, paths)
			if loginErr != nil {
				return false, loginErr
			}
			if !signedIn {
				// One the server cannot read is not counted; a workspace
				// variable may still sign the agent in.
				own, ownErr := s.cfg.Homes.OwnerLogin(account.Member, run.Harness)
				if ownErr != nil {
					slog.Warn("scheduler: cannot read the login the agent keeps outside its login file", "agent", run.Harness, "account", account, "error", ownErr)
				}
				signedIn = own != nil
			}
			if !signedIn {
				if byEnv, envErr := s.environmentSignsIn(ctx, run.WorkspaceID, run.Harness, profile, mode); envErr != nil || !byEnv {
					return false, envErr
				}
			}
		}
		return s.FallbackLaunchable(ctx, home, from.Member, account, run.Harness, mode, run.Permission)
	})
	return to, excluded, nil
}

// commitMove records the run on to once its old container is gone, under
// the authorization mutex, as a launch is admitted: the run's owner and home
// member are admitted again and to must still be shared with both, so a
// handoff, revocation or kill since chooseMove fails the move rather than
// record an account the run never ran on. to need not still be automatic:
// that switch governs the next choice, not a move that chose it.
func (s *Scheduler) commitMove(ctx context.Context, entry *supervised, f *UsageFallback, m accountMove, run *domain.Run, to domain.Account) (int, error) {
	f.AuthorizationMu.Lock()
	defer f.AuthorizationMu.Unlock()
	current, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return 0, fmt.Errorf("load the session: %w", err)
	}
	if current.MemberID != run.MemberID {
		return 0, errors.New("the session was handed off meanwhile")
	}
	workspaces := runWorkspaces(current)
	for _, member := range slices.Compact([]domain.MemberID{run.HomeMember(), run.MemberID}) {
		if launchErr := s.mayLaunch(ctx, member, workspaces); launchErr != nil {
			return 0, launchErr
		}
		if authErr := fallback.ResolveLoginShared(ctx, s.cfg.Store, member, to, run.Harness, workspaces); authErr != nil {
			return 0, authErr
		}
	}
	s.mu.Lock()
	killed := entry.killRequested
	perUse := entry.accountSwap != nil && entry.accountSwap.perUse
	s.mu.Unlock()
	if killed {
		return 0, errors.New("the session is being killed")
	}
	seq, err := s.cfg.Store.SetRunAccount(ctx, run.ID, to, perUse, m.segment(), time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("record the session's account: %w", err)
	}
	return seq, nil
}

// replaceContainer removes the run's container, records the run on to, and
// starts the replacement on to's login. A failure leaves no replacement.
// reported, when set, goes to an Enhanced session's item log only.
func (s *Scheduler) replaceContainer(ctx context.Context, entry *supervised, f *UsageFallback, m accountMove, run *domain.Run, from, to domain.Account, session, reported string) (usageOutcome, string) {
	fromName, toName := s.accountLabel(ctx, from, run.Harness), s.accountLabel(ctx, to, run.Harness)
	failure := func(err error) string {
		return fmt.Sprintf("%scontinuing on %s's account failed: %v", m.stopped(fromName), toName, err)
	}
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	failed := func(err error) (usageOutcome, string) {
		s.mu.Lock()
		entry.replacing = false
		s.mu.Unlock()
		if s.superCtx.Err() != nil {
			// Recovery settles the move from its marker, which stays.
			return usageShutdown, ""
		}
		s.mu.Lock()
		entry.accountSwap = nil
		if entry.containerID != cid && !entry.destroyPending {
			// startRunContainer destroyed the replacement it created. The
			// old container stays the run's until it is confirmed gone, so
			// finalize keeps ownership of one that may still run.
			entry.containerID = ""
		}
		if werr := s.writeSidecar(entry.sidecar()); werr != nil {
			slog.Warn("scheduler: persist the failed account move", "run", run.ID, "error", werr)
		}
		s.mu.Unlock()
		if run.ACP {
			s.acp.switchNotice(run.ID, "error", "Continuing on "+toName+"'s account failed", err.Error())
		}
		return usageFailed, failure(err)
	}

	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return failed(err)
	}
	home, err := s.cfg.Store.GetMember(ctx, run.HomeMember())
	if err != nil {
		return failed(err)
	}
	next := *run
	next.AccountMemberID, next.AccountLogin = to.Member, to.Login
	// A start refused here leaves the session where it is, in its sandbox,
	// whose home overlay is mounted: the start decides again once it is gone.
	wasConfined := s.sandboxConfined(run.ID)
	if _, err = s.confine(ctx, &next, ws, home); err != nil {
		s.mu.Lock()
		entry.replacing, entry.accountSwap = false, nil
		if werr := s.writeSidecar(entry.sidecar()); werr != nil {
			slog.Warn("scheduler: persist the refused account move", "run", run.ID, "error", werr)
		}
		s.mu.Unlock()
		if held, ok := errors.AsType[*carry.HeldError](err); ok {
			return usageNoFallback, m.cannotCarry(fromName, held.Reason, held.Detail)
		}
		return usageNoFallback, m.cannotContinue(fromName, err.Error())
	}

	// The container's name and creation key are the run's, and its login is
	// mounted at creation, so the old container goes before the new exists.
	if stopErr := s.entryDriver(entry).Stop(ctx, run.ID); stopErr != nil {
		slog.Warn("scheduler: stop the exhausted agent", "run", run.ID, "error", stopErr)
	}
	s.cfg.PTY.StopSessionsWithPrefix(ctx, string(ptyhost.RunShellSession(run.ID, "")))
	if derr := s.destroyDevelopmentContainer(ctx, run.ID, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
		return failed(fmt.Errorf("remove the sandbox on %s's account: %w", fromName, derr))
	}
	s.mu.Lock()
	entry.containerID = ""
	entry.agentExec, entry.agentKeeper = nil, nil
	if entry.userReservation != nil {
		delete(s.credentialUsers, entry.userReservation)
		entry.userReservation = nil
	}
	entry.runUser = ""
	// The exit, usage limit and input requests were the old container's; the
	// sidecar that names the new one must not carry them, nor the run its
	// agent's failure.
	entry.exitObserved, entry.exitCode, entry.failReason, entry.usageLimit = false, 0, "", ""
	entry.inputPublishPending = entry.inputPublishPending || len(entry.pendingInputs) != 0
	entry.pendingInputs = nil
	dropSudoLocked(entry, "the session moved to another account's sandbox, so this command's request was withdrawn")
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist the removed container", "run", run.ID, "error", werr)
	}
	if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
		slog.Warn("scheduler: publish the removed agent's input", "run", run.ID, "error", perr)
	}
	s.mu.Unlock()
	seq, err := s.commitMove(ctx, entry, f, m, run, to)
	if err != nil {
		return failed(err)
	}
	billed, perUse := s.billedPerUse(ctx, run.HomeMember(), to, run.Harness)
	if run.ACP {
		description := m.because(fromName) + "."
		if reported != "" {
			description += " The agent reported: " + reported
		}
		if perUse {
			description += " " + billed
		}
		s.acp.switchNotice(run.ID, "info", "Continued on "+toName+"'s account", description)
	}

	profile, _, err := s.launchProfile(ctx, home.ID, to.Member, run.Harness)
	if err != nil {
		return failed(err)
	}
	var argv []string
	switch {
	case run.ACP:
	case run.Mode == domain.LaunchTUI:
		argv = profile.ResumeCommand(session, "", run.Model, run.Effort)
		if m.shouldContinue() {
			argv = append(argv, m.continuation(fromName, toName))
		}
	default:
		argv = profile.HeadlessResumeCommand(session, m.continuation(fromName, toName), run.Model, run.Effort)
	}
	// As at launch: the replacement authors commits as home is now, and the
	// co-author list written for it leaves that address out.
	s.mu.Lock()
	entry.gitAuthorEmail = home.GitIdentity().Email
	s.mu.Unlock()
	// A Standard agent's command gives the pack of the owner read under
	// the hold, which the move only tries.
	var move *standardOpen
	if !run.ACP {
		if move, err = s.openStandard(ctx, &next, profile); err != nil {
			return failed(err)
		}
		next.MemberID = move.run.MemberID
	}
	if err = s.decideStart(ctx, entry, &next, ws, home); err != nil {
		s.finishStandard(ctx, entry, move, err)
		if _, held := errors.AsType[*carry.HeldError](err); held && s.moveRefused(ctx, entry, run, from, err) {
			return usageContinued, ""
		}
		return failed(err)
	}
	carried := wasConfined
	if !carried {
		carried, err = s.checkoutCarried(ctx, run.ID)
	}
	if err == nil {
		var origins map[domain.WorkspaceID]string
		var resetAfter string
		if origins, err = s.checkoutOrigins(ctx, &next, ws); err == nil {
			resetAfter, err = s.checkoutResetAfter(ctx, run.ID)
		}
		if err == nil {
			err = s.cfg.Git.ReoriginRunCheckout(ctx, &next, origins, carried, resetAfter)
		}
	}
	if err != nil {
		s.finishStandard(ctx, entry, move, err)
		return failed(err)
	}
	_, err = s.startSandbox(ctx, entry, &next, home, profile, argv, move, func() (*EnvironmentPlan, error) {
		plan, planErr := s.runPlan(ctx, entry, &next, ws, home, profile)
		if planErr != nil {
			return nil, planErr
		}
		s.mu.Lock()
		plan.OwnEgress = entry.egress
		plan.Egress = plan.OwnEgress || plan.Confined
		s.mu.Unlock()
		return plan, nil
	})
	started := err
	if err == nil && move.carried() && run.Mode == domain.LaunchTUI {
		s.mu.Lock()
		moved := entry.containerID
		s.mu.Unlock()
		started = s.harnessStarted(ctx, moved, tuiSettle)
	}
	s.finishStandard(ctx, entry, move, started)
	if err != nil {
		return failed(err)
	}

	s.mu.Lock()
	swap := entry.accountSwap
	if !run.ACP || (swap != nil && swap.Continuation == "") {
		entry.accountSwap, swap = nil, nil
	}
	entry.finalizing, entry.moving, entry.moveFrom, entry.replacing = false, false, "", false
	entry.waitStarted, entry.waitYielded, entry.exitYielded = false, false, false
	again := entry.usageLimit
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist the account move", "run", run.ID, "error", werr)
	}
	// The row may still need a member for a request of the old container.
	if rerr := s.refreshActivityLocked(ctx, entry); rerr != nil {
		slog.Warn("scheduler: refresh the moved session's activity", "run", run.ID, "error", rerr)
	}
	// A reader that read the run during the claim held its needs back, and
	// cleared them; an unchanged row writes nothing to have it read again.
	entry.inputPublishPending = true
	if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
		slog.Warn("scheduler: publish the moved session's needs", "run", run.ID, "error", perr)
	}
	killed, cid := entry.killRequested, entry.containerID
	s.mu.Unlock()
	s.publishAccount(ctx, run.ID, from)
	s.startSupervision(entry)
	if run.Mode == domain.LaunchTUI {
		// The new container runs the agent, or the shell it left.
		if _, err := s.syncTerminalNow(ctx, entry); err != nil {
			slog.Warn("scheduler: read the moved session's terminal", "run", run.ID, "error", err)
		}
	}
	if err := s.reopenDevelopment(ctx, run.ID); err != nil {
		slog.Warn("scheduler: reopen the run's terminals", "run", run.ID, "error", err)
	}
	if killed {
		if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			slog.Warn("scheduler: stop the killed run's new container", "run", run.ID, "error", err)
		}
	}
	s.unpark(run.ID)
	if run.ACP {
		if err := s.acp.openError(run.ID); err != nil {
			if s.superCtx.Err() != nil {
				return usageShutdown, ""
			}
			s.clearAccountSwap(entry, swap)
			s.leaveIfRevoked(ctx, entry, &next)
			return usageNoFallback, fmt.Sprintf("%sthe session is on %s's account and its conversation could not be restored: %v", m.stopped(fromName), toName, err)
		}
	}
	if perUse && !run.ACP {
		s.annotateRun(ctx, run.ID, billed)
	}
	if f.Note != nil {
		body := fmt.Sprintf("Continued on %s's account because %s.", toName, m.because(fromName))
		if perUse {
			body += " " + billed
		}
		if err := f.Note(ctx, run, body, fmt.Sprintf("%s:account:%d", run.ID, seq)); err != nil {
			slog.Warn("scheduler: post the account move to the room", "run", run.ID, "error", err)
		}
	}
	switch {
	// An Enhanced session with no conversation to continue was given its
	// task instead, which cleared the marker.
	case again == "" && run.ACP && swap != nil:
		s.acp.sendContinuation(entry, swap)
	case again == "":
	case run.ACP:
		// The follow-up move supersedes the continuation this one owed.
		s.clearAccountSwap(entry, swap)
		s.goHandle(usageLimitWork, entry.runID, "usage limit", func() {
			s.acp.usageLimit(entry, s.acp.current(entry.runID), run.Mode == domain.LaunchHeadless, acphost.TurnState{Reason: "error", Failed: errors.New(again)}, again)
		})
	case run.Mode == domain.LaunchTUI:
		s.goHandle(usageLimitWork, entry.runID, "usage limit", func() { s.continueStandard(entry, again) })
	}
	// A follow-up move may give up and keep the container, so the share is
	// checked whether or not one is pending; whichever claims the run first
	// moves it.
	s.leaveIfRevoked(ctx, entry, &next)
	return usageContinued, ""
}

// clearAccountSwap drops swap once nothing of the move is left to do, unless
// a later move has replaced it.
func (s *Scheduler) clearAccountSwap(entry *supervised, swap *accountSwap) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.accountSwap != swap {
		return
	}
	entry.accountSwap = nil
	if s.runs[entry.runID] != entry {
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: clear the account move", "run", entry.runID, "error", err)
	}
}

func (s *Scheduler) publishAccount(ctx context.Context, id domain.RunID, from domain.Account) {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		slog.Warn("scheduler: publish the run's account", "run", id, "error", err)
		return
	}
	payload := events.RunAccountPayload{
		Account: run.AccountMember(), Previous: from.Member, Requested: run.RequestedAccountMemberID,
		Login: run.AccountLogin, PreviousLogin: from.Login,
	}
	payload.PerUse = run.AccountLoginPerUse
	if l, ok := s.loginRow(ctx, run.Account(), run.Harness); ok && run.AccountLogin.Added() {
		payload.LoginName = l.Name
	}
	if l, ok := s.loginRow(ctx, from, run.Harness); ok && from.Login.Added() {
		payload.PreviousLoginName = l.Name
	}
	s.publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: id, Payload: payload})
}

func (s *Scheduler) memberName(ctx context.Context, id domain.MemberID) string {
	if m, err := s.cfg.Store.GetMember(ctx, id); err == nil && m.DisplayName != "" {
		return m.DisplayName
	}
	return string(id)
}

func (s *Scheduler) dropAccountSwap(run domain.RunID, sc *sidecar) {
	sc.AccountSwap = nil
	if err := s.writeSidecar(*sc); err != nil {
		slog.Warn("scheduler: clear an interrupted account move", "run", run, "error", err)
	}
}
