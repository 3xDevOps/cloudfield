package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/credscan"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// buildTimeout excludes time running or waiting on a workspace setup script,
// and time a session's saved disks are on their way to another machine.
// The build belongs to all its waiters, so only the scheduler or a
// kill, close or delete can cancel it during setup.
const buildTimeout = usageMoveTimeout

// startIntent is the build of a new sandbox under way. Step is the step it
// is at, one of the protocol.SandboxStep values. Agent is set once the
// agent's command started in the new sandbox. Reopened is what the build
// did for each checkout, so a server that restarts removes only the ones it
// made new.
type startIntent struct {
	Step     string             `json:"step,omitempty"`
	Agent    bool               `json:"agent,omitempty"`
	Reopened gitengine.Reopened `json:"reopened,omitempty"`
	// Boot is the held message that rides the agent's command as its
	// prompt: the agent has it once Agent is set.
	Boot string `json:"boot,omitempty"`
}

// endedBefore is the end a resume reopened a session from.
type endedBefore struct {
	Status          domain.RunStatus `json:"status"`
	Reason          string           `json:"reason,omitempty"`
	StartedAt       *time.Time       `json:"started_at,omitempty"`
	FinishedAt      *time.Time       `json:"finished_at,omitempty"`
	StatusChangedAt *time.Time       `json:"status_changed_at,omitempty"`
	Review          domain.RunReview `json:"review,omitempty"`
	ReviewChangedAt *time.Time       `json:"review_changed_at,omitempty"`
	ArchivedAt      *time.Time       `json:"archived_at,omitempty"`
	OutcomeUnseen   bool             `json:"outcome_unseen,omitempty"`
	FinishUnopened  bool             `json:"finish_unopened,omitempty"`

	// Mode and ACP are how the session ran, which the resume of a Background
	// session changes. A record from a server before they were kept holds no
	// Mode; its resume kept the mode.
	Mode domain.LaunchMode `json:"mode,omitempty"`
	ACP  bool              `json:"acp,omitempty"`
}

func endedAs(r *domain.Run) *endedBefore {
	return &endedBefore{
		Status: r.Status, Reason: r.Reason, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, StatusChangedAt: r.StatusChangedAt,
		Review: r.Review, ReviewChangedAt: r.ReviewChangedAt, ArchivedAt: r.ArchivedAt,
		OutcomeUnseen: r.OutcomeUnseen, FinishUnopened: r.FinishUnopened, Mode: r.Mode, ACP: r.ACP,
	}
}

// SandboxState is a session's sandbox as the wire reports it.
type SandboxState = protocol.RunSandbox

var (
	// errStartStopped is the cause a kill, close or delete ends a build with.
	errStartStopped = errors.New("scheduler: the session is ending")
	// errSandboxMissing sends a wake that found its sandbox removed on to
	// build one.
	errSandboxMissing = errors.New("scheduler: the session's sandbox is gone")
	errNoSandbox      = fmt.Errorf("%w: the session has no sandbox; resume it first", ErrInvalidTransition)
	errStarting       = fmt.Errorf("%w: the session's sandbox is starting", ErrInvalidTransition)
)

// bootNotice is, in the context of a build under bootNoticeKey, what a
// Standard session's terminal prints before what it boots: the agent, or
// with shell a login shell in its place.
type bootNotice struct {
	text  string
	shell bool
}

type bootNoticeKey struct{}

// resuming marks the context of a person's Resume, the one call that
// starts a sandbox for a session a person paused.
type resuming struct{}

// sandboxSteps maps the internal step that just ended to the step a build
// is at next, as a person reads it.
var sandboxSteps = map[string]string{
	"guest_boot":  protocol.SandboxStepCheckout,
	"guest_setup": protocol.SandboxStepSetup,
	"sandbox":     protocol.SandboxStepConversation,
	"agent":       protocol.SandboxStepConversation,
}

// noSandbox reports a record whose session has no sandbox it can use: none,
// or one a build is still making. The caller holds Scheduler.mu.
func (e *supervised) noSandbox() bool { return e.gone }

// Sandbox reports the sandbox of run. A session with no record here has
// none this server knows of.
func (s *Scheduler) Sandbox(run domain.RunID) SandboxState {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return SandboxState{State: protocol.SandboxNone}
	}
	state := SandboxState{State: protocol.SandboxAwake, Error: entry.startErr, Disk: s.sandboxDiskLocked(entry), Instance: sandboxInstance(entry)}
	if entry.endedBefore != nil {
		state.EndedBefore = string(entry.endedBefore.Status)
	}
	switch {
	case entry.starting != nil:
		state.State, state.Step = protocol.SandboxStarting, entry.starting.Step
	case entry.launchStep != "":
		state.State, state.Step = protocol.SandboxStarting, entry.launchStep
	case entry.end != nil:
		end := entry.end
		state.State, state.Step, state.Error = protocol.SandboxEnding, end.Step, ""
		if end.Kind == endKindReleasing {
			state.State = protocol.SandboxReleasing
		}
		if entry.endDone != nil {
			break
		}
		switch {
		case end.Step == protocol.SandboxStepSave && end.BootTries > 0:
			state.Step = protocol.SandboxStepWaitForMemory
		case end.Step == protocol.SandboxStepSave:
			state.Step = protocol.SandboxStepWaitToSave
		}
		if failed := end.waitReason(); failed != "" && !end.RetryAt.IsZero() {
			state.Error, state.RetryAt = failed, end.RetryAt.UTC().Format(time.RFC3339)
		}
	case entry.gone:
		state.State = protocol.SandboxNone
		state.WaitsForRoom = entry.returnWaits != nil && !entry.personPaused && s.heldLocked(run) == nil
		if !entry.releasedAt.IsZero() {
			at := entry.releasedAt.UTC().Format(time.RFC3339Nano)
			state.ReleasedAt = &at
		}
	case entry.asleep():
		state.State = protocol.SandboxAsleep
	}
	return state
}

