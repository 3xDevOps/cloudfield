package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// opening is a launch's first open, or a claimed spare's task on its way to
// the agent, running after the launch returned, so the run takes prompts
// meanwhile.
type opening struct {
	// done is closed once that ended and everything held for it ran.
	done chan struct{}
	held []func()
}

func (d *acpDriver) Start(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	if err := d.s.cfg.PTY.StartSession(ctx, ptyhost.RunSession(entry.runID), att); err != nil {
		return err
	}
	if !d.continuationOwed(entry) {
		// A Background run takes no prompt, so nothing waits on its launch
		// returning early.
		if d.oneShot(entry) || !d.openBehindLaunch(ctx, entry) {
			d.connect(ctx, entry, openNew)
		}
		return nil
	}
	// The move that started this container reports a failed restore as its
	// own error, so it is recorded here rather than reported.
	if err := d.openRestored(ctx, entry, openContinue); errors.Is(err, errHandoffInProgress) {
		d.connectAfterOwnership(context.WithoutCancel(ctx), entry, openContinue)
	} else if err != nil {
		d.setRun(entry.runID, &acpRun{err: err})
		d.notice(entry.runID, "error", "Enhanced agent failed", err.Error())
	}
	return nil
}

// openBehindLaunch opens entry's first session without holding the launch,
// and reports whether it did. The launch's hold of the session's ownership
// goes with the open, so the launch returning does not let go of it.
func (d *acpDriver) openBehindLaunch(ctx context.Context, entry *supervised) bool {
	d.s.mu.Lock()
	cid := entry.containerID
	d.s.mu.Unlock()
	hold := d.s.takeLaunchHold(entry.runID)
	opened := d.behindLaunch(entry, func() {
		d.s.keepLaunchHold(entry.runID, hold)
		timed := runtime.WithParts(ctx)
		cpu := d.s.markCPU(timed, cid)
		d.connectLocked(timed, entry, openNew)
		runtime.Step(timed, "agent_start")
		runtime.LogSteps(timed, "scheduler: agent start", append([]any{"run", entry.runID}, cpuAttrs(timed, cpu)...)...)
	})
	if !opened {
		d.s.keepLaunchHold(entry.runID, hold)
	}
	return opened
}

// behindLaunch runs start, which opens entry's first session or sends a
// claimed spare's its task, without holding the launch, and reports whether
// it did: Close waits for start, and cancels superCtx under s.mu, so none
// begins once it waits. It takes the run's op lock before the launch
// returns, so a stop, a mode switch or a resume right after it runs behind
// start, and keeps the memory brake off the run's VM, as the launch did
// until it returned.
func (d *acpDriver) behindLaunch(entry *supervised, start func()) bool {
	d.s.mu.Lock()
	if d.s.superCtx.Err() != nil {
		d.s.mu.Unlock()
		return false
	}
	d.s.wg.Add(1)
	d.s.mu.Unlock()
	needed := d.needGuest(entry)
	unlock := d.lockOp(entry.runID)
	o := &opening{done: make(chan struct{})}
	d.mu.Lock()
	d.opening[entry.runID] = o
	d.mu.Unlock()
	go func() {
		defer d.s.wg.Done()
		defer needed()
		start()
		unlock()
		for {
			d.mu.Lock()
			if len(o.held) == 0 {
				delete(d.opening, entry.runID)
				// A viewer that found no session waits for one, which a
				// failed open never gives it.
				d.wakeLocked(entry.runID)
				d.mu.Unlock()
				close(o.done)
				return
			}
			deliver := o.held[0]
			o.held = o.held[1:]
			d.mu.Unlock()
			deliver()
		}
	}()
	return true
}

// afterOpening runs f once the launch's open of run's first session has
// ended, at once when none is running.
func (d *acpDriver) afterOpening(run domain.RunID, f func()) {
	d.mu.Lock()
	o := d.opening[run]
	if o != nil {
		o.held = append(o.held, f)
	}
	d.mu.Unlock()
	if o == nil {
		f()
	}
}

