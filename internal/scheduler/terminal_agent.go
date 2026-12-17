package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// agentNotRunningReason leads the reason of a Standard session parked
// because its terminal runs a login shell and not the agent.
const agentNotRunningReason = domain.AgentNotRunningReasonPrefix

const terminalReadTimeout = 10 * time.Second

// shellWake marks the context of a wake whose caller starts the agent
// itself: a Standard session it starts from its disk boots a login shell.
type shellWake struct{}

// conversationReturns reports whether Cloudfield can bring the conversation
// a Standard session of agent records back by itself, and why not: the
// agent has a resume command, session is an id that command takes, and the
// conversation is not lost, as wentWithSandbox finds it for a session whose
// sandbox is gone.
func conversationReturns(profile harness.Profile, agent, session string, lost bool) (bool, string) {
	switch {
	case session == "":
		return false, "no conversation was recorded"
	case lost:
		return false, "the conversation was kept in this Isolated session's own copy of the home, which went with its sandbox"
	case len(profile.ResumeArgs) == 0:
		return false, "Cloudfield has no resume command for " + agent
	case !domain.ValidAgentSessionID(session):
		return false, "the recorded conversation id is not one a command takes"
	}
	return true, ""
}

// wentWithSandbox reports whether the conversation of run's agent lasts
// only as long as the sandbox it ran in: an Isolated session's agent writes
// its own copy of the home, which goes with the sandbox, so only a store on
// the session's own VM disk outlives it.
func (s *Scheduler) wentWithSandbox(run *domain.Run, profile harness.Profile) bool {
	return run.Permission == domain.PermissionIsolated && (len(profile.ConversationFiles) > 0 || len(profile.VMState) == 0 || !s.sessionVMs())
}

// forgetLost clears the conversation old that entry records once it went
// with the session's sandbox. The timeline holds the id from the moment the
// record no longer does.
func (s *Scheduler) forgetLost(ctx context.Context, entry *supervised, run *domain.Run, old string) error {
	if err := s.cfg.Store.SetRunAgentSession(ctx, run.ID, ""); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote,
		"conversation "+old+" is gone: it was kept in this Isolated session's own copy of the home, which went with its sandbox")
	if err := s.acp.persist(entry, func() { entry.agentSessionID, entry.conversationLeft = "", true }); err != nil {
		return fmt.Errorf("clear the recorded conversation: %w", err)
	}
	return nil
}

// terminalBoot chooses what the terminal of run's Standard session runs in
// a sandbox that starts with none of its processes, a VM started from its
// disks or a sandbox built anew. argv is the agent's command on the
// conversation the session records, when Cloudfield can bring that back
// (conversationReturns), with no message: a person's message held for the
// session is typed once the agent settles. open is what that command gives
// in the brief's slot, which the caller finishes once the command started. Otherwise argv is nil and shell
// is the line a login shell shows in the agent's place, and entry's record
// says why no agent runs. A conversation that went with the sandbox entry
// no longer has is cleared from the record first.
func (s *Scheduler) terminalBoot(ctx context.Context, entry *supervised, run *domain.Run, profile harness.Profile) (argv []string, open *standardOpen, shell string, err error) {
	s.mu.Lock()
	session, rebuilt := cmp.Or(entry.agentSessionID, run.HarnessSessionID), entry.noSandbox()
	s.mu.Unlock()
	lost := rebuilt && s.wentWithSandbox(run, profile)
	returns, why := conversationReturns(profile, run.Harness, session, lost)
	if lost && session != "" {
		if err = s.forgetLost(ctx, entry, run, session); err != nil {
			return nil, nil, "", err
		}
		session = ""
	}
	if ctx.Value(shellWake{}) != nil {
		returns, why = false, "a new conversation was asked for"
	}
	if !returns {
		s.mu.Lock()
		entry.idleWake = false
		s.mu.Unlock()
		s.setConversationError(entry, why, false)
		return nil, nil, shellNotice(run.Harness, session, why), nil
	}
	if open, err = s.openStandard(ctx, run, profile); err != nil {
		return nil, nil, "", err
	}
	return profile.ResumeCommand(session, "", run.Model, run.Effort), open, "", nil
}