// startSandbox is the one start of a session's sandbox, for a launch, a
// move to another account and the build of a new sandbox: under the cache
// lock of home and the session's account it asks plan for what the sandbox
// is made from, creates it and starts the agent with argv. open is what a
// Standard agent started again gives in the brief's slot. On failure no
// sandbox of it is left running.
func (s *Scheduler) startSandbox(ctx context.Context, entry *supervised, run *domain.Run, home *domain.Member, profile harness.Profile, argv []string, open *standardOpen, plan func() (*EnvironmentPlan, error)) (AgentDriver, error) {
	s.launchAt(entry, protocol.SandboxStepStart)
	unlock, err := s.lockRunCaches(ctx, home.ID)
	if err != nil {
		return nil, err
	}
	unlockCaches := sync.OnceFunc(unlock)
	defer unlockCaches()
	runtime.Step(ctx, "cache_lock")
	p, err := plan()
	if err != nil {
		return nil, err
	}
	if p.Confined {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, carry.EmptiedNote(p.Emptied))
		if len(p.LeftOut) > 0 {
			s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, instructionsNote(p.LeftOut))
		}
	} else if len(p.Emptied) > 0 {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, scopedEmptiedNote+strings.Join(p.Emptied, ", ")+".")
	}
	return s.startRunContainer(ctx, entry, run, home, argv, profile, p, unlockCaches, open)
}

// sandboxGone records that entry's session has no sandbox any more: one
// found removed, or a build that failed, was refused or was stopped. why,
// when set, is the start error the session shows, and nothing builds again
// until a person asks. The record lets go of the sandbox's user and saved
// memory and keeps its paused mark. The row's released time is written
// before the record, so a restart between the two keeps the session open.
func (s *Scheduler) sandboxGone(entry *supervised, why error) {
	s.mu.Lock()
	if s.runs[entry.runID] != entry {
		s.mu.Unlock()
		return
	}
	s.sandboxGoneLocked(entry, why)
	s.mu.Unlock()
	s.noteUsage("removed")
	s.publishSleep(entry)
}

// sandboxGoneLocked is sandboxGone for a caller that holds s.mu, found entry
// current, and publishes the sandbox state once it lets go of s.mu.
func (s *Scheduler) sandboxGoneLocked(entry *supervised, why error) {
	entry.gone, entry.containerID = true, ""
	entry.starting, entry.launchStep, entry.sizeAsk = nil, "", nil
	if entry.userReservation != nil {
		delete(s.credentialUsers, entry.userReservation)
		entry.userReservation = nil
	}
	entry.runUser = ""
	entry.memorySaved, entry.memorySavedAt = 0, time.Time{}
	entry.asleepSince, entry.asleepSaved, entry.asleepRunning, entry.asleepHeld, entry.asleepHalted = time.Time{}, false, false, false, false
	entry.wakeErr, entry.wakeErrSince, entry.wakeTries, entry.wakeFailures, entry.wakeRetryAt, entry.loadErr = nil, time.Time{}, 0, 0, time.Time{}, ""
	entry.agentExec, entry.agentKeeper = nil, nil
	entry.adapterHarness = ""
	entry.exitObserved, entry.exitCode = false, 0
	entry.waitStarted = false
	entry.sleepGen++
	entry.disk = diskMeasure{}
	if why != nil {
		entry.startErr = publicRunStatusReason(why.Error())
		entry.heldReason = ""
		if held, ok := errors.AsType[*carry.HeldError](why); ok {
			entry.heldReason = held.Reason
		}
	}
	if entry.releasedAt.IsZero() {
		entry.releasedAt = time.Now().UTC()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := s.cfg.Store.SetRunSandboxReleased(ctx, entry.runID, entry.releasedAt); err != nil {
			slog.Warn("scheduler: record that the session has no sandbox", "run", entry.runID, "error", err)
		}
		cancel()
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist the session with no sandbox", "run", entry.runID, "error", err)
	}
}

// stopStart ends a build of entry's sandbox under way, for a kill, close or
// delete: the build removes what it made at its next step and leaves the
// session with no sandbox for the caller to end. No build starts until the
// caller calls done.
func (s *Scheduler) stopStart(entry *supervised) (done func()) {
	s.mu.Lock()
	entry.ending++
	stop := entry.startStop
	s.mu.Unlock()
	if stop != nil {
		stop(errStartStopped)
	}
	return func() {
		s.mu.Lock()
		entry.ending--
		s.mu.Unlock()
	}
}

// startStep moves the build of entry's sandbox on to the step that follows
// the internal step name.
func (s *Scheduler) startStep(entry *supervised, name string) {
	step, ok := sandboxSteps[name]
	if !ok {
		return
	}
	s.mu.Lock()
	intent := entry.starting
	agent := name == "agent"
	changed := intent != nil && s.runs[entry.runID] == entry && (intent.Step != step || agent && !intent.Agent)
	if changed {
		next := *intent
		next.Step, next.Agent = step, intent.Agent || agent
		entry.starting = &next
		if agent {
			if err := s.writeSidecar(entry.sidecar()); err != nil {
				slog.Warn("scheduler: record that the new sandbox's agent started", "run", entry.runID, "error", err)
			}
		}
	}
	s.mu.Unlock()
	if changed {
		s.publishSleep(entry)
	}
}

