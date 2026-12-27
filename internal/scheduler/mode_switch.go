package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

var ErrNotSwitchable = errors.New("scheduler: this agent cannot move a running session between Standard and Enhanced")

var (
	ErrSessionNotReported  = fmt.Errorf("%w: the agent has not reported its conversation yet; it does on its first turn", ErrInvalidTransition)
	ErrAdapterNotInstalled = fmt.Errorf("%w: the agent's ACP server is not installed; install it with Enhanced selected on the Agents page", ErrInvalidTransition)
)

var ErrSwitching = errors.New("scheduler: the session is switching agents or modes, or unwinding its conversation")

// tuiSettle is how long a resumed terminal must keep running for a switch to
// Standard to count: a CLI that cannot resume the session exits at once.
const tuiSettle = 3 * time.Second

func modeName(mode domain.LaunchMode) string {
	if mode == domain.LaunchACP {
		return "Enhanced"
	}
	return "Standard"
}

// Switching is the mode run is switching to, "" for none.
func (s *Scheduler) Switching(run domain.RunID) domain.LaunchMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	// An unwind claims the switch and keeps the mode.
	if entry := s.runs[run]; entry != nil && (entry.switching != entry.launchMode || entry.switchTarget != "") {
		return entry.switching
	}
	return ""
}

func (s *Scheduler) AgentSwitchable(ctx context.Context, member, account domain.MemberID, harnessName string) (bool, error) {
	profile, _, err := s.launchProfile(ctx, member, account, harnessName)
	if err != nil {
		return false, err
	}
	return profile.Capabilities.ModeSwitch, nil
}

