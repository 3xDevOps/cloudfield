package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// The dashboard matches these reason prefixes (web/src/lib/needs-you.ts).
const (
	acpFailedReason     = "enhanced session failed: "
	acpEndedReason      = "enhanced session ended: "
	acpTurnFailedReason = "enhanced turn failed: "
)

// Idle reasons of an interactive enhanced turn that did not end normally.
const (
	acpCancelledReason   = agentstatus.ReasonCancelled
	acpInterruptedReason = domain.InterruptedReason
	acpStoppedReason     = domain.StoppedShortReasonPrefix
)

func backgroundWork(report agentstatus.Report) bool {
	return report.State == agentstatus.Working && strings.HasPrefix(report.Reason, agentstatus.ReasonBackground)
}

// heldStallFactor stretches the stall threshold while background tasks the
// run waits for are live: a task reports its tool uses, not the work between
// them.
const heldStallFactor = 3

// heldByTasks reports whether background tasks the run waits for are live.
func heldByTasks(report agentstatus.Report) bool {
	return backgroundWork(report) && report.Reason != agentstatus.ReasonBackground
}

func (d *acpDriver) turnState(entry *supervised, r *acpRun, oneShot bool, st acphost.TurnState) {
	// The first state after a sign-in restart shows the refusal, unless a
	// turn started meanwhile.
	d.s.mu.Lock()
	refused := entry.authRefused
	entry.authRefused = nil
	refusedStop := entry.refusedStop()
	// Before askReport holds the turn's end: the reminder's fallback shows
	// the warning too. A new session's first state carries no warning,
	// though no turn started: only a turn start clears it.
	if st.Warning != "" || st.Working && (st.Reason != "background" || st.Autonomous) {
		entry.warning = st.Warning
	}
	d.s.mu.Unlock()
	switch {
	case st.Working || st.Failed != nil:
	case refused != nil:
		st.Reason, st.Failed = "error", refused
	case acp.StopReason(st.Reason) == acp.StopReasonEndTurn:
		ctx, cancel := context.WithTimeout(context.Background(), acpLoginTimeout)
		d.s.turnWorked(ctx, entry.runID)
		cancel()
	}
	// A child run's ended turn hands its last message to its parent, but for
	// one its provider keeps refusing, of which the parent has a notice.
	forward, message := false, ""
	switch stop := acp.StopReason(st.Reason); stop {
	case acp.StopReasonEndTurn, acp.StopReasonMaxTokens, acp.StopReasonMaxTurnRequests, acp.StopReasonRefusal, "error":
		if refusedStop && stop == acp.StopReasonRefusal {
			break
		}
		if sess := d.session(entry.runID); sess != nil && d.s.hasParent(entry.runID) {
			forward, message = true, acphost.LastMessage(sess.Log())
		}
	}
	if !oneShot && !st.Working {
		held, asked := d.askReport(entry, st, forward, message)
		if held {
			return
		}
		if asked != nil {
			forward, message = asked.forward, asked.message
		}
	}
	if forward {
		d.s.TurnEnded(entry.runID, message)
	}
	if oneShot && !st.Working {
		// An interrupted session is ended by its connection's end or
		// resumed by startOneShot.
		if st.Reason != "" && st.Reason != "interrupted" {
			d.endOneShot(entry, r, st.Reason == "end_turn", turnEndReport(st.Reason))
		}
		return
	}
	d.s.mu.Lock()
	entry.betweenTurns = st.Working && st.Reason == "background" && !st.Autonomous
	refusals := ""
	if entry.refusedStop() {
		refusals = entry.refusedReason()
	}
	d.s.mu.Unlock()
	report := agentstatus.Report{State: agentstatus.Working}
	switch {
	// Background tasks run on, but no turn does and mail starts none.
	case refusals != "" && st.Working && st.Reason == "background" && !st.Autonomous:
		report = agentstatus.Report{State: agentstatus.Idle, Reason: refusals}
	case st.Working && st.Reason == "background":
		report.Reason, report.Tools = agentstatus.BackgroundReason(st.Tasks), st.Tasks > 0 && st.Agents == 0
		if st.Autonomous {
			report.StartedAt = st.TurnStartedAt
		}
	case st.Working:
		report.TurnStart, report.StartedAt = true, st.TurnStartedAt
	case st.Failed != nil:
		// Not a turn end: a waiting outcome report must not finish the run
		// on a turn that failed.
		report = agentstatus.Report{State: agentstatus.Idle, Reason: acpTurnFailedReason + st.Failed.Error()}
	case refusals != "":
		report = agentstatus.Report{State: agentstatus.Idle, Reason: refusals}
	default:
		report = agentstatus.Report{State: agentstatus.Idle, Reason: acpIdleReason(st.Reason)}
	}
	d.report(entry.runID, report)
	if report.Reason == refusals {
		// A change that ended the refusals before this report found nothing
		// to replace.
		d.reportIf(entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, func(e *supervised) bool {
			return e == entry && !e.refusedStop() && e.agentReport.State == agentstatus.Idle && e.agentReport.Reason == refusals
		})
	}
	// Between turns a mail prompt can start one; PromptIdle refuses while a
	// follow-up is owed, and the follow-up's end wakes again.
	if !st.Working || (st.Reason == "background" && !st.Autonomous) {
		d.wakeIdle(entry.runID)
	}
}