// launchAt moves the launch of entry's session on to step. A start that is
// not a launch's is left alone.
func (s *Scheduler) launchAt(entry *supervised, step string) {
	s.mu.Lock()
	changed := entry.launchStep != "" && entry.launchStep != step
	if changed {
		entry.launchStep = step
	}
	s.mu.Unlock()
	if changed {
		s.publishSleepAgent(entry, "", true)
	}
}

// buildLocked is wake for a session with no sandbox: it builds one, once
// however many callers ask. The caller holds s.mu, which it lets go of, and
// has found no wake or build under way.
func (s *Scheduler) buildLocked(ctx context.Context, entry *supervised) error {
	var refused error
	switch {
	case entry.endingLocked():
		refused = entry.endingErrLocked()
	case entry.status.Terminal() || entry.finalizing || entry.killRequested || entry.ending > 0:
		refused = fmt.Errorf("%w: the session is ending", ErrNoLiveEnvironment)
	case entry.sharedVMRefusalLocked("start a new sandbox") != "":
		refused = fmt.Errorf("%w: %s", ErrInvalidTransition, entry.sharedVMRefusalLocked("start a new sandbox"))
	case entry.personPaused && ctx.Value(resuming{}) == nil:
		refused = fmt.Errorf("%w: the session is paused; resume it to start its sandbox", ErrInvalidTransition)
	case domain.CarriedRefusal(entry.startErr) && ctx.Value(unattendedWake{}) != nil:
		refused = errors.New("The session's sandbox did not start, and Cloudfield will not try again on its own. Resume the session to try again.") //nolint:staticcheck // ST1005: a person reads it as written
	case entry.startErr != "" && entry.returnWaits == nil && ctx.Value(unattendedWake{}) != nil:
		refused = fmt.Errorf("the session's sandbox did not start, and Cloudfield does not start it on its own again; resume the session to try again: %s", entry.startErr)
	case entry.startErr != "" && entry.returnWaits == nil && ctx.Value(resuming{}) == nil:
		refused = fmt.Errorf("%w: the session's sandbox did not start; resume the session to try again: %s", ErrNoLiveEnvironment, entry.startErr)
	}
	if refused != nil {
		s.mu.Unlock()
		return refused
	}
	done := make(chan struct{})
	entry.waking, entry.wakingSince = done, time.Now().UTC()
	intent := startIntent{Step: protocol.SandboxStepStart}
	if entry.starting != nil {
		intent.Reopened = entry.starting.Reopened
	}
	entry.starting, entry.startErr = &intent, ""
	entry.paused, entry.personPaused = false, false
	entry.disk, entry.diskAdopted, entry.diskNoticed, entry.diskFull, entry.diskAllowance = diskMeasure{}, false, false, false, 0
	entry.diskTold, entry.diskEnforced = false, false
	buildCtx, stop := context.WithCancelCause(runtime.WithParts(runtime.WithSteps(s.superCtx)))
	if ctx.Value(shellWake{}) != nil {
		buildCtx = context.WithValue(buildCtx, shellWake{}, true)
	}
	if ctx.Value(unattendedWake{}) != nil {
		buildCtx = context.WithValue(buildCtx, unattendedWake{}, true)
	}
	released := entry.endedBefore == nil && !entry.releasedAt.IsZero()
	build := &sandboxBuild{run: entry.runID, began: time.Now()}
	buildCtx = runtime.WithUntimed(context.WithValue(buildCtx, buildKey{}, build), build.pause)
	entry.startStop = stop
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	s.publishSleep(entry)
	timed := runtime.WithStepObserver(buildCtx, func(name string) { s.startStep(entry, name) })
	build.timer = time.AfterFunc(time.Until(build.began.Add(buildTimeout)), func() { stop(context.DeadlineExceeded) })
	if err == nil {
		err = s.buildSandbox(timed, entry)
	} else {
		err = fmt.Errorf("record the start: %w", err)
		s.sandboxGone(entry, err)
		s.showNotStarted(ctx, entry)
	}
	build.timer.Stop()
	result := "success"
	if err != nil {
		runtime.Step(timed, "failed_step")
		switch {
		case errors.Is(context.Cause(timed), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			result = "timeout"
		case context.Cause(timed) != nil:
			result = "cancelled"
		default:
			result = "failed"
		}
	}
	cpu := cpuAttrs(timed, build.cpu)
	stop(nil)
	s.mu.Lock()
	entry.waking, entry.wakingSince, entry.startStop = nil, time.Time{}, nil
	close(done)
	s.mu.Unlock()
	s.publishSleep(entry)
	attrs := []any{"run", entry.runID, "build", build.began.UnixNano(), "released", released, "result", result, "setup_ran", build.setupRan}
	if setup, ok := errors.AsType[*runtime.SetupError](err); ok {
		attrs = append(attrs, "setup_exit_code", setup.ExitCode)
	} else if err != nil {
		attrs = append(attrs, "error", err)
	}
	runtime.LogSteps(timed, "scheduler: sandbox build steps", append(attrs, cpu...)...)
	if err != nil {
		return fmt.Errorf("start the session's sandbox: %w", err)
	}
	return nil
}

// buildSandbox builds the sandbox of entry's session, which has none: a
// checkout of each repository again, the one still there as it is, then the
// one start a launch makes, with the agent on the conversation the session
// records. A failure removes the container, and the checkouts it made unless
// the sandbox started, when its agent may have written there, or the
// container is not confirmed removed; never a checkout it reused. It leaves
// the session open with no sandbox and the error; a kill, close or delete
// that stopped it leaves no error.
func (s *Scheduler) buildSandbox(ctx context.Context, entry *supervised) (err error) {
	if err = entry.lockLifecycle(ctx); err != nil {
		return s.startFailed(ctx, entry, err)
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	release := entry.startClaim
	entry.startClaim = nil
	member := entry.memberID
	ending := s.runs[entry.runID] != entry || entry.killRequested || entry.finalizing || entry.status.Terminal() || entry.ending > 0
	s.mu.Unlock()
	if release != nil {
		defer release()
	}
	if ending {
		s.sandboxGone(entry, nil)
		return errStartStopped
	}
	var (
		reopened gitengine.Reopened
		open     *standardOpen
		line     string
		shell    string
		// rode is told whether the held message that rides the boot command
		// as its prompt (riding) reached an agent that kept running.
		rode   = func(bool) bool { return true }
		riding bool
	)
	defer func() { rode(false) }()
	defer func() {
		if err == nil {
			return
		}
		clean := context.WithoutCancel(ctx)
		s.finishStandard(clean, entry, open, err)
		s.mu.Lock()
		uncertain := entry.destroyPending
		// The "sandbox" step ends once the runtime started the sandbox and its
		// setup passed, which lets the agent's command run.
		started := entry.starting != nil && entry.starting.Step == protocol.SandboxStepConversation
		s.mu.Unlock()
		if !started && !uncertain {
			if dropErr := s.cfg.Git.DropReopenedCheckout(clean, reopened); dropErr != nil {
				slog.Warn("scheduler: remove the checkouts of a sandbox that did not start", "run", entry.runID, "error", dropErr)
			}
		}
		if uncertain {
			s.endUnremoved(entry, err)
			return
		}
		err = s.startFailed(ctx, entry, err)
	}()
	if release == nil {
		awake, awakeErr := s.admitWake(ctx, domain.StartAsk{Run: entry.runID, Member: member, Unattended: ctx.Value(unattendedWake{}) != nil})
		if awakeErr != nil {
			return awakeErr
		}
		defer awake.release()
		release, err = s.reserveRestart(ctx, entry.runID)
		if err != nil {
			return err
		}
		defer release()
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return err
	}
	if !personalAccount(run) {
		return fmt.Errorf("%w; launch a new session", errForeignAccount)
	}
	if err = s.cfg.Store.ClaimRunSandbox(ctx, run); err != nil {
		return err
	}
	s.mu.Lock()
	entry.releasedAt = time.Time{}
	entry.onMachine = run.ChosenMachine != ""
	// A member merge since the last sandbox moved the session's home.
	entry.memberID = run.HomeMember()
	s.mu.Unlock()
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	home, err := s.cfg.Store.GetMember(ctx, run.HomeMember())
	if err != nil {
		return err
	}
	if err = s.decideStart(ctx, entry, run, ws, home); err != nil {
		return err
	}
	if err = s.restoreMoved(ctx, run, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		entry.agentSessionID, entry.ownConversation, entry.conversationErr = run.HarnessSessionID, "", ""
		return s.writeSidecar(entry.sidecar())
	}); err != nil {
		return fmt.Errorf("bring the session's saved work here: %w", err)
	}
	origins, err := s.checkoutOrigins(ctx, run, ws)
	if err != nil {
		return err
	}
	carried, err := s.checkoutCarried(ctx, run.ID)
	if err != nil {
		return err
	}
	resetAfter, err := s.checkoutResetAfter(ctx, run.ID)
	if err != nil {
		return err
	}
	if reopened, err = s.cfg.Git.ReopenRunCheckout(ctx, run, origins, run.Permission != domain.PermissionIsolated || serverUnprivileged, carried, resetAfter); err != nil {
		return fmt.Errorf("check out the session's branch: %w", err)
	}
	if err = s.recordReopened(entry, reopened); err != nil {
		return err
	}
	var restoreErr error
	reopened, restoreErr = s.restoreCheckoutParks(ctx, run, reopened, resetAfter)
	if slices.ContainsFunc(reopened, func(c gitengine.ReopenedCheckout) bool { return c.Restored }) {
		// A server that restarts now keeps the restored disks as this
		// start's own cleanup does.
		err = s.recordReopened(entry, reopened)
	}
	if errors.Is(restoreErr, errRecoveryOff) {
		return restoreErr
	}
	if restoreErr != nil {
		slog.Warn("scheduler: restore parked checkouts", "run", run.ID, "error", restoreErr)
		return errors.New("the server could not restore the session's checkout")
	}
	if err != nil {
		return err
	}
	// The checkout sweep forgets the path of a checkout it removed.
	if run.Worktree == "" {
		if err = s.cfg.Store.SetRunCheckout(ctx, run.ID, reopened[0].Path, run.Branch); err != nil {
			return fmt.Errorf("record the checkout: %w", err)
		}
		run.Worktree = reopened[0].Path
	}
	runtime.Step(ctx, "checkout")
	if err = context.Cause(ctx); err != nil {
		return err
	}
	profile, _, err := s.launchProfile(ctx, home.ID, run.AccountMember(), run.Harness)
	if err != nil {
		return err
	}
	first := heldNeverStarted(run)
	if !first && !resumable(run) {
		return fmt.Errorf("%w: a background session of %s has no conversation to take up again", ErrInvalidTransition, run.Harness)
	}
	var argv []string
	switch {
	case run.ACP:
	case first:
		if argv, _, _, err = s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, run.Mode, false, run.Task, run.Model, run.Effort, run.Extras...); err != nil {
			return err
		}
	case run.Mode == domain.LaunchTUI:
		// A terminal agent is told nothing it was not asked: the line is for
		// the person, in the terminal and on the timeline, and reaches the
		// agent only in front of a message a person sent it.
		note := s.newSandboxLine(run, reopened, false)
		line = strings.TrimPrefix(note, fromCloudfield)
		var boot, prompt string
		var first func() string
		if profile.ResumeTakesPrompt() {
			first = func() string {
				if boot, prompt, rode = s.bootPrompt(run.ID); prompt != "" {
					prompt = note + "\n\n" + prompt
				}
				return prompt
			}
		}
		if argv, open, shell, err = s.terminalBoot(ctx, entry, run, profile, first); err != nil {
			return err
		}
		riding = prompt != "" && argv != nil
		if riding {
			// On disk before the agent starts, so a restart once it
			// started records that the agent has it.
			s.mu.Lock()
			intent := *entry.starting
			intent.Boot = boot
			entry.starting = &intent
			err = s.writeSidecar(entry.sidecar())
			s.mu.Unlock()
			if err != nil {
				return fmt.Errorf("record the message the agent starts with: %w", err)
			}
		}
		if open != nil {
			run.MemberID = open.run.MemberID
		}
		notice := bootNotice{text: line}
		if shell != "" {
			notice = bootNotice{text: shell + " " + line, shell: true}
		}
		ctx = context.WithValue(ctx, bootNoticeKey{}, notice)
	}
	s.mu.Lock()
	entry.gitAuthorEmail = home.GitIdentity().Email
	s.mu.Unlock()
	driver, err := s.startSandbox(ctx, entry, run, home, profile, argv, open, func() (*EnvironmentPlan, error) {
		plan, planErr := s.runPlan(ctx, entry, run, ws, home, profile)
		if planErr != nil {
			return nil, planErr
		}
		if reachErr := s.checkRunReach(ctx, run); reachErr != nil {
			return nil, fmt.Errorf("check workspace access: %w", reachErr)
		}
		s.mu.Lock()
		entry.egress = plan.OwnEgress
		s.mu.Unlock()
		return plan, nil
	})
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	started := err
	if err == nil && (open.carried() || riding) {
		started = s.harnessStarted(ctx, cid, tuiSettle)
	}
	// A started-check that could not be read leaves an agent that may have
	// the message, so only a read exit, or a cancelled build whose sandbox
	// is removed next, gives it back.
	exited := errors.As(started, new(exitedAtStartError))
	saved := rode(riding && err == nil && !exited && context.Cause(ctx) == nil)
	if riding && saved && exited {
		// Off disk only once the give-back saved why the message waits, so a
		// restart finds it named here or waiting, never neither.
		s.mu.Lock()
		if entry.starting != nil {
			intent := *entry.starting
			intent.Boot = ""
			entry.starting = &intent
			if werr := s.writeSidecar(entry.sidecar()); werr != nil {
				slog.Warn("scheduler: forget the message the agent did not start with", "run", run.ID, "error", werr)
			}
		}
		s.mu.Unlock()
	}
	s.finishStandard(ctx, entry, open, started)
	open = nil
	if err != nil {
		return err
	}
	if err = s.cfg.Git.StartDiffWatch(ctx, run.WorkspaceID, run.ID); err != nil {
		s.stopKeepingHeld(context.WithoutCancel(ctx), driver, run.ID)
		return s.failContainer(ctx, entry, cid, "start diff watch", err)
	}
	runtime.Step(ctx, "diff_watch")
	s.mu.Lock()
	if entry.killStandsLocked() || context.Cause(ctx) != nil {
		s.mu.Unlock()
		s.cfg.Git.StopDiffWatch(run.ID)
		s.stopKeepingHeld(context.WithoutCancel(ctx), driver, run.ID)
		return s.failContainer(ctx, entry, cid, "start the sandbox", cmp.Or(context.Cause(ctx), errKillRequested))
	}
	if entry.endedBefore != nil {
		s.supersedeReport(ctx, run.ID)
	}
	entry.gone, entry.starting, entry.endedBefore = false, nil, nil
	entry.quietFrom = time.Now().UTC()
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist the session's new sandbox", "run", run.ID, "error", werr)
	}
	// An Enhanced agent's restored conversation may report nothing new.
	if first || strings.HasPrefix(entry.reason, domain.DiskLimitReasonPrefix) || strings.HasPrefix(entry.reason, domain.SandboxNotStartedReasonPrefix) {
		tctx := ctx
		if first {
			tctx = context.WithValue(ctx, firstStart{}, true)
		}
		if terr := s.endServerReasonLocked(tctx, entry); terr != nil {
			slog.Warn("scheduler: take a session with a new sandbox off the reason it had none", "run", run.ID, "error", terr)
		}
	}
	s.mu.Unlock()
	// The sandbox whose home has the conversation's files is recorded: a
	// start that failed before this leaves them for the next.
	s.dropKeptConversation(run.ID)
	s.noteUsage("rebuilt")
	if line != "" {
		s.publishAgentNote(ctx, run.WorkspaceID, run.ID, "", line)
	}
	s.startSupervision(entry)
	if shell == "" || s.shellStarted(ctx, cid) {
		s.syncWoken(ctx, entry)
	}
	// An Enhanced agent takes the messages held for it once its
	// conversation has opened.
	s.acp.afterOpening(run.ID, func() { s.unpark(run.ID) })
	if err := s.reopenDevelopment(ctx, run.ID); err != nil {
		slog.Warn("scheduler: reopen the session's terminals in its new sandbox", "run", run.ID, "error", err)
	}
	runtime.Step(ctx, "terminals")
	s.leaveIfRevoked(ctx, entry, run)
	return nil
}