// SwitchMode moves a live run's agent between its terminal (tui) and its ACP
// server (acp) inside the same container, resuming the agent's session.
// admit calls begin, which claims the run for the switch, under the caller's
// authorization. A failed switch puts the previous mode's driver back and
// returns the real error.
func (s *Scheduler) SwitchMode(ctx context.Context, run domain.RunID, actor domain.MemberID, mode domain.LaunchMode, admit func(begin func() error) error) error {
	if mode != domain.LaunchTUI && mode != domain.LaunchACP {
		return fmt.Errorf("%w: a session switches to tui or acp, not %q", ErrInvalidTransition, mode)
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	profile, argvs, err := s.launchProfile(ctx, r.HomeMember(), r.AccountMember(), r.Harness)
	if err != nil {
		return err
	}
	if !profile.Capabilities.ModeSwitch {
		return fmt.Errorf("%w: %s", ErrNotSwitchable, r.Harness)
	}
	if mode == domain.LaunchACP && s.cfg.Homes != nil {
		installed, lookErr := s.adapterInstalled(r.HomeMember(), r.AccountMember(), profile, argvs)
		if lookErr != nil {
			return fmt.Errorf("look for the agent's ACP server: %w", lookErr)
		}
		if !installed {
			return ErrAdapterNotInstalled
		}
	}
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return fmt.Errorf("%w: switching needs the session directory, and coordination is not configured", ErrInvalidTransition)
	}
	s.mu.Lock()
	entry := s.runs[run]
	var refusal error
	if entry != nil {
		refusal = entry.noSandboxRefusal()
		noteUseLocked(entry, time.Now().UTC())
	}
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: the session has no live sandbox", ErrInvalidTransition)
	}
	// Answered before the wait for the lock a build holds.
	if refusal != nil {
		return refusal
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return err
	}
	defer entry.lifecycleMu.Unlock()
	var from domain.LaunchMode
	var session string
	var cid runtime.ID
	err = admit(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if refusal := s.switchableLocked(entry, mode); refusal != nil {
			return refusal
		}
		if entry.harness != r.Harness {
			return fmt.Errorf("%w: the session changed agents; switch modes again", ErrInvalidTransition)
		}
		session = entry.agentSessionID
		if session == "" {
			session = r.HarnessSessionID
		}
		switch {
		case session == "":
			return ErrSessionNotReported
		case !domain.ValidAgentSessionID(session):
			return fmt.Errorf("%w: the agent's conversation id %q cannot be resumed", ErrInvalidTransition, session)
		}
		from, cid = entry.launchMode, entry.containerID
		entry.switching = mode
		return nil
	})
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	s.publishMode(ctx, entry, actor, events.RunModePayload{Mode: mode, Previous: from, Switching: mode, Reason: "Switching to " + modeName(mode) + "…"})
	sw := modeSwitch{s: s, c: c, entry: entry, run: r, profile: profile, cid: cid, session: session}
	// Before anything changes, so that a switch that cannot find the
	// supervisor stops neither agent; the swap looks again. Then, before
	// either agent stops: a context file that cannot be taken out refuses the
	// switch with the session as it was. The new mode's open writes it again.
	err = s.findSupervisor(ctx, cid)
	unchanged := errors.As(err, new(noSupervisorError))
	// Only Enhanced can add server credentials at exec time. Never copy
	// a value missing from the sandbox into the next-command script.
	if err == nil && mode == domain.LaunchTUI && entry.adapterHarness != "" {
		var info runtime.ContainerInfo
		info, err = s.cfg.Runtime.Inspect(ctx, cid)
		if err == nil {
			for _, name := range profile.EnvPassthrough {
				if os.Getenv(name) != "" && runtime.EnvValue(info.Env, name) == "" {
					err = fmt.Errorf("%w: the terminal cannot inherit %s after switching agents; launch a Standard session instead", ErrInvalidTransition, name)
					break
				}
			}
		}
	}
	if err == nil {
		err = s.removeContext(run)
	}
	switch {
	case err != nil:
	case mode == domain.LaunchTUI:
		err = sw.toStandard(ctx)
	default:
		err = sw.toEnhanced(ctx)
	}
	s.mu.Lock()
	entry.switching = ""
	now := entry.launchMode
	s.mu.Unlock()
	if err == nil {
		s.refusalsOver(entry)
	}
	if now == domain.LaunchACP {
		s.acp.wakeIdle(run)
	} else if _, syncErr := s.syncTerminal(ctx, entry); syncErr != nil {
		// A wait for the Enhanced agent to open the conversation ended
		// with it: the terminal opens it with its own command, or runs a
		// shell and says so.
		slog.Warn("scheduler: read the terminal after the switch", "run", run, "error", syncErr)
	}
	s.unpark(run)
	done := events.RunModePayload{Mode: now, Previous: from}
	if err != nil {
		err = fmt.Errorf("switch to %s: %w", modeName(mode), err)
		if unchanged {
			// A sentence a person reads first, so capitalised, which an
			// error string may not be.
			err = fmt.Errorf("%s Detail: %w", "The mode was not switched: Cloudfield could not find this session's supervisor process. The session keeps running in its current mode.", err)
		}
		done.Reason = err.Error()
	}
	s.publishMode(ctx, entry, actor, done)
	return err
}

func (s *Scheduler) switchableLocked(entry *supervised, mode domain.LaunchMode) error {
	if err := s.agentReplaceableLocked(entry, "switch modes"); err != nil {
		return err
	}
	switch {
	case !entry.launchMode.Interactive():
		return fmt.Errorf("%w: a background session cannot switch modes", ErrInvalidTransition)
	case entry.launchMode == mode:
		return fmt.Errorf("%w: the session is already %s", ErrInvalidTransition, modeName(mode))
	case entry.coordDir == "":
		return fmt.Errorf("%w: the session has no session directory for its supervisor to read", ErrInvalidTransition)
	}
	return nil
}

// agentReplaceableLocked refuses to do what, which stops entry's agent and
// starts it again, on a session whose sandbox does not run it.
func (s *Scheduler) agentReplaceableLocked(entry *supervised, what string) error {
	switch {
	case s.runs[entry.runID] == entry && entry.noSandbox():
		return entry.noSandboxRefusal()
	case s.runs[entry.runID] != entry || entry.containerID == "" || entry.destroyPending ||
		entry.finalizing || entry.exitObserved || entry.killRequested:
		return fmt.Errorf("%w: the session's sandbox is not live", ErrInvalidTransition)
	case entry.status != domain.RunRunning && entry.status != domain.RunNeedsAttention:
		return fmt.Errorf("%w: the session is %s", ErrInvalidTransition, entry.status)
	case entry.sharedVMRefusalLocked(what) != "":
		return fmt.Errorf("%w: %s", ErrInvalidTransition, entry.sharedVMRefusalLocked(what))
	case entry.paused:
		return fmt.Errorf("%w: the session is paused; resume it first", ErrInvalidTransition)
	}
	return nil
}