// shellNotice is the line the supervisor prints above the login shell of a
// Standard session that boots with no agent.
func shellNotice(agent, session, why string) string {
	notice := "no agent was started: " + why + "."
	if domain.ValidAgentSessionID(session) {
		notice += " The recorded conversation is " + session + "."
	}
	return notice + " " + agent + "'s own resume command opens earlier conversations."
}

// recordedConversation is entry's row, its agent's profile and the
// conversation id the agent last reported.
func (s *Scheduler) recordedConversation(ctx context.Context, entry *supervised) (*domain.Run, harness.Profile, string, error) {
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return nil, harness.Profile{}, "", fmt.Errorf("load session: %w", err)
	}
	profile, _, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return nil, harness.Profile{}, "", err
	}
	s.mu.Lock()
	session := cmp.Or(entry.agentSessionID, run.HarnessSessionID)
	s.mu.Unlock()
	return run, profile, session, nil
}

// agentStarted stamps a start of entry's agent command by the server. Its
// terminal takes no typed input until the command has run for the settle
// time.
func (s *Scheduler) agentStarted(entry *supervised) {
	s.mu.Lock()
	entry.agentStartedAt = time.Now()
	s.mu.Unlock()
}

// syncTerminal brings the record of a Standard session in step with what
// its terminal runs, as the supervisor's state file says now, and reports
// whether that is the agent's command. A shell sets "agent not running"
// with its reason, parks the session as needing attention and closes the
// agent's open requests. The agent's command clears it and hands on the
// messages held meanwhile. It fails, changing nothing, where the terminal
// cannot be read or is about to be replaced: a session that is not
// Standard, is switching mode, moving account or ending, or whose sandbox
// does not run. Caller holds entry.lifecycleMu.
func (s *Scheduler) syncTerminal(ctx context.Context, entry *supervised) (bool, error) {
	s.mu.Lock()
	cid, recorded, agent := entry.containerID, entry.conversationErr, entry.harness
	var unread string
	switch {
	case s.runs[entry.runID] != entry || cid == "" || entry.status.Terminal() || entry.destroyPending || entry.exitObserved:
		unread = "the session has no live sandbox"
	case entry.launchMode != domain.LaunchTUI || entry.spare != nil:
		unread = "the session is not Standard"
	case entry.switching != "":
		unread = "the session is switching mode"
	case entry.moving || entry.finalizing:
		unread = "the session is moving account or ending"
	case entry.paused || entry.sleeping || !entry.asleepSince.IsZero():
		unread = "the session is paused or asleep"
	}
	s.mu.Unlock()
	if unread != "" {
		return false, fmt.Errorf("the agent's terminal is not read: %s", unread)
	}
	readCtx, cancel := context.WithTimeout(ctx, terminalReadTimeout)
	state, err := s.supervisorState(readCtx, cid)
	cancel()
	if err != nil {
		return false, fmt.Errorf("read what the agent's terminal runs: %w", err)
	}
	if agentRuns(state) {
		if recorded != "" {
			s.setConversationError(entry, "", false)
			// An agent that reports nothing before its first prompt would
			// leave the row saying it is not running.
			if err := s.reportAgentStateIf(ctx, entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, func(e *supervised) bool {
				return strings.HasPrefix(e.agentReport.Reason, agentNotRunningReason)
			}); err != nil {
				slog.Warn("scheduler: report the started agent idle", "run", entry.runID, "error", err)
			}
		}
		s.unpark(entry.runID)
		return true, nil
	}
	returns, whyNot := false, ""
	if _, profile, session, loadErr := s.recordedConversation(ctx, entry); loadErr != nil {
		slog.Warn("scheduler: read whether the session's conversation can be brought back", "run", entry.runID, "error", loadErr)
	} else {
		returns, whyNot = conversationReturns(profile, agent, session, false)
	}
	// A reason recorded with no exit, as a boot's, is whole as it stands.
	why := recorded
	if code, exited := agentExit(state); exited {
		why = fmt.Sprintf("the agent exited with code %d", code)
	} else if why == "" {
		why = "the terminal runs a shell"
	} else {
		whyNot = ""
	}
	if whyNot != "" {
		why += "; " + whyNot
	}
	s.setConversationError(entry, why, returns)
	if err := s.ReportAgentState(ctx, entry.runID, agentstatus.Report{
		State: agentstatus.Idle, Reason: agentNotRunningReason + why, SessionEnd: true,
		InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}},
	}); err != nil {
		slog.Warn("scheduler: report that the agent is not running", "run", entry.runID, "error", err)
	}
	return false, nil
}