// stopKeepingHeld stops the agent of a build that does not finish without
// letting go of the messages held for run's session, which Stop reports
// unsent: the session stays open, and its next start delivers them, or its
// end reports them.
func (s *Scheduler) stopKeepingHeld(ctx context.Context, driver AgentDriver, run domain.RunID) {
	s.keepingHeld(run, func() { _ = driver.Stop(ctx, run) })
}

// keepingHeld runs stop, which stops the agent of run's session and reports
// the messages held for it unsent, keeping those messages held for the
// session's next agent.
func (s *Scheduler) keepingHeld(run domain.RunID, stop func()) {
	s.parkedMu.Lock()
	held := s.parked[run]
	delete(s.parked, run)
	s.parkedMu.Unlock()
	stop()
	if held == nil {
		return
	}
	s.parkedMu.Lock()
	if later := s.parked[run]; later != nil {
		held.prompts = append(held.prompts, later.prompts...)
	}
	s.parked[run] = held
	s.parkedMu.Unlock()
}

// supersedeReport retires the final report of run's session once the start
// of its new sandbox no longer fails, so its agent can report again.
func (s *Scheduler) supersedeReport(ctx context.Context, run domain.RunID) {
	if reports, ok := s.cfg.Store.(store.CoordTerminalReportStore); ok {
		if err := reports.SupersedeCoordTerminalReport(ctx, run); err != nil {
			slog.Warn("scheduler: supersede the resumed session's last report", "run", run, "error", err)
		}
	}
}