func (s *Scheduler) publishMode(ctx context.Context, entry *supervised, actor domain.MemberID, payload events.RunModePayload) {
	s.publish(ctx, events.Event{WorkspaceID: entry.workspaceID, RunID: entry.runID, ActorID: actor, Payload: payload})
}

// The caller of a modeSwitch method holds the run's lifecycleMu.
type modeSwitch struct {
	s       *Scheduler
	c       *coordination
	entry   *supervised
	run     *domain.Run
	profile harness.Profile
	cid     runtime.ID
	session string
}

func (m modeSwitch) toStandard(ctx context.Context) error {
	// The adapter stops first so the composer cannot change the model after
	// writeTerminal reads it.
	if err := m.s.acp.stopAdapter(ctx, m.entry.runID); err != nil {
		return errors.Join(err, m.reopenEnhanced(ctx))
	}
	// A terminal that never started leaves the agent Enhanced, on the
	// pack it had before the switch. The notice is owed before the
	// rollback records its own pack, which inherits it or, reaching the
	// agent, retires it.
	open, nonce, reporter, idleWake, err := m.writeTerminal(ctx, m.resume)
	back := func(err error, restore func(context.Context) error) error {
		m.s.finishStandard(ctx, m.entry, open, err)
		m.s.reopenNotice(ctx, open)
		return errors.Join(err, restore(ctx))
	}
	if err != nil {
		return back(err, m.reopenEnhanced)
	}
	intent := switchIntent{Mode: domain.LaunchTUI, Nonce: nonce, Reporter: reporter, IdleWake: idleWake, AppServer: m.profile.Capabilities.Steer}
	if err = m.recordIntent(&intent); err != nil {
		return back(err, m.reopenEnhanced)
	}
	m.s.agentStarted(m.entry)
	if err = m.s.swapChild(ctx, m.cid, nonce, tuiSettle); err != nil {
		return back(err, m.restoreEnhanced)
	}
	m.s.acp.switchNotice(m.entry.runID, "info", "Switched to Standard",
		"The conversation continues in the agent's terminal and is not recorded here until the session switches back to Enhanced.")
	err = m.s.commitMode(ctx, m.entry, intent)
	m.s.acp.ended(m.entry.runID)
	if intent.AppServer {
		m.s.appServer.connect(m.entry, nil)
	}
	// After commitMode: a pack deferred to the hold's release is given
	// only to a session already Standard.
	m.s.finishStandard(ctx, m.entry, open, nil)
	if err != nil {
		return err
	}
	if err := m.s.ReportAgentState(ctx, m.entry.runID, agentstatus.Report{
		State: agentstatus.Idle, Reason: agentstatus.ReasonIdle,
		InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}},
	}); err != nil {
		slog.Warn("scheduler: report the switched run idle", "run", m.entry.runID, "error", err)
	}
	return nil
}

func (m modeSwitch) toEnhanced(ctx context.Context) error {
	nonce, err := m.writeShell()
	if err != nil {
		return err
	}
	intent := switchIntent{Mode: domain.LaunchACP, Nonce: nonce, Reporter: harness.ReporterFull}
	if err := m.recordIntent(&intent); err != nil {
		return err
	}
	if err := m.s.swapChild(ctx, m.cid, nonce, 0); err != nil {
		return errors.Join(fmt.Errorf("stop the agent's terminal: %w", err), m.restoreStandard(ctx))
	}
	m.s.acp.switchNotice(m.entry.runID, "info", acphost.SwitchedFromStandard,
		"Turns the agent took in its terminal are not shown here.")
	if err := m.s.acp.openRestored(ctx, m.entry, openSwitch); err != nil {
		m.s.acp.switchNotice(m.entry.runID, "error", "Switch to Enhanced failed", err.Error())
		return errors.Join(err, m.restoreStandard(ctx))
	}
	m.s.appServer.disconnect(m.entry.runID)
	return m.s.commitMode(ctx, m.entry, intent)
}