// usageLimit handles a turn that failed on the account's usage limit: the
// run continues on another account, or stops with the reason why not.
func (d *acpDriver) usageLimit(entry *supervised, r *acpRun, oneShot bool, st acphost.TurnState, message string) {
	outcome, stopped := d.s.continueLiveRun(entry, false, message)
	switch outcome {
	case usageContinued, usageShutdown, usageSkipped:
		return
	}
	d.s.clearUsageLimit(entry)
	switch outcome {
	case usageRefused:
		d.turnState(entry, r, oneShot, st)
	case usageNoFallback:
		report := agentstatus.Report{State: agentstatus.Idle, Reason: stopped, UsageLimit: true}
		if !oneShot {
			d.report(entry.runID, report)
			return
		}
		d.s.mu.Lock()
		entry.failReason = stopped
		d.s.mu.Unlock()
		// A move that replaced the container took r off the run; the agent
		// it opened, or the failed open it recorded, is the one to end.
		d.endOneShot(entry, d.current(entry.runID), false, report)
	}
}

// startOneShot sends prompt, the task with the run instructions it needs.
func (d *acpDriver) startOneShot(ctx context.Context, entry *supervised, r *acpRun, sess *acphost.Session, fresh bool, prompt []acp.ContentBlock) {
	if !fresh {
		last := acphost.LastItem(sess.Log(), acphost.KindTurnEnd)
		reset := acphost.LastItem(sess.Log(), acphost.KindReset).Seq > last.Seq
		switch {
		case acphost.Interrupted(sess.Log()):
			prompt = []acp.ContentBlock{acp.TextBlock(oneShotResume)}
		case last.StopReason == "", last.StopReason == "interrupted" && reset:
		default:
			d.endOneShot(entry, r, last.StopReason == "end_turn", turnEndReport(last.StopReason))
			return
		}
	}
	// The turn's own end reports a usage limit and a refused sign-in.
	// A prompt lost with its worker ends nothing: the agent may have it, and
	// the open that follows finds out.
	if _, err := sess.Prompt(ctx, prompt, false, nil); err != nil && !usageLimited(err) && !acphost.AuthRequired(err) && !sess.WaitLost(ctx) {
		d.endOneShot(entry, r, false, agentstatus.Report{State: agentstatus.Idle, Reason: "send the task to the agent: " + err.Error()})
	}
}

// acpIdleReason is an interactive run's reason for a turn that ended with
// stop; a restored session with no interrupted turn reports none.
func acpIdleReason(stop string) string {
	switch stop {
	case "", "end_turn":
		return agentstatus.ReasonIdle
	case "cancelled":
		return acpCancelledReason
	case "interrupted":
		return acpInterruptedReason
	}
	return acpStoppedReason + stop
}

func turnEndReport(stop string) agentstatus.Report {
	if stop == "end_turn" {
		return agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
	}
	return agentstatus.Report{State: agentstatus.Idle, Reason: "the agent's turn ended: " + stop}
}

// Only the first call for a session ends it, and its session takes no input
// from then on. r is the agent whose end this is: a turn-state callback can
// outlast the stop grace and run once a move has published another.
func (d *acpDriver) endOneShot(entry *supervised, r *acpRun, ok bool, idle agentstatus.Report) {
	d.mu.Lock()
	skip := d.closed || r == nil || r.stopping || r.ended
	live := r != nil && r.session != nil
	if !skip {
		r.ended = true
	}
	d.mu.Unlock()
	if skip {
		return
	}
	d.s.mu.Lock()
	cid := entry.containerID
	d.s.mu.Unlock()
	go func() {
		// A frozen guest cannot take the completion signal.
		defer d.s.needGuest(cid)()
		defer d.lockOp(entry.runID)()
		// A move, a stop or a sleep takes this agent off the run before it
		// touches the container, and the agent opened next, if any, ends the
		// run: a session VM's replacement has the same ID.
		d.mu.Lock()
		current := d.runs[entry.runID] == r
		d.mu.Unlock()
		if !current {
			return
		}
		// Its only turn ended: the branch takes its name while the
		// checkout is there to rename.
		d.s.nameBranchAtTurnEnd(entry)
		if live {
			if err := d.stopAdapterLocked(context.Background(), entry.runID); err != nil {
				slog.Warn("scheduler: stop the background run's ACP server", "run", entry.runID, "error", err)
			}
		}
		if !ok {
			d.s.mu.Lock()
			entry.exitDetail = idle.Reason
			d.s.mu.Unlock()
		}
		signal := syscall.SIGUSR2
		if ok {
			signal = syscall.SIGUSR1
		}
		ctx, cancel := context.WithTimeout(context.Background(), acpStopGrace+10*time.Second)
		defer cancel()
		if workers, ok := d.s.cfg.Runtime.(interface {
			WorkerSignal(runtime.ID, syscall.Signal) func(context.Context) error
		}); ok {
			if send := workers.WorkerSignal(cid, signal); send != nil {
				if err := send(ctx); err != nil {
					d.retryCompletion(entry, r, cid, send, err)
				}
				return
			}
		}
		if err := d.s.cfg.Runtime.Signal(ctx, cid, signal); err != nil {
			slog.Warn("scheduler: end the background run's container", "run", entry.runID, "signal", signal, "error", err)
		}
	}()
}