// heldNeverStarted reports whether run is a session held for its owner
// whose agent never started: its next start, whichever it is, starts the
// agent on its task as its launch would have. A start of it that failed
// for another reason replaces its held reason, so its row also records
// that a start of it was held.
func heldNeverStarted(run *domain.Run) bool {
	return run.StartedAt == nil && (domain.CarriedRefusal(run.Reason) || run.HeldForOwnerAt != nil)
}

// resumable reports whether a new sandbox can take up run's conversation:
// a background session's agent cannot be started again.
func resumable(run *domain.Run) bool {
	return run.ACP || run.Mode == domain.LaunchTUI
}

// startFailed leaves entry's session with no sandbox after a build that
// ended with err, which it returns: the start error the session shows,
// or errStartStopped, and no error to show, for a build a kill, close or
// delete stopped.
func (s *Scheduler) startFailed(ctx context.Context, entry *supervised, err error) error {
	s.removeSandboxFiles(entry.runID)
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) && errors.Is(err, context.Canceled) {
		err = fmt.Errorf("%w: %v", context.DeadlineExceeded, err)
	}
	if errors.Is(context.Cause(ctx), errStartStopped) || errors.Is(err, errKillRequested) {
		s.sandboxGone(entry, nil)
		return errStartStopped
	}
	s.mu.Lock()
	allowed := entry.allowedStart
	s.mu.Unlock()
	if starts := s.carryStarts(); allowed && starts != nil {
		if failErr := starts.FailStart(context.WithoutCancel(ctx), entry.runID, err); failErr != nil {
			slog.Warn("scheduler: record the failed start the owner allowed", "run", entry.runID, "error", failErr)
		}
	}
	waits := s.markReturn(ctx, entry, err)
	s.sandboxGone(entry, err)
	if waits {
		s.dropNotStarted(ctx, entry)
	} else {
		s.showNotStarted(ctx, entry)
	}
	if held, ok := errors.AsType[*carry.HeldError](err); ok {
		s.askToStart(context.WithoutCancel(ctx), entry.runID, held.Reason)
	}
	return err
}