// restoreEnhanced and restoreStandard keep the switch's intent until the
// swap back is confirmed: a swap that failed may still have happened.
func (m modeSwitch) restoreEnhanced(ctx context.Context) error {
	nonce, err := m.writeShell()
	if err == nil {
		err = m.s.swapChild(ctx, m.cid, nonce, 0)
	}
	if err != nil {
		err = fmt.Errorf("start the login shell: %w", err)
	} else {
		err = m.recordIntent(nil)
	}
	return errors.Join(err, m.reopenEnhanced(ctx))
}

// reopenEnhanced restores the session the adapter had. A restore that fails
// leaves the Enhanced session failed, as an adapter crash would.
func (m modeSwitch) reopenEnhanced(ctx context.Context) error {
	m.s.acp.connect(ctx, m.entry, openSwitch)
	if _, err := m.s.acp.live(ctx, m.entry.runID); err != nil {
		return fmt.Errorf("restore the Enhanced agent's conversation: %w", err)
	}
	return nil
}

func (m modeSwitch) restoreStandard(ctx context.Context) error {
	open, nonce, _, _, err := m.writeTerminal(ctx, m.resume)
	if err == nil {
		m.s.agentStarted(m.entry)
		err = m.s.swapChild(ctx, m.cid, nonce, tuiSettle)
	}
	m.s.finishStandard(ctx, m.entry, open, err)
	if err != nil {
		return fmt.Errorf("restore the agent's terminal: %w", err)
	}
	return m.recordIntent(nil)
}

// recordIntent persists the child swap about to happen, so a server that
// stops before commitMode can tell which mode the container ended up in.
func (m modeSwitch) recordIntent(intent *switchIntent) error {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	previous := m.entry.switchIntent
	m.entry.switchIntent = intent
	if intent != nil && intent.Mode == domain.LaunchTUI {
		// From here the agent's terminal may take turns the item log
		// does not show.
		m.entry.ownConversation = ""
	}
	if err := m.s.writeSidecar(m.entry.sidecar()); err != nil {
		m.entry.switchIntent = previous
		return fmt.Errorf("persist the switch: %w", err)
	}
	return nil
}

// resume is the command that reopens the session's conversation in the
// agent's terminal.
func (m modeSwitch) resume(model, effort string) []string {
	return m.profile.ResumeCommand(m.session, "", model, effort)
}

// writeTerminal writes the next-command file that runs argv, given the
// session's model and effort, as its Standard agent. It returns the open
// whose pack the terminal's command carries, which the caller finishes once
// that command started or failed, even when writeTerminal fails, the
// next-command file's nonce, the reporter the command gives the run and
// whether it loads an idle wake.
func (m modeSwitch) writeTerminal(ctx context.Context, argv func(model, effort string) []string) (*standardOpen, string, harness.Reporter, bool, error) {
	current, err := m.s.cfg.Store.GetRun(ctx, m.entry.runID)
	if err != nil {
		return nil, "", 0, false, fmt.Errorf("load the session's model: %w", err)
	}
	tui := *current
	tui.Mode, tui.ACP = domain.LaunchTUI, false
	open, err := m.s.openStandard(ctx, &tui, m.profile)
	if err != nil {
		return nil, "", 0, false, err
	}
	nonce := rand.Text()
	unlock := m.s.lockPackFiles(m.entry.runID)
	var script []byte
	var files map[string][]byte
	var reporter harness.Reporter
	var idleWake bool
	if err = m.s.standingPack(ctx, open); err == nil {
		script, files, reporter, idleWake, err = m.terminalScript(ctx, open, nonce, argv(current.Model, current.Effort), current.Model)
	}
	if err == nil {
		files[coordtransport.NextCommandName] = script
		if err = m.c.writeFiles(m.entry.runID, files); err != nil {
			err = fmt.Errorf("write the agent's command: %w", err)
		}
	}
	unlock()
	if err != nil {
		return open, "", 0, false, err
	}
	return open, nonce, reporter, idleWake, nil
}