// hold keeps prompt for the session the launch is still opening and reports
// whether it did. The prompt reaches the agent after the launch's task and
// the prompts held before it; delivered then gets what became of it.
func (d *acpDriver) hold(ctx context.Context, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := d.opening[run.ID]
	if o == nil {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	o.held = append(o.held, func() {
		d.s.mu.Lock()
		entry := d.s.runs[run.ID]
		moving := entry != nil && entry.moving
		d.s.mu.Unlock()
		sess, err, _ := d.liveNow(run.ID)
		var outcome string
		switch {
		case moving:
			err = d.s.movingError(ctx, run.ID)
		case err == nil:
			outcome, err = d.prompt(ctx, sess, run, prompt, steer, delivered)
		default:
			err = fmt.Errorf("%w: %w", ptyhost.ErrNoSession, err)
		}
		// A prompt queued behind a turn reports through prompt's callback.
		if delivered != nil && (err != nil || outcome != acphost.OutcomeQueued) {
			delivered(err)
		}
	})
	return true
}

// awaitOpening waits for the launch's open of run's first session, if one is
// running.
func (d *acpDriver) awaitOpening(ctx context.Context, run domain.RunID) error {
	d.mu.Lock()
	o := d.opening[run]
	d.mu.Unlock()
	if o == nil {
		return nil
	}
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the enhanced session: %w", ctx.Err())
	}
}

func (d *acpDriver) starting(run domain.RunID) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.opening[run] != nil
}

// liveStarted is live for a call that acts on what the agent is doing. A
// session still starting has no turn to cancel and no request to answer,
// and such a call holds the run's control admission, which must not wait
// for the start or the prompts held for it.
func (d *acpDriver) liveStarted(ctx context.Context, run domain.RunID) (*acphost.Session, error) {
	if !d.starting(run) {
		return d.live(ctx, run)
	}
	sess, err, opened := d.liveNow(run)
	if !opened {
		err = fmt.Errorf("%w: the agent is still starting", err)
	}
	return sess, err
}

// setModelAndEffort gives sess the model and effort run asks for, and
// records a refusal as a notice on the session and, for the model, on the
// run. A one-shot run's caller ends it on either error.
func (d *acpDriver) setModelAndEffort(ctx context.Context, sess *acphost.Session, run *domain.Run, profile harness.Profile, oneShot bool) (error, error) {
	var modelErr error
	if run.Model != "" {
		if modelErr = sess.SetModel(ctx, run.Model); modelErr != nil {
			reason := modelErr.Error()
			// A one-shot run ends on the error below; a refused live
			// session keeps the model it reports.
			refused := !oneShot && acphost.Refused(modelErr)
			running := sess.Model()
			// Claude Code's adapter reports its default as "default".
			if running == "default" || running == run.Model || domain.ValidModel(running) != nil {
				running = ""
			}
			if refused {
				on := "the agent's default model"
				if running != "" {
					on = strconv.Quote(running)
				}
				reason = fmt.Sprintf("The agent refused %q, so the session runs on %s: %v", run.Model, on, modelErr)
			}
			if err := sess.Notice("error", "Model not set", reason); err != nil {
				slog.Warn("scheduler: record the model notice", "run", run.ID, "error", err)
			}
			if refused {
				if changed, err := d.s.cfg.Store.RefuseRunModel(ctx, run.ID, run.Model, running, reason); err != nil {
					slog.Warn("scheduler: record the refused model", "run", run.ID, "error", err)
				} else if changed {
					d.s.publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID, Payload: events.RunModelPayload{Model: running}})
				}
			}
		}
	}
	// After the model: the levels an agent offers can depend on it.
	var effortErr error
	if run.Effort != "" && !profile.ACPEffortArgs {
		if effortErr = sess.SetEffort(ctx, run.Effort); effortErr != nil {
			if err := sess.Notice("error", "Effort not set", effortErr.Error()); err != nil {
				slog.Warn("scheduler: record the effort notice", "run", run.ID, "error", err)
			}
		}
	}
	return modelErr, effortErr
}