// showNotStarted gives entry's open session, left with no sandbox and a
// start error, the reason that says its sandbox did not start.
func (s *Scheduler) showNotStarted(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] == entry && entry.status.Live() && entry.startErr != "" {
		cause := causeUnattended
		if domain.CarriedRefusal(entry.startErr) {
			cause = causeHeld
		}
		if err := s.transitionOutcomeLocked(context.WithoutCancel(ctx), entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+entry.startErr, "", cause); err != nil {
			slog.Warn("scheduler: show that a session's sandbox did not start", "run", entry.runID, "error", err)
		}
	}
}

// dropNotStarted takes the reason of an earlier failed start off entry's
// session, whose start now waits for room and asks nothing of a person. A
// session held for its owner keeps it: their answer still counts.
func (s *Scheduler) dropNotStarted(ctx context.Context, entry *supervised) {
	ctx = context.WithoutCancel(ctx)
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err == nil && (!run.ParkedOn(domain.SandboxNotStartedReasonPrefix) || domain.CarriedRefusal(run.Reason)) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && s.runs[entry.runID] == entry && entry.status.Live() {
		err = s.transitionLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, turnEndedReason, "")
	}
	if err != nil {
		slog.Warn("scheduler: show that a session's sandbox waits for room", "run", entry.runID, "error", err)
	}
}

// endUnremoved ends, as failed, a session whose build left a sandbox the
// runtime could not confirm removed: the end removes it, and tries again
// until it can.
func (s *Scheduler) endUnremoved(entry *supervised, cause error) {
	s.mu.Lock()
	entry.starting = nil
	s.mu.Unlock()
	intent := endIntent{Outcome: domain.RunFailed, Reason: "sandbox start: " + cause.Error(), Prefix: commitPrefix(domain.RunFailed)}
	if _, err := s.startEnd(entry, intent, nil); err != nil {
		slog.Warn("scheduler: end the session whose new sandbox was not removed", "run", entry.runID, "error", err)
	}
}