// syncTerminalNow is syncTerminal for a caller that does not hold entry's
// lifecycle lock.
func (s *Scheduler) syncTerminalNow(ctx context.Context, entry *supervised) (bool, error) {
	if err := entry.lockLifecycle(ctx); err != nil {
		return false, err
	}
	defer entry.lifecycleMu.Unlock()
	return s.syncTerminal(ctx, entry)
}

// TerminalChanged is the supervisor of run's terminal saying its agent's
// command exited. The call carries nothing: the server reads the terminal
// itself, off the caller's path, which the supervisor does not wait for.
// Any process in the sandbox can make the call, so a session has one reader
// at most: a call while it waits for the session's lifecycle lock adds
// nothing, and calls while it reads make it read once more.
func (s *Scheduler) TerminalChanged(_ context.Context, run domain.RunID) error {
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil {
		s.mu.Unlock()
		return fmt.Errorf("scheduler: terminal report for %s: the session has no live sandbox", run)
	}
	reading := entry.terminalReading
	entry.terminalReading, entry.terminalChanged = true, true
	s.mu.Unlock()
	if reading {
		return nil
	}
	s.goMove(func() {
		for {
			if err := entry.lockLifecycle(s.superCtx); err != nil {
				return
			}
			s.mu.Lock()
			entry.terminalChanged = false
			s.mu.Unlock()
			_, err := s.syncTerminal(s.superCtx, entry)
			entry.lifecycleMu.Unlock()
			if err != nil {
				slog.Info("scheduler: read a terminal whose agent exited", "run", run, "error", err)
			}
			s.mu.Lock()
			again := entry.terminalChanged
			entry.terminalReading = again
			s.mu.Unlock()
			if !again {
				return
			}
		}
	})
	return nil
}

// agentNotRunning reports a Standard session whose record says its terminal
// runs a shell.
func (s *Scheduler) agentNotRunning(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.shellLocked()
}

// shellLocked reports a Standard session whose record says its terminal
// runs a shell. The caller must hold s.mu.
func (e *supervised) shellLocked() bool {
	return e.launchMode == domain.LaunchTUI && e.conversationErr != ""
}

// takesTyped reports whether entry's terminal may take typed input now. For
// a Standard session it waits until the agent's command has run for the
// settle time since the server last started it, then reads the supervisor's
// state: only the agent's command takes it. A read that disagrees with the
// record brings the record in step first. A paused sandbox cannot be read
// and cannot change, so its record answers. The caller must not hold
// entry.lifecycleMu.
func (s *Scheduler) takesTyped(ctx context.Context, entry *supervised) (bool, error) {
	if standard, err := s.settleTyped(ctx, entry); err != nil || !standard {
		return !standard, err
	}
	runs, agrees, err := s.readTyped(ctx, entry)
	if err != nil || agrees {
		return runs, err
	}
	return s.syncTerminalNow(ctx, entry)
}

// settleTyped reports whether entry is a Standard session and, for one,
// waits until the agent's command has run for the settle time since the
// server last started it.
func (s *Scheduler) settleTyped(ctx context.Context, entry *supervised) (bool, error) {
	s.mu.Lock()
	standard := entry.launchMode == domain.LaunchTUI
	wait := time.Until(entry.agentStartedAt.Add(s.cfg.agentSettle))
	s.mu.Unlock()
	if !standard || wait <= 0 {
		return standard, nil
	}
	select {
	case <-ctx.Done():
		return true, fmt.Errorf("wait for the agent to start: %w", ctx.Err())
	case <-time.After(wait):
		return true, nil
	}
}

// readTyped reads whether the agent's command runs in entry's terminal, and
// whether the record agrees. It takes no lock but s.mu, briefly.
func (s *Scheduler) readTyped(ctx context.Context, entry *supervised) (runs, agrees bool, err error) {
	s.mu.Lock()
	cid, paused, shell := entry.containerID, entry.paused, entry.conversationErr != ""
	s.mu.Unlock()
	if paused {
		return !shell, true, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, terminalReadTimeout)
	state, err := s.supervisorState(readCtx, cid)
	cancel()
	if err != nil {
		return false, false, fmt.Errorf("read what the agent's terminal runs: %w", err)
	}
	runs = agentRuns(state)
	return runs, runs != shell, nil
}