// terminalScript is the next-command script that runs argv as the session's
// Standard agent with the arguments and environment a launch gives it, the
// session directory files that launch reads, the reporter it gives the run
// and whether it loads an idle wake. It carries open's pack, resolved for
// its owner.
func (m modeSwitch) terminalScript(ctx context.Context, open *standardOpen, nonce string, argv []string, model string) ([]byte, map[string][]byte, harness.Reporter, bool, error) {
	base, err := m.s.harnessEnvironment(ctx, m.run, m.profile, model)
	if err != nil {
		return nil, nil, 0, false, err
	}
	dir := m.s.containerDir(ctx, m.cid)
	var native harness.NativeLaunch
	if m.c.enabled {
		if native, err = m.profile.PrepareNativeLaunch(dir, argv, base); err != nil {
			return nil, nil, 0, false, fmt.Errorf("prepare native coordination: %w", err)
		}
	}
	// As a launch: the terminal of an agent the server steers attaches to
	// its app-server.
	appServer := m.profile.Capabilities.Steer
	if appServer && m.c.enabled {
		native.IdleWake = true
		native.Env = map[string]string{coordtransport.ManagedHooksEnv: "1"}
	}
	tui := *m.run
	tui.Mode, tui.ACP = domain.LaunchTUI, false
	packed := open != nil && open.packed
	if packed {
		tui.MemberID = open.run.MemberID
	}
	instructions, err := m.s.launchInstructions(ctx, &tui, m.profile, native, m.s.containerCLI(ctx, m.cid), dir, packed, open.givenPack())
	if err != nil {
		return nil, nil, 0, false, err
	}
	launch, err := newCoordinationLaunch(m.c.enabled, dir, &tui, m.profile, native, instructions, true)
	if err != nil {
		return nil, nil, 0, false, err
	}
	// Workspace variables and secrets are already in the container.
	merged := maps.Clone(base)
	if err := harness.MergeEnv(merged, launch.env); err != nil {
		return nil, nil, 0, false, err
	}
	maps.Copy(merged, native.Env)
	env := make(map[string]string, len(launch.env)+len(native.Env))
	if m.entry.adapterHarness != "" {
		maps.Copy(env, m.profile.Env)
		env[coordtransport.HarnessEnv] = m.run.Harness
	}
	for key := range launch.env {
		env[key] = merged[key]
	}
	for key := range native.Env {
		env[key] = merged[key]
	}
	if appServer {
		argv = codexapp.LaunchCommand(m.s.containerServer(ctx, m.cid), launch.args, argv)
	} else {
		argv = append(argv, launch.args...)
	}
	return nextCommand(nonce, dir, native.Command(argv), env), maps.Clone(launch.files), launch.reporter, native.IdleWake, nil
}

func (m modeSwitch) writeShell() (string, error) {
	nonce := rand.Text()
	if err := m.c.writeFiles(m.entry.runID, map[string][]byte{coordtransport.NextCommandName: nextCommand(nonce, "", nil, nil)}); err != nil {
		return "", fmt.Errorf("write the shell command: %w", err)
	}
	return nonce, nil
}