// recoverNoSandbox takes up, after a restart, an open session r whose
// record sc says it has no sandbox or was building one, and reports whether
// it did. One whose row has a released time is installed with no sandbox
// and left alone. One whose build had started its agent is left to the
// recovery of a running session. Any other build is undone: what it made is
// removed, and the session stays open with no sandbox and a start error.
func (s *Scheduler) recoverNoSandbox(ctx context.Context, r *domain.Run, sc *sidecar) bool {
	built := r.SandboxReleasedAt == nil
	if built && sc.Starting.Agent && sc.ContainerID != "" {
		// The agent's command took it, so it is not sent again.
		if boot := sc.Starting.Boot; boot != "" {
			if _, err := s.cfg.Store.SettleRoomMessageAgentDelivery(ctx, boot, nil); err != nil {
				slog.Warn("scheduler: recovery: record the message the agent started with", "run", r.ID, "message", boot, "error", err)
			}
		}
		if sc.EndedBefore != nil {
			s.supersedeReport(ctx, r.ID)
		}
		sc.Starting, sc.EndedBefore = nil, nil
		if err := s.writeSidecar(*sc); err != nil {
			slog.Warn("scheduler: recovery: record the started sandbox", "run", r.ID, "error", err)
		}
		return false
	}
	if built {
		cid := runtime.ID(sc.ContainerID)
		if cid == "" {
			found, err := s.cfg.Runtime.FindByCreationKey(ctx, string(r.ID))
			if err != nil && !errors.Is(err, runtime.ErrNotFound) {
				s.recoverUnstarted(ctx, r)
				return true
			}
			cid = found
		}
		if cid != "" {
			if err := s.destroyDevelopmentContainer(ctx, r.ID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				s.recoverUnstarted(ctx, r)
				return true
			}
		}
		if err := s.cfg.Git.DropReopenedCheckout(ctx, sc.Starting.Reopened); err != nil {
			slog.Warn("scheduler: recovery: remove the checkouts of a sandbox that did not start", "run", r.ID, "error", err)
		}
		s.removeSandboxFiles(r.ID)
	}
	// No agent took the message riding the undone boot: the room sends it
	// again, and the session holds it for its next sandbox.
	if held, ok := s.cfg.Store.(store.OpenRoomRequestStore); ok && sc.Starting != nil && sc.Starting.Boot != "" {
		if err := held.HoldRoomMessageAgain(ctx, sc.Starting.Boot, store.CauseSandbox); err != nil {
			slog.Warn("scheduler: recovery: hold the message the agent did not start with", "run", r.ID, "message", sc.Starting.Boot, "error", err)
		}
	}
	sc.RunID, sc.WorkspaceID = string(r.ID), string(r.WorkspaceID)
	sc.ContainerID, sc.Starting, sc.AsleepSince, sc.AsleepSaved, sc.WakeError, sc.LoadError, sc.RunUser, sc.MemorySaved = "", nil, nil, false, "", "", "", 0
	sc.ExitObserved, sc.ExitCode, sc.AgentExec, sc.AgentKeeper = false, 0, nil, nil
	s.mu.Lock()
	if s.runs[r.ID] != nil || s.pending[r.ID] != nil {
		s.mu.Unlock()
		return true
	}
	entry := s.entryFromSidecar(r, *sc)
	entry.gone = true
	if r.SandboxReleasedAt != nil {
		entry.releasedAt = *r.SandboxReleasedAt
	}
	s.runs[r.ID] = entry
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: recovery: persist the session with no sandbox", "run", r.ID, "error", err)
	}
	s.mu.Unlock()
	if built {
		s.sandboxGone(entry, errors.New("the server restarted while the sandbox was starting"))
		s.showNotStarted(ctx, entry)
	}
	return true
}

// checkoutOrigins names the origin of each of run's workspaces, ws its
// own, for the sandbox of run now starting.
// checkoutCarried reports whether run's kept checkouts may hold or need
// the carried endpoint as their origin: this start is confined, or one of
// run's sandboxes was marked before.
func (s *Scheduler) checkoutCarried(ctx context.Context, run domain.RunID) (bool, error) {
	if s.sandboxConfined(run) {
		return true, nil
	}
	confiner := s.confiner()
	if confiner == nil {
		return false, nil
	}
	ever, err := confiner.EverMarked(ctx, run)
	if err != nil {
		return false, fmt.Errorf("scheduler: read whether the session was carried: %w", err)
	}
	return ever, nil
}

// recordReopened writes what the build under way did for each checkout to
// entry's record.
func (s *Scheduler) recordReopened(entry *supervised, reopened gitengine.Reopened) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent := *entry.starting
	intent.Reopened = reopened
	entry.starting = &intent
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		return fmt.Errorf("record the checkout: %w", err)
	}
	return nil
}

// checkoutResetAfter names the confined sandbox whose writes to run's kept
// checkouts this start replaces (gitengine.ResetCarriedGit), by runtime ID
// and start time: run's newest sandbox when it was confined and this start
// is not, or "".
func (s *Scheduler) checkoutResetAfter(ctx context.Context, run domain.RunID) (string, error) {
	confiner := s.confiner()
	if confiner == nil || s.sandboxConfined(run) {
		return "", nil
	}
	newest, confined, err := confiner.Sandbox(ctx, run)
	if err != nil {
		return "", fmt.Errorf("scheduler: read how the session last started: %w", err)
	}
	if !confined {
		return "", nil
	}
	// A VM session's sandboxes share one runtime ID, so the start time
	// tells two of them apart.
	return string(newest.Sandbox) + "@" + strconv.FormatInt(newest.StartedAt.UnixNano(), 10), nil
}

