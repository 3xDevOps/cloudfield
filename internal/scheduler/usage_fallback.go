package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/adapter"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// SubscriptionServices provides usage reporting and manual login switches.
type SubscriptionServices struct {
	Usage fallback.QuotaReader
	// AuthorizationMu serializes admission and manual subscription changes.
	AuthorizationMu *ctxlock.Mutex
	// Note posts a system note to the run's room; key makes it idempotent.
	Note func(ctx context.Context, run *domain.Run, body, key string) error
}

// UseSubscriptionServices attaches the seams built after the scheduler.
func (s *Scheduler) UseSubscriptionServices(f SubscriptionServices) {
	s.mu.Lock()
	s.subscriptions = &f
	s.mu.Unlock()
}

func (s *Scheduler) subscriptionServices() *SubscriptionServices {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subscriptions
}

// The dashboard recognizes the usage-limit prefix on parked sessions.
const usageLimitReason = domain.UsageLimitReasonPrefix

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
	// it would have without this signal.
	usageRefused usageOutcome = iota
	// usageSkipped: another move holds the run, or the usage limit that
	// triggered this one was already acted on; nothing is reported.
	usageSkipped
	// usageStopped: the run stays on its current login.
	usageStopped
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

// Claim the report while recording model usage so a concurrent manual
// switch cannot attribute the signal to the replacement login.
func (s *Scheduler) recordLiveLimit(entry *supervised, terminal bool, message string) (usageOutcome, string) {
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
	reason := s.limitReason(ctx, entry)
	if finalized, _ := s.releaseMoveClaim(entry); finalized {
		return usageEnded, ""
	}
	// A revoke recheck that claimed the run during the release's probe
	// would refuse the stop; it follows the limit once it lets go.
	s.mu.Lock()
	reclaimed := entry.moving
	if reclaimed && entry.usageLimit == message && entry.usageHeld == nil {
		entry.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
	}
	s.mu.Unlock()
	if reclaimed {
		return usageSkipped, ""
	}
	// The claim may have kept an earlier move from sending its continuation.
	if swap := s.acp.owedContinuation(entry); swap != nil {
		s.goMove(func() { s.acp.sendContinuation(entry, swap) })
	}
	return usageStopped, reason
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
		entry.rechecking = false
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

func (s *Scheduler) recordExitLimit(entry *supervised, code int) {
	s.mu.Lock()
	candidate := code != 0 && entry.launchMode == domain.LaunchHeadless && !entry.acp &&
		!entry.killRequested && entry.reported == "" && entry.failReason == ""
	s.mu.Unlock()
	if !candidate {
		s.clearUsageLimit(entry)
		return
	}
	if !s.awaitUsageLimit(entry) {
		return
	}
	s.mu.Lock()
	movable := s.usageMovableLocked(entry, false)
	s.mu.Unlock()
	if !movable {
		s.clearUsageLimit(entry)
		return
	}
	reason := s.limitReason(s.superCtx, entry)
	s.clearUsageLimit(entry)
	s.mu.Lock()
	entry.failReason = reason
	s.mu.Unlock()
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

// UsageLimited reports whether the last turn stopped at its login's limit.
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
	live := entry != nil && entry.launchMode == domain.LaunchHeadless && !entry.acp && (!entry.moving || entry.rechecking) &&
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

// Persist the signal until it is reported, including across restarts.
func (s *Scheduler) setUsageLimitLocked(entry *supervised, message string) {
	entry.usageLimit = message
	if s.runs[entry.runID] != entry {
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist the usage limit", "run", entry.runID, "error", err)
	}
}

// Apply a Standard session limit after its hook returns.
func (s *Scheduler) reportStandardLimit(entry *supervised, message string) {
	outcome, stopped := s.recordLiveLimit(entry, true, message)
	switch outcome {
	case usageSkipped:
		return
	}
	if outcome == usageEnded {
		s.clearUsageLimit(entry)
		return
	}
	s.applyStandardLimit(entry, message, stopped)
}

func (s *Scheduler) applyStandardLimit(entry *supervised, message, stopped string) {
	report := agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
	if stopped != "" {
		report.Reason = stopped
	}
	// A new turn can arrive during the exit probe. Check the mark and
	// transfer it to a new claim under the same lock as the idle report.
	current := func(e *supervised) bool {
		if e != entry || e.usageLimit != message {
			return false
		}
		if e.moving {
			if e.usageHeld == nil && !e.replacing {
				e.usageHeld = &agentstatus.Report{State: agentstatus.Idle, Reason: message, UsageLimit: true}
			}
			return false
		}
		s.setUsageLimitLocked(e, "")
		return true
	}
	if _, err := s.applyAgentReportIf(context.Background(), entry.runID, report, current); err != nil {
		slog.Warn("scheduler: report the exhausted account", "run", entry.runID, "error", err)
	}
}

// Report a limit held back by a restart or an in-flight switch.
func (s *Scheduler) resumeUsageReport(entry *supervised) {
	s.mu.Lock()
	message, mode, acp := entry.usageLimit, entry.launchMode, entry.acp
	s.mu.Unlock()
	if message == "" {
		return
	}
	s.goMove(func() {
		select {
		case <-s.recoveryReady:
		case <-s.superCtx.Done():
			return
		}
		switch {
		case acp:
			s.acp.usageLimit(entry, s.acp.current(entry.runID), mode == domain.LaunchHeadless, acphost.TurnState{Reason: "error", Failed: errors.New(message)}, message)
		case mode == domain.LaunchTUI:
			s.reportStandardLimit(entry, message)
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

// Process the limit asynchronously so the hook can return immediately.
func (s *Scheduler) handleTerminalLimit(ctx context.Context, run domain.RunID, report agentstatus.Report, current func(*supervised) bool) (bool, error) {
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
	s.goMove(func() { s.reportStandardLimit(entry, report.Reason) })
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

// moveAccount replaces the sandbox only for an explicit owner request.
func (s *Scheduler) moveAccount(ctx context.Context, entry *supervised, m accountMove) (usageOutcome, string) {
	outcome, reason := s.tryMove(ctx, entry, m)
	if outcome != usageContinued && s.superCtx.Err() != nil {
		return usageShutdown, ""
	}
	return outcome, reason
}

func (s *Scheduler) tryMove(ctx context.Context, entry *supervised, m accountMove) (usageOutcome, string) {
	stop := func(cause string) (usageOutcome, string) {
		return usageStopped, "Switch subscription: " + cause
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return stop("load the session: " + err.Error())
	}
	from := run.Account()
	f := s.subscriptionServices()
	if f == nil {
		return stop("subscription switching is not configured on this server")
	}
	s.mu.Lock()
	shared := entry.sharedVMRefusalLocked("change account")
	s.mu.Unlock()
	if shared != "" {
		return stop(shared)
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
	if !run.ACP && len(profile.ResumeArgs) == 0 {
		return stop(profile.Name + " cannot resume its conversation in this mode")
	}
	if !domain.ValidAgentSessionID(session) {
		return stop("the agent has not reported a conversation to resume")
	}
	release, err := s.reserveCapacity(ctx)
	if err != nil {
		return stop(err.Error())
	}
	defer release()
	run, err = s.chooseMove(ctx, entry, f, m, run.ID, from)
	if err != nil {
		return stop(err.Error())
	}
	return s.replaceContainer(ctx, entry, f, m, run, from, m.target, session)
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

// Recheck the owner and target login under the admission mutex before
// removing the current sandbox. commitMove rechecks both after removal.
func (s *Scheduler) chooseMove(ctx context.Context, entry *supervised, f *SubscriptionServices, m accountMove, id domain.RunID, from domain.Account) (*domain.Run, error) {
	f.AuthorizationMu.Lock()
	defer f.AuthorizationMu.Unlock()
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load the session: %w", err)
	}
	if run.Account() != from {
		return nil, fmt.Errorf("the session moved to %s's account meanwhile", s.memberName(ctx, run.AccountMember()))
	}
	if run.MemberID != m.actor {
		return nil, errors.New("the session was handed off meanwhile")
	}
	home := run.HomeMember()
	workspaces := runWorkspaces(run)
	for _, member := range slices.Compact([]domain.MemberID{home, run.MemberID}) {
		if launchErr := s.mayLaunch(ctx, member, workspaces); launchErr != nil {
			return nil, launchErr
		}
	}
	to := m.target
	if to == from {
		return nil, errors.New("the session is already on that subscription")
	}
	if err = s.checkSubscription(ctx, run, to); err != nil {
		return nil, err
	}
	perUse, err := s.LoginPerUse(ctx, home, to, run.Harness)
	if err != nil {
		return nil, err
	}
	swap := &accountSwap{From: from.Member, FromLogin: from.Login, To: to.Member, ToLogin: to.Login, perUse: perUse}
	if run.ACP && m.midTurn {
		swap.Continuation = m.continuation(s.accountLabel(ctx, to, run.Harness))
	}
	s.mu.Lock()
	if entry.killRequested {
		s.mu.Unlock()
		return nil, errors.New("the session is being killed")
	}
	if shared := entry.sharedVMRefusalLocked("change account"); shared != "" {
		s.mu.Unlock()
		return nil, errors.New(shared)
	}
	entry.accountSwap = swap
	err = s.writeSidecar(entry.sidecar())
	if err != nil {
		entry.accountSwap = nil
	}
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("persist the move: %w", err)
	}
	return run, nil
}

func (s *Scheduler) commitMove(ctx context.Context, entry *supervised, f *SubscriptionServices, run *domain.Run, to domain.Account) (int, error) {
	f.AuthorizationMu.Lock()
	defer f.AuthorizationMu.Unlock()
	current, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return 0, fmt.Errorf("load the session: %w", err)
	}
	if current.MemberID != run.MemberID {
		return 0, errors.New("the session was handed off meanwhile")
	}
	if err = s.mayLaunch(ctx, current.MemberID, runWorkspaces(current)); err != nil {
		return 0, err
	}
	if err = s.checkSubscriptionLogin(ctx, current, to); err != nil {
		return 0, err
	}
	s.mu.Lock()
	killed := entry.killRequested
	perUse := entry.accountSwap != nil && entry.accountSwap.perUse
	s.mu.Unlock()
	if killed {
		return 0, errors.New("the session is being killed")
	}
	seq, err := s.cfg.Store.SetRunAccount(ctx, run.ID, to, perUse, store.RunAccountManualReason, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("record the session's account: %w", err)
	}
	return seq, nil
}

// replaceContainer removes the run's container, records the run on to, and
// starts the replacement on to's login. A failure leaves no replacement.
func (s *Scheduler) replaceContainer(ctx context.Context, entry *supervised, f *SubscriptionServices, m accountMove, run *domain.Run, from, to domain.Account, session string) (usageOutcome, string) {
	fromName, toName := s.accountLabel(ctx, from, run.Harness), s.accountLabel(ctx, to, run.Harness)
	failure := func(err error) string {
		return fmt.Sprintf("Switch subscription: continuing on %s's account failed: %v", toName, err)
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
			return usageStopped, "Switch subscription: The session can only run as a carried session, and it cannot right now: " + held.Reason.Words() + "." + carry.DetailLine(held.Detail)
		}
		return usageStopped, "Switch subscription: " + err.Error()
	}

	// The container's name and creation key are the run's, and its login is
	// mounted at creation, so the old container goes before the new exists.
	if stopErr := s.entryDriver(entry).Stop(ctx, run.ID); stopErr != nil {
		slog.Warn("scheduler: stop the previous agent", "run", run.ID, "error", stopErr)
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
	seq, err := s.commitMove(ctx, entry, f, run, to)
	if err != nil {
		return failed(err)
	}
	refusalsEnded := s.endRefusals(entry)
	billed, perUse := s.billedPerUse(ctx, run.HomeMember(), to, run.Harness)
	if run.ACP {
		description := "The session owner switched subscriptions."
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
	if !run.ACP {
		argv = profile.ResumeCommand(session, "", run.Model, run.Effort)
		if m.midTurn {
			argv = append(argv, m.continuation(toName))
		}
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
	if refusalsEnded {
		s.showRefusalsOver(entry)
	}
	if run.ACP {
		if err := s.acp.openError(run.ID); err != nil {
			if s.superCtx.Err() != nil {
				return usageShutdown, ""
			}
			s.clearAccountSwap(entry, swap)
			s.leaveIfRevoked(ctx, entry, &next)
			return usageStopped, fmt.Sprintf("Switch subscription: the session is on %s's account and its conversation could not be restored: %v", toName, err)
		}
	}
	if perUse && !run.ACP {
		s.annotateRun(ctx, run.ID, billed)
	}
	if f.Note != nil {
		body := fmt.Sprintf("Continued on %s's account because the session owner switched subscriptions.", toName)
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
		// A limit supersedes the continuation this switch owed.
		s.clearAccountSwap(entry, swap)
		s.goMove(func() {
			s.acp.usageLimit(entry, s.acp.current(entry.runID), run.Mode == domain.LaunchHeadless, acphost.TurnState{Reason: "error", Failed: errors.New(again)}, again)
		})
	case run.Mode == domain.LaunchTUI:
		s.goMove(func() { s.reportStandardLimit(entry, again) })
	}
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