// heldWriteWithin bounds the time from the read that saw the agent's
// command run to the start of a held prompt's write. The supervisor drains
// the terminal's input for at least drainQuiet once the agent exits, so a
// write that starts sooner reaches the agent or the drain, never the shell
// that follows.
const heldWriteWithin = drainQuiet - 250*time.Millisecond

// screenTakes reads whether entry's terminal takes a held prompt typed now:
// the agent's command runs and has run for the settle time, the terminal
// printed nothing for as long, the agent shows no question or request for
// an answer, and the session is not paused, asleep, starting, switching
// mode, moving or ending; a Codex terminal's app-server has its thread. A
// line typed within 1.5 s of output can stay unsent, as typedWakeQuietOutput
// says. stale says the supervisor's state disagrees with the record. It
// takes no lock but s.mu, briefly.
func (s *Scheduler) screenTakes(ctx context.Context, entry *supervised) (takes, stale bool, err error) {
	s.mu.Lock()
	rests := entry.restsLocked()
	started, appServer, run := entry.agentStartedAt, entry.appServer, entry.runID
	s.mu.Unlock()
	if !rests || time.Since(started) < s.cfg.agentSettle {
		return false, false, nil
	}
	if out, _ := s.cfg.PTY.LastOutput(ptyhost.RunSession(run)); time.Since(out) < s.cfg.agentSettle {
		return false, false, nil
	}
	if appServer && s.appServer.connected(run) == nil {
		return false, false, nil
	}
	runs, agrees, err := s.readTyped(ctx, entry)
	return runs && agrees, err == nil && !agrees, err
}

// heldTakes is screenTakes for run's live session, which brings the record
// in step with a terminal that disagrees with it.
func (s *Scheduler) heldTakes(run domain.RunID) (bool, error) {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return false, nil
	}
	takes, stale, err := s.screenTakes(s.superCtx, entry)
	if stale {
		_, err = s.syncTerminalNow(s.superCtx, entry)
	}
	return takes, err
}

// restsLocked reports a Standard session whose record lets its terminal take
// a held prompt. The caller must hold s.mu.
func (e *supervised) restsLocked() bool {
	return e.launchMode == domain.LaunchTUI && e.conversationErr == "" && !e.gone && e.starting == nil &&
		!e.paused && !e.sleeping && e.asleepSince.IsZero() && e.switching == "" && e.switchIntent == nil &&
		!e.moving && !e.finalizing && !e.killRequested && !e.endingLocked() && !e.atPrompt()
}

// ControlHeldError refuses a start of a Standard session's agent while
// Holder, a member other than the caller, controls the session: the start
// ends the login shell its terminal runs, which may be theirs.
type ControlHeldError struct{ Holder domain.MemberID }

func (e *ControlHeldError) Error() string {
	return "session control is held by " + string(e.Holder)
}

// A fresh start leaves the previous ID available for Resume. Side questions
// must not use it, or context from before the start, even across a restart.
// Immutable once published; an agent that never reports still has a cutoff.
type standardSideBoundary struct {
	Since    time.Time `json:"since"`
	Previous string    `json:"previous,omitempty"`
}

// standardSideConversation returns the earliest context to include and
// whether the caller's row names the current Standard conversation. Check
// the live ID too: a report updates it before the row is written.
func (s *Scheduler) standardSideConversation(run domain.RunID, session string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.launchMode != domain.LaunchTUI {
		return time.Time{}, false
	}
	current := session != "" && session == entry.agentSessionID
	if b := entry.sideBoundary; b != nil {
		return b.Since, current && session != b.Previous
	}
	return time.Time{}, current
}