// noteCheckoutReset writes, once, for a run in the carry scope, timeline
// notes on what the reset of each of run's checkouts after a confined
// sandbox did, a checkout at a time, named by its path in the session when
// the session has more than one: the keys and paths it removed, never a value, past maxNamedLeftOut
// counted, then every one of its sentences, such as where it moved
// something and the command that puts it back, maxNamedLeftOut sentences
// to a note at most. The notes name paths the session's agent chose and
// are marked so (AgentNamed).
func (s *Scheduler) noteCheckoutReset(ctx context.Context, run *domain.Run) {
	if !s.carryScoped(run.ID) {
		return
	}
	checkouts := append([]domain.RunRepo{{Key: run.ID, Path: domain.PrimaryRepoPath}}, run.Extras...)
	for _, c := range checkouts {
		got, err := s.cfg.Git.TakeCheckoutReset(c.Key)
		if err != nil {
			slog.Warn("scheduler: read what a reset of the git settings did", "run", run.ID, "checkout", c.Key, "error", err)
			continue
		}
		var text []string
		if len(got.Removed) > 0 {
			named, more := got.Removed, ""
			if len(got.Removed) > maxNamedLeftOut {
				named = got.Removed[:maxNamedLeftOut]
				more = "; and " + strconv.Itoa(len(got.Removed)-maxNamedLeftOut) + " more"
			}
			text = append(text, "Removed from this session's git settings after its carried sandbox: "+strings.Join(named, "; ")+more+".")
		}
		text = append(text, got.Notes...)
		prefix := ""
		if len(checkouts) > 1 {
			prefix = "In " + c.Path + ": "
		}
		for len(text) > 0 {
			n := min(len(text), maxNamedLeftOut)
			s.publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID,
				Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: prefix + strings.Join(text[:n], " "), AgentNamed: true}})
			text = text[n:]
		}
	}
}

func (s *Scheduler) checkoutOrigins(ctx context.Context, run *domain.Run, ws *domain.Workspace) (map[domain.WorkspaceID]string, error) {
	confined := s.sandboxConfined(run.ID)
	origin := checkoutOrigin(run, ws, confined)
	// A workspace can change its origin after placement. A restored
	// checkout already has its remote, and a fresh one can omit it.
	if run.ChosenMachine != "" && !domain.MachineOriginAllowed(origin) {
		origin = gitengine.NoCheckoutOrigin
	}
	origins := map[domain.WorkspaceID]string{ws.ID: origin}
	for _, extra := range run.Extras {
		extraWS, err := s.cfg.Store.GetWorkspace(ctx, extra.WorkspaceID)
		if err != nil {
			return nil, fmt.Errorf("repo %q (workspace %s): %w", extra.Name, extra.WorkspaceID, err)
		}
		origins[extraWS.ID] = carry.Origin(extraWS, confined)
	}
	return origins, nil
}

// viewReason is why run's sandbox cannot be given the carried home: the
// account's settings it copies cannot be read (writeCarriedSetting), an
// install cannot be linked (linkCarriedInstall), or a checkout it keeps
// (checkoutReason).
func (s *Scheduler) viewReason(ctx context.Context, run *domain.Run, profile harness.Profile) (reason.Reason, string, error) {
	if why, detail, err := s.writeCarriedSetting(run, profile); why != "" || err != nil {
		return why, detail, err
	}
	home, err := s.carriedInstallHome(run)
	if err != nil {
		return reason.InstallLink, "Detail: " + err.Error(), nil
	}
	if home != "" {
		if why, detail, linkErr := s.linkCarriedInstall(run.ID, home, profile); why != "" || linkErr != nil {
			return why, detail, linkErr
		}
	}
	why, err := s.checkoutReason(ctx, run)
	return why, "", err
}

// checkoutReason is reason.CheckoutCredential when a checkout of run that
// its next sandbox keeps holds a credential in its own git configuration,
// sends a push or fetch elsewhere than its origin, or cannot be shown to do
// neither. A redirect is let through when run's newest sandbox was
// confined, as a carried start drops it (gitengine.DropRedirects). A
// checkout on a VM disk is read only by its VM: one is taken to hold none
// only when its VM last started confined, as the checkout records.
func (s *Scheduler) checkoutReason(ctx context.Context, run *domain.Run) (reason.Reason, error) {
	wasConfined := false
	if confiner := s.confiner(); confiner != nil {
		_, confined, err := confiner.Sandbox(ctx, run.ID)
		if err != nil {
			return "", err
		}
		wasConfined = confined
	}
	keys := []domain.RunID{run.ID}
	for _, extra := range run.Extras {
		keys = append(keys, extra.Key)
	}
	for _, key := range keys {
		kept, err := s.cfg.Git.KeptCheckoutOf(key)
		if err != nil {
			return "", fmt.Errorf("read the checkout of %s: %w", key, err)
		}
		switch {
		case !kept.Kept:
			continue
		case kept.VM:
			if !kept.Confined {
				return reason.CheckoutCredential, nil
			}
			continue
		}
		held, redirects, err := checkoutUnconfinable(kept.Path)
		if err != nil {
			return "", fmt.Errorf("read the checkout of %s: %w", key, err)
		}
		if held || redirects && !wasConfined {
			return reason.CheckoutCredential, nil
		}
	}
	return "", nil
}

// checkoutUnconfinable reports whether the checkout's git configuration
// holds a credential or cannot be read, and whether it redirects a push or
// fetch.
func checkoutUnconfinable(checkout string) (held, redirects bool, err error) {
	root, err := os.OpenRoot(checkout)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = root.Close() }()
	found, redirected, err := credscan.CheckoutConfig(root)
	if _, unreadable := errors.AsType[*credscan.Unreadable](err); unreadable {
		return true, false, nil
	}
	return len(found) > 0, len(redirected) > 0, err
}