// askedTurn is the turn end a report reminder deferred: the reminder turn's
// end forwards the asked turn's last message, not its own.
type askedTurn struct {
	forward bool
	message string
	// start is the Seq of the reminder turn's start, zero until it is
	// known.
	start int64
}

// askReport prompts an agent whose turn ended without a report for one, and
// reports whether it did. Only a turn that ended on its own is asked, never
// the turn the reminder starts; that turn's end gets the asked turn back.
func (d *acpDriver) askReport(entry *supervised, st acphost.TurnState, forward bool, message string) (bool, *askedTurn) {
	d.mu.Lock()
	r := d.runs[entry.runID]
	if r == nil || r.session == nil {
		d.mu.Unlock()
		return false, nil
	}
	sess, asked := r.session, r.asked
	var start int64
	if asked != nil {
		start = asked.start
	}
	r.asked = nil
	d.mu.Unlock()
	// A queued prompt runs right after the reminder's turn with no turn end
	// of its own in between: only the reminder's turn is exempt.
	if asked != nil && (start == 0 || acphost.LastItem(sess.Log(), acphost.KindTurnStart).Seq == start) {
		return false, asked
	}
	if st.Failed != nil || acp.StopReason(st.Reason) != acp.StopReasonEndTurn {
		return false, nil
	}
	// Any later turn start, such as a member's prompt while the check runs,
	// reports its own end.
	before := acphost.LastItem(sess.Log(), acphost.KindTurnStart).Seq
	d.s.mu.Lock()
	heldTurn := entry.turnStartedAt
	d.s.mu.Unlock()
	c := d.s.coordinationSeam()
	if c == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), acpSteerTimeout)
	reminder, err := d.s.HoldTurnEnd(ctx, entry.runID, "")
	cancel()
	if err != nil {
		slog.Warn("scheduler: check the ending turn's report", "run", entry.runID, "error", err)
	}
	if reminder == "" {
		return false, nil
	}
	turn := &askedTurn{forward: forward, message: message}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return false, nil
	}
	r.asked = turn
	d.reminders.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.reminders.Done()
		ctx, cancel := context.WithTimeout(d.s.superCtx, acpSteerTimeout)
		defer cancel()
		err := c.svc.RemindReport(ctx, entry.runID, reminder)
		started := acphost.LastItem(sess.Log(), acphost.KindTurnStart).Seq
		if err == nil {
			d.mu.Lock()
			if turn.start == 0 {
				turn.start = started
			}
			// A reconnect replaced r: the reminder reached its session.
			if current := d.runs[entry.runID]; current != nil && current != r && current.asked == nil {
				current.asked = turn
			}
			d.mu.Unlock()
			return
		}
		// A turn that started, whether the reminder the agent refused or
		// another prompt, reports its own end.
		if started > before || sess.State().TurnInFlight {
			return
		}
		d.mu.Lock()
		owned := r.asked == turn
		if owned {
			r.asked = nil
		}
		current := owned && !d.closed && d.runs[entry.runID] == r && r.session == sess
		d.mu.Unlock()
		if !owned {
			return
		}
		slog.Info("scheduler: the report reminder was not sent", "run", entry.runID, "error", err)
		// The asked turn's message is forwarded even when the session went
		// away; only its idle report needs the live session.
		if turn.forward {
			d.s.TurnEnded(entry.runID, turn.message)
		}
		if !current {
			return
		}
		// Under the scheduler lock, so a member's prompt that started a turn
		// meanwhile is never reported idle.
		ended := func(e *supervised) bool { return e.turnStartedAt.Equal(heldTurn) }
		if _, err := d.s.applyAgentReportIf(context.Background(), entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, ended); err != nil {
			slog.Debug("scheduler: enhanced session report not applied", "run", entry.runID, "error", err)
		}
		d.wakeIdle(entry.runID)
	}()
	return true, nil
}