// commitMode records the mode the container now runs. The intent stays until
// the run row holds the mode, so a restart retries a row that failed to save.
func (s *Scheduler) commitMode(ctx context.Context, entry *supervised, intent switchIntent) error {
	mode := intent.Mode
	acp := mode == domain.LaunchACP
	err := s.cfg.Store.SetRunMode(ctx, entry.runID, mode, acp)
	if err != nil {
		err = fmt.Errorf("record the session's mode: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.launchMode, entry.acp, entry.reporter, entry.idleWake, entry.appServer = mode, acp, intent.Reporter, intent.IdleWake, intent.AppServer
	// The new mode's wake is first tried now.
	entry.parkedSince, entry.owedWake = time.Now().UTC(), ""
	if err == nil {
		entry.switchIntent = nil
	}
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		err = errors.Join(err, fmt.Errorf("persist the session's mode: %w", werr))
	}
	return err
}

// settleSwitch finishes a mode switch the previous server process left
// between its child swap and commitMode: the container runs the target mode
// when the supervisor's state file names the swap's nonce. The caller holds
// the run's lifecycleMu.
func (s *Scheduler) settleSwitch(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	intent, cid := entry.switchIntent, entry.containerID
	s.mu.Unlock()
	if intent == nil {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, recoveryStepTimeout)
	state, err := s.supervisorState(readCtx, cid)
	cancel()
	if err != nil {
		slog.Warn("scheduler: read the run supervisor's state", "run", entry.runID, "error", err)
		return
	}
	if nonce, _, _ := strings.Cut(state, " "); nonce == intent.Nonce {
		if err := s.commitMode(ctx, entry, *intent); err != nil {
			slog.Warn("scheduler: finish an interrupted mode switch", "run", entry.runID, "error", err)
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.switchIntent = nil
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: clear an interrupted mode switch", "run", entry.runID, "error", err)
	}
}

// switchIntent is a mode switch whose child swap may have happened.
type switchIntent struct {
	Mode     domain.LaunchMode `json:"mode"`
	Nonce    string            `json:"nonce"`
	Reporter harness.Reporter  `json:"reporter,omitempty"`
	IdleWake bool              `json:"idle_wake,omitempty"`
	// AppServer: the terminal runs on Codex's app-server.
	AppServer bool `json:"app_server,omitempty"`
}

// The instruction argument's value in a next-command argv, plain and
// quoted. The script reads it from the session directory's
// InstructionArgName file as it runs, so the next-command file never
// holds it. NUL is in no argument.
const (
	instructionArgMarker       = "\x00instructions\x00"
	quotedInstructionArgMarker = "\x00instructions_quoted\x00"
)

// nextCommand is the supervisor's next-command file: "# <nonce>", then a
// script that runs argv with env, or nothing for a login shell. dir is
// the container path of the session directory. A value file that is
// missing gives empty instructions.
func nextCommand(nonce, dir string, argv []string, env map[string]string) []byte {
	var b strings.Builder
	b.WriteString("# " + nonce + "\n")
	if len(argv) == 0 {
		return []byte(b.String())
	}
	b.WriteString("unset " + strings.Join(envname.Names(coordtransport.EnhancedEnv), " ") + "\n")
	exports := maps.Clone(env)
	for key, value := range env {
		if slices.Contains(coordtransport.SessionEnv, key) {
			exports[envname.New(key)] = value
		}
	}
	for _, key := range slices.Sorted(maps.Keys(exports)) {
		b.WriteString("export " + key + "=" + shellquote.QuoteAlways(exports[key]) + "\n")
	}
	words := make([]string, len(argv))
	var read, quoted bool
	for i, arg := range argv {
		words[i] = shellquote.QuoteAlways(arg)
		for _, marker := range []string{instructionArgMarker, quotedInstructionArgMarker} {
			if before, after, ok := strings.Cut(arg, marker); ok {
				words[i] = shellquote.QuoteAlways(before) + `"$instructions"` + shellquote.QuoteAlways(after)
				read, quoted = true, quoted || marker == quotedInstructionArgMarker
			}
		}
	}
	if read {
		// printf keeps the value's trailing newlines from the substitution.
		b.WriteString("instructions=$(cat " + shellquote.QuoteAlways(path.Join(dir, coordtransport.InstructionArgName)) + " 2>/dev/null; printf x)\n")
		b.WriteString("instructions=${instructions%x}\n")
	}
	if quoted {
		b.WriteString(`[ -n "$instructions" ] || instructions='""'` + "\n")
	}
	b.WriteString("exec " + strings.Join(words, " ") + "\n")
	return []byte(b.String())
}