// startAgent starts entry's Standard agent in place of the login shell its
// terminal runs: on the conversation the session records, or, anew, on a
// new one, which the record follows once that agent reports its own. It is
// refused while the agent runs, while a member other than actor controls
// the session, and while a program other than a shell holds the terminal's
// foreground, which the start would end. A start that
// fails leaves the shell and the recorded conversation. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) startAgent(ctx context.Context, entry *supervised, actor domain.MemberID, anew bool) error {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return fmt.Errorf("%w: starting the agent needs the session directory, and coordination is not configured", ErrInvalidTransition)
	}
	runs, err := s.syncTerminal(ctx, entry)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrInvalidTransition, err)
	case runs:
		return fmt.Errorf("%w: the agent is running", ErrInvalidTransition)
	}
	if s.cfg.Control != nil {
		// Control taken after this is not seen, as after a mode switch's.
		if err = s.cfg.Control.AdmitSnapshot(string(entry.runID), func(holder control.Snapshot, held bool) error {
			if held && holder.MemberID != actor {
				return &ControlHeldError{Holder: holder.MemberID}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	run, profile, session, err := s.recordedConversation(ctx, entry)
	if err != nil {
		return err
	}
	fresh, _, _, err := s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, domain.LaunchTUI, false, "", run.Model, run.Effort)
	if err != nil {
		return err
	}
	if returns, why := conversationReturns(profile, run.Harness, session, false); !anew && !returns {
		return fmt.Errorf("%w: %w: %s; start a new conversation instead", ErrInvalidTransition, errNoReturn, why)
	}
	s.mu.Lock()
	cid, home := entry.containerID, entry.home
	s.mu.Unlock()
	job, err := s.terminalJob(ctx, cid)
	switch {
	case err != nil:
		return err
	case job != "":
		return fmt.Errorf("%w: %s runs in the agent's terminal, and starting the agent would end it; quit it there first", ErrInvalidTransition, job)
	}
	if err = s.checkMountedCodex(ctx, run, cid, home); err != nil {
		return err
	}
	sw := modeSwitch{s: s, c: c, entry: entry, run: run, profile: profile, cid: cid, session: session}
	open, nonce, reporter, idleWake, err := sw.writeTerminal(ctx, func(model, effort string) []string {
		if anew {
			return fresh
		}
		return profile.ResumeCommand(session, "", model, effort)
	})
	var prior *standardSideBoundary
	if err == nil && anew {
		// Fence the old ID before the supervisor can start the agent. Its
		// first report can arrive during swapChild, as can a server restart.
		s.mu.Lock()
		prior = entry.sideBoundary
		next := entry.sidecar()
		next.SideBoundary = &standardSideBoundary{Since: time.Now().UTC(), Previous: cmp.Or(entry.agentSessionID, session)}
		if err = s.writeSidecar(next); err == nil {
			entry.sideBoundary = next.SideBoundary
		}
		s.mu.Unlock()
	}
	startingFresh := err == nil && anew
	if err == nil {
		// A caller that leaves once the supervisor has its signal must
		// not leave the record saying the shell still runs. The swap and
		// the reads after it bound themselves.
		ctx = context.WithoutCancel(ctx)
		if anew {
			// Before the agent can report its own conversation, which the
			// record then follows.
			note := "started a new conversation"
			if session != "" {
				note += "; the earlier one was " + session
			}
			s.publishTimeline(ctx, run.WorkspaceID, run.ID, actor, events.TimelineNote, note)
		}
		s.agentStarted(entry)
		err = s.swapChild(ctx, cid, nonce, tuiSettle)
	}
	s.finishStandard(ctx, entry, open, err)
	if err != nil {
		// A lost swap acknowledgement can leave the new agent running.
		// Only undo the boundary when we know the shell is still there.
		if runs, syncErr := s.syncTerminal(ctx, entry); syncErr != nil {
			slog.Warn("scheduler: read the terminal after the agent failed to start", "run", entry.runID, "error", syncErr)
		} else if !runs && startingFresh {
			if werr := s.acp.persist(entry, func() { entry.sideBoundary = prior }); werr != nil {
				slog.Warn("scheduler: restore the previous conversation boundary", "run", entry.runID, "error", werr)
			}
		}
		return err
	}
	s.mu.Lock()
	entry.reporter, entry.idleWake = reporter, idleWake
	if b := entry.sideBoundary; !anew && b != nil && b.Previous == session {
		// Resume explicitly reopened the retained conversation.
		entry.sideBoundary = &standardSideBoundary{Since: b.Since}
	}
	// The started agent's wake is first tried now.
	entry.parkedSince, entry.owedWake = time.Now().UTC(), ""
	appServer := entry.appServer
	werr := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if werr != nil {
		slog.Warn("scheduler: record the started agent", "run", entry.runID, "error", werr)
	}
	if appServer {
		s.appServer.connect(entry, nil)
	}
	if _, err := s.syncTerminal(ctx, entry); err != nil {
		return fmt.Errorf("the agent started, but its terminal was not read: %w", err)
	}
	return nil
}
