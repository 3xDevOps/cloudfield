package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// fakeSupervisor answers the swap exec as the run supervisor would: it runs
// what the next-command file holds, which the test reads back as the bodies
// it ran ("" for a login shell).
type fakeSupervisor struct {
	coord *fakeCoordinator
	run   domain.RunID

	mu sync.Mutex
	// exitStatus, when set, is the status a resumed terminal exits with
	// as it starts.
	exitStatus string
	// hold, when set, keeps the swap exec waiting until it is closed.
	hold chan struct{}
	// held, when set, is sent to as a swap exec starts waiting on hold.
	held chan struct{}
	// faults fail the next swap execs in order: "down" before the swap
	// reaches the supervisor, "lost" after it swapped, "lost unread" as
	// lost, and the state file reads fail while unread is set.
	faults []string
	unread bool
	bodies []string
	// state is what the supervisor's state file holds.
	state string
	// job is the program that holds the foreground of the terminal.
	job string
}

func (f *fakeSupervisor) setState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
}

func (f *fakeSupervisor) exec(_ runtime.ID, argv []string) (int, string, error) {
	if len(argv) == 5 && argv[3] == "cloudfield-state" || len(argv) == 6 && argv[3] == "cloudfield-started" {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.unread {
			return 0, "", errors.New("docker: connection reset")
		}
		return 0, f.state, nil
	}
	if len(argv) == 5 && argv[3] == "cloudfield-terminal-job" {
		f.mu.Lock()
		defer f.mu.Unlock()
		return 0, f.job, nil
	}
	if len(argv) < 6 || argv[3] != "cloudfield-swap" || argv[4] == "" {
		return 0, "", nil
	}
	f.mu.Lock()
	hold, held := f.hold, f.held
	var fault string
	if len(f.faults) > 0 {
		fault, f.faults = f.faults[0], f.faults[1:]
	}
	f.mu.Unlock()
	if hold != nil {
		if held != nil {
			held <- struct{}{}
		}
		<-hold
	}
	if fault == "down" {
		return 0, "", errors.New("docker: connection reset")
	}
	raw, err := os.ReadFile(filepath.Join(f.coord.root, string(f.run), coordtransport.NextCommandName))
	if err != nil {
		return 1, "", err
	}
	nonce, body, _ := strings.Cut(string(raw), "\n")
	body = ranCommand(body, filepath.Join(f.coord.root, string(f.run)))
	if nonce != "# "+argv[4] {
		return 2, "", errors.New("the swap does not name the next command's nonce")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies = append(f.bodies, body)
	f.state = argv[4] + " started\n"
	if body == "" {
		f.state = argv[4] + " shell\n"
	}
	if fault == "lost" || fault == "lost unread" {
		f.unread = fault == "lost unread"
		return 0, "", errors.New("docker: connection reset")
	}
	if body != "" && f.exitStatus != "" {
		f.state = argv[4] + " exited " + f.exitStatus + "\n"
		return 3, f.exitStatus + "\n", nil
	}
	return 0, "", nil
}

func (f *fakeSupervisor) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.bodies)
}

func admitNow(begin func() error) error { return begin() }

type switchEnv struct {
	*testEnv
	rt          *acpRuntime
	coord       *fakeCoordinator
	bin         string
	sup         *fakeSupervisor
	lookupFinds atomic.Bool
}

func newSwitchEnv(t *testing.T, opts ...func(*Config)) *switchEnv {
	t.Helper()
	e, rt := newACPEnv(t, append(opts, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))...)
	installInHome(t, e, "omp")
	coord, bin := withCoordination(t, e)
	sup := &fakeSupervisor{coord: coord}
	rt.execHandler = sup.exec
	return &switchEnv{testEnv: e, rt: rt, coord: coord, bin: bin, sup: sup}
}

func (e *switchEnv) launch(t *testing.T, task string, mode domain.LaunchMode) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "omp", mode)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.sup.run = run.ID
	return run
}

// restart closes the scheduler and recovers the run in a new one, which
// settles any switch the first left unfinished. before runs on the new
// scheduler before it starts.
func (e *switchEnv) restart(t *testing.T, before ...func(*Scheduler)) *Scheduler {
	t.Helper()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	for _, f := range before {
		f(s2)
	}
	startScheduler(t, s2)
	waitFor(t, "the recovered run", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.runs[e.sup.run] != nil && s2.runs[e.sup.run].switchIntent == nil
	})
	return s2
}

func modeEvents(t *testing.T, sub events.Subscription, run domain.RunID, n int) []events.RunModePayload {
	t.Helper()
	var got []events.RunModePayload
	deadline := time.After(waitTimeout)
	for len(got) < n {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatal("event stream closed while waiting for run.mode")
			}
			if p, isMode := ev.Payload.(events.RunModePayload); isMode && ev.RunID == run {
				got = append(got, p)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for run.mode; got %+v", got)
		}
	}
	return got
}

// ranCommand is script as it runs from session directory dir: with the
// instruction argument's value the directory holds then.
func ranCommand(script, dir string) string {
	value, _ := os.ReadFile(filepath.Join(dir, coordtransport.InstructionArgName))
	return strings.ReplaceAll(script, `"$instructions"`, shellquote.QuoteAlways(string(value)))
}

func (f *fakeCoordinator) fileBody(run domain.RunID, name string) string {
	b, _ := os.ReadFile(filepath.Join(f.root, string(run), name))
	return string(b)
}

func noticeTitled(title string) func([]acphost.Item) bool {
	return func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == title
		})
	}
}

func TestSwitchToStandardKeepsTheRunsModel(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	e.sup.run = run.ID
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	// Recorded after SwitchMode reads the run row, as a composer change
	// racing the switch would be.
	admit := func(f func() error) error {
		if err := e.db.SetRunModel(t.Context(), run.ID, "sonnet"); err != nil {
			return err
		}
		return f()
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admit); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	session := e.rt.fixture.SessionID()
	if bodies := e.sup.ran(); len(bodies) != 1 || !strings.Contains(bodies[0], "'--resume="+session+"' '--model=sonnet'") {
		t.Fatalf("supervisor ran %q, want the resume command with --model=sonnet", bodies)
	}
}

func TestSwitchKeepsTheRunsEffort(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	e.sup.run = run.ID
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	// Recorded after SwitchMode reads the run row, as a composer change
	// racing the switch would be.
	admit := func(f func() error) error {
		if err := e.db.SetRunEffort(t.Context(), run.ID, "low"); err != nil {
			return err
		}
		return f()
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admit); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	session := e.rt.fixture.SessionID()
	if bodies := e.sup.ran(); len(bodies) != 1 || !strings.Contains(bodies[0], "'--resume="+session+"' '--thinking=low'") {
		t.Fatalf("supervisor ran %q, want the resume command with --thinking=low", bodies)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	execs := e.rt.all()
	if got := execs[len(execs)-1].wire.setOption(t, "effort"); !slices.Equal(got, []any{"low"}) {
		t.Fatalf("the reopened session's effort option set to %v, want [low]", got)
	}
}

func TestSwitchEnhancedRunToStandardAndBack(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	session := e.rt.fixture.SessionID()
	sub := e.subscribe(t)

	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	if got := modeEvents(t, sub, run.ID, 2); got[0] != (events.RunModePayload{Mode: domain.LaunchTUI, Previous: domain.LaunchACP, Switching: domain.LaunchTUI, Reason: "Switching to Standard…"}) ||
		got[1] != (events.RunModePayload{Mode: domain.LaunchTUI, Previous: domain.LaunchACP}) {
		t.Fatalf("run.mode events %+v", got)
	}
	if !e.rt.all()[0].exited() || e.sched.acp.session(run.ID) != nil {
		t.Fatal("the adapter still runs beside the terminal")
	}
	bodies := e.sup.ran()
	if len(bodies) != 1 || !strings.Contains(bodies[0], "unset "+coordtransport.EnhancedEnv+" CLOUDFIELD_ENHANCED\n") ||
		!strings.Contains(bodies[0], "export "+coordtransport.WakeEnv+"='1'\n") ||
		!strings.Contains(bodies[0], "export CLOUDFIELD_IDLE_WAKE='1'\n") ||
		!strings.Contains(bodies[0], "exec 'omp' '--auto-approve' '--resume="+session+"' '-e' '/run/cloudfield/status.ts'") {
		t.Fatalf("supervisor ran %q", bodies)
	}
	if got := e.coord.fileBody(run.ID, "status.ts"); got == "" {
		t.Fatal("the terminal's status extension was not written to the session directory")
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Mode != domain.LaunchTUI || row.ACP {
		t.Fatalf("row mode %q acp %v (%v)", row.Mode, row.ACP, err)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.Mode != domain.LaunchTUI || sc.AgentExec != nil {
		t.Fatalf("sidecar %+v (%v)", sc, err)
	}
	waitItems(t, e.sched, run.ID, "the switch notice", noticeTitled("Switched to Standard"))
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "typed into the terminal"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if injects := e.pty.injected(); len(injects) != 1 || injects[0].message != "typed into the terminal" {
		t.Fatalf("PTY injects %+v", injects)
	}

	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.HarnessSessionID != "tui-session" {
		t.Fatalf("harness_session_id %q, want the terminal's", row.HarnessSessionID)
	}
	if got := e.sched.AgentConversation(run.ID); got != "" {
		t.Fatalf("a Standard session has the agent conversation %q, want none", got)
	}

	var idleOffered atomic.Bool
	e.coord.mu.Lock()
	e.coord.onWake = func(r domain.RunID) {
		if r == run.ID && e.sched.IdleEnhanced(r) {
			idleOffered.Store(true)
		}
	}
	e.coord.mu.Unlock()
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	if !idleOffered.Load() {
		t.Fatal("the switch did not offer the idle session the mail held while it ran")
	}
	if got := modeEvents(t, sub, run.ID, 2); got[1] != (events.RunModePayload{Mode: domain.LaunchACP, Previous: domain.LaunchTUI}) {
		t.Fatalf("run.mode events %+v", got)
	}
	if bodies := e.sup.ran(); len(bodies) != 2 || bodies[1] != "" {
		t.Fatalf("supervisor ran %q, want a login shell last", bodies)
	}
	execs := e.rt.all()
	if len(execs) != 2 || !slices.Contains(execs[1].agent.Methods(), acp.AgentMethodSessionResume) {
		t.Fatalf("the new adapter did not resume the session: %+v", execs)
	}
	if spec := e.rt.specs[1]; !slices.Contains(spec.Env, coordtransport.EnhancedEnv+"=1") || !slices.Contains(spec.Env, "CLOUDFIELD_ENHANCED=1") {
		t.Fatalf("adapter env %v", spec.Env)
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchACP || !row.ACP {
		t.Fatalf("row mode %q acp %v", row.Mode, row.ACP)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "a turn after switching back", turnEnded("end_turn", 2))
}

// A switch cuts a subsession's turn off, so the parent gets no turn end for
// it, whichever way the switch goes.
func TestSwitchingASubsessionMidTurnForwardsNoTurnEnd(t *testing.T) {
	shortProvisionalGrace(t)
	e := newSwitchEnv(t)
	parent := e.launch(t, "parent", domain.LaunchACP)
	child := launchChildRun(t, e.testEnv, parent, "omp", domain.LaunchACP)
	e.sup.run = child.ID
	waitFor(t, "the task's turn at the parent", func() bool { return len(e.coord.provisionalReports()) == 1 })
	switchTo := func(mode domain.LaunchMode) {
		t.Helper()
		if err := e.sched.SwitchMode(t.Context(), child.ID, e.member.ID, mode, admitNow); err != nil {
			t.Fatalf("switch to %s: %v", modeName(mode), err)
		}
	}
	cutOffBy := func(mode domain.LaunchMode) {
		t.Helper()
		e.waitAgentWorking(t, child.ID)
		switchTo(mode)
		time.Sleep(provisionalGrace * 3 / 2)
		if calls := e.coord.provisionalReports(); len(calls) != 1 {
			t.Fatalf("provisional reports %+v after the switch to %s cut a turn off, want only the task's turn", calls, modeName(mode))
		}
	}

	switchTo(domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), child.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
		t.Fatal(err)
	}
	// The restored session's idle report races the switch's end, so the
	// switch waits here until it has arrived.
	e.coord.mu.Lock()
	e.coord.onWake = func(r domain.RunID) {
		if r == child.ID {
			waitFor(t, "the restored session's idle report", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.runs[r].agentReport.State == agentstatus.Idle
			})
		}
	}
	e.coord.mu.Unlock()
	cutOffBy(domain.LaunchACP)

	if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil); err != nil {
		t.Fatal(err)
	}
	cutOffBy(domain.LaunchTUI)
}

func TestSwitchToStandardRestoresEnhancedWhenTheTerminalExits(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.sup.exitStatus = "1"
	sub := e.subscribe(t)

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
	if err == nil || !strings.Contains(err.Error(), "the agent's terminal exited with code 1") {
		t.Fatalf("switch error %v", err)
	}
	got := modeEvents(t, sub, run.ID, 2)
	if got[1].Mode != domain.LaunchACP || got[1].Reason != err.Error() {
		t.Fatalf("final run.mode %+v", got[1])
	}
	if bodies := e.sup.ran(); len(bodies) != 2 || bodies[1] != "" {
		t.Fatalf("supervisor ran %q, want the login shell back", bodies)
	}
	if len(e.rt.all()) != 2 || e.sched.acp.session(run.ID) == nil {
		t.Fatal("the enhanced session was not restored")
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchACP || !row.ACP {
		t.Fatalf("row mode %q acp %v", row.Mode, row.ACP)
	}
}

func TestSwitchToStandardKeepsEnhancedWhenTheAdapterDoesNotStop(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.rt.all()[0].stopErr = errors.New("docker: exec control failed")

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
	if err == nil || !strings.Contains(err.Error(), "docker: exec control failed") {
		t.Fatalf("switch error %v", err)
	}
	if bodies := e.sup.ran(); len(bodies) != 0 {
		t.Fatalf("supervisor ran %q while the adapter may still run", bodies)
	}
	if len(e.rt.all()) != 2 || e.sched.acp.session(run.ID) == nil {
		t.Fatal("the enhanced session was not restored")
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchACP || !row.ACP {
		t.Fatalf("row mode %q acp %v", row.Mode, row.ACP)
	}
}

func TestRestartSettlesAnInterruptedSwitch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, state string
		want        domain.LaunchMode
	}{
		{"swapped", "n1 started\n", domain.LaunchTUI},
		{"not swapped", "n0 exited 0\n", domain.LaunchACP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t)
			run := e.launch(t, "", domain.LaunchACP)
			waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			e.sched.mu.Unlock()
			if err := (modeSwitch{s: e.sched, entry: entry}).recordIntent(&switchIntent{Mode: domain.LaunchTUI, Nonce: "n1", Reporter: harness.ReporterFull}); err != nil {
				t.Fatal(err)
			}
			e.sup.state = tc.state
			before := len(e.rt.all())
			s2 := e.restart(t)
			if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != tc.want {
				t.Fatalf("row mode %q, want %q", row.Mode, tc.want)
			}
			if sc, err := s2.readSidecar(run.ID); err != nil || sc.Mode != tc.want || sc.Switch != nil {
				t.Fatalf("sidecar %+v (%v)", sc, err)
			}
			if tc.want == domain.LaunchACP {
				waitFor(t, "resumed session", func() bool { return s2.acp.session(run.ID) != nil })
				return
			}
			if len(e.rt.all()) != before || s2.acp.session(run.ID) != nil {
				t.Fatal("recovery started an ACP server beside the resumed terminal")
			}
		})
	}
}

func TestSwitchToEnhancedRestoresTheTerminalWhenTheAdapterFails(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "fix the bug", domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	e.rt.startErr = errors.New("exec: no such file")

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow)
	if err == nil || !strings.Contains(err.Error(), "exec: no such file") {
		t.Fatalf("switch error %v", err)
	}
	bodies := e.sup.ran()
	if len(bodies) != 2 || bodies[0] != "" || !strings.Contains(bodies[1], "'--resume=tui-session'") {
		t.Fatalf("supervisor ran %q, want the shell, then the terminal back", bodies)
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchTUI || row.ACP {
		t.Fatalf("row mode %q acp %v", row.Mode, row.ACP)
	}
	items := waitItems(t, e.sched, run.ID, "the failure notice", noticeTitled("Switch to Enhanced failed"))
	if !strings.Contains(items[len(items)-1].Notice.Description, "exec: no such file") {
		t.Fatalf("notice %+v", items[len(items)-1])
	}
}

// withoutSupervisor runs every swap through the real swap script, on a state
// file of the test's it returns, with tr failing, so the script finds no
// supervisor, and kill a shell function, whose calls kills counts. With
// lookupFinds set, a lookup alone finds the supervisor, as one that ended
// just after it would.
func (e *switchEnv) withoutSupervisor(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state")
	kills := new(atomic.Int32)
	e.rt.fakeRuntime.mu.Lock()
	defer e.rt.fakeRuntime.mu.Unlock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if len(argv) != 8 || argv[3] != "cloudfield-swap" || argv[4] == "" && e.lookupFinds.Load() {
			return e.sup.exec(id, argv)
		}
		script := "tr() { return 127; }\nkill() { echo \"kill $*\" >&2; return 1; }\n" + argv[2]
		out, err := exec.Command("/bin/sh", "-c", script, "cloudfield-swap", argv[4], argv[5], state, shellquote.Quote(state)).CombinedOutput()
		if strings.Contains(string(out), "kill") {
			kills.Add(1)
		}
		got, readErr := os.ReadFile(state)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			return 0, "", readErr
		}
		e.sup.setState(string(got))
		e.rt.fakeRuntime.mu.Lock()
		e.rt.execStderr = string(out)
		e.rt.fakeRuntime.mu.Unlock()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), "", nil
		}
		return 0, "", err
	}
	return state, kills
}

// withSupervisor gives the swaps back to the fake supervisor.
func (e *switchEnv) withSupervisor() {
	e.rt.fakeRuntime.mu.Lock()
	defer e.rt.fakeRuntime.mu.Unlock()
	e.rt.execHandler = e.sup.exec
}

// notSwitched is the error of a switch that found no supervisor, up to the
// script's own words.
func notSwitched(mode, state string) string {
	return "The mode was not switched: Cloudfield could not find this session's supervisor process. The session keeps running in its current mode. " +
		"Detail: switch to " + mode + ": look for the session supervisor: exit 5: the session supervisor could not be verified through " + state + ".pid or /proc: "
}

// assertUnchanged checks that a switch that found no supervisor left
// nothing behind: nothing was signalled, the context file is as before,
// and the session holds no switch that idle release or sleep waits on.
func (e *switchEnv) assertUnchanged(t *testing.T, run domain.RunID, kills *atomic.Int32, contextFile string) {
	t.Helper()
	if kills.Load() != 0 {
		t.Error("the switch signalled a process")
	}
	if got := e.coord.fileBody(run, coordtransport.ContextName); got != contextFile {
		t.Errorf("context file %q, want %q as before the switch", got, contextFile)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	release, sleep := entry.changeHoldLocked(), heldAwakeLocked(entry)
	e.sched.mu.Unlock()
	if release != "" || sleep != "" {
		t.Errorf("idle release is held by %q and sleep by %q, want neither", release, sleep)
	}
}

// A switch from Standard that finds no supervisor changes nothing: the
// agent's terminal is not signalled, the state file it writes is untouched,
// so the terminal still reads as running the agent, a prompt reaches it, and
// a later switch goes through.
func TestSwitchToEnhancedThatFindsNoSupervisorChangesNothing(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "fix the bug", domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	state, kills := e.withoutSupervisor(t)
	before, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	contextFile := e.coord.fileBody(run.ID, coordtransport.ContextName)

	err = e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow)
	if err == nil || !strings.HasPrefix(err.Error(), notSwitched("Enhanced", state)) || strings.Contains(err.Error(), "\n") {
		t.Errorf("switch error %v", err)
	}
	e.assertUnchanged(t, run.ID, kills, contextFile)
	if _, statErr := os.Stat(state); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("the switch left a state file (%v), want none, as before it", statErr)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Mode != domain.LaunchTUI || row.Status != before.Status || row.Reason != before.Reason {
		t.Fatalf("row mode %q status %q reason %q (%v), want %q %q %q", row.Mode, row.Status, row.Reason, err, domain.LaunchTUI, before.Status, before.Reason)
	}
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "typed after the switch"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if injects := e.pty.injected(); len(injects) != 1 || injects[0].message != "typed after the switch" {
		t.Fatalf("PTY injects %+v, want the prompt in the agent's terminal", injects)
	}

	e.withSupervisor()
	if err = e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("a later switch: %v", err)
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchACP {
		t.Fatalf("row mode %q after the later switch", row.Mode)
	}
}

// A switch from Enhanced that finds no supervisor changes nothing either: it
// looks before it stops the agent's ACP server, so the same agent process
// runs on, and a turn in progress goes on to its end. A later switch goes
// through.
func TestSwitchToStandardThatFindsNoSupervisorChangesNothing(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	// The turn's shell is not the test's child and outlives a failed or
	// killed test unless it ends itself: on the release file, on the
	// directory's removal at cleanup, or after about five minutes.
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o644) })
	wait := "i=0; while [ ! -e " + shellquote.Quote(release) + " ] && [ -d " + shellquote.Quote(dir) + " ] && [ $i -lt 6000 ]; do i=$((i+1)); sleep 0.05; done; echo finished"
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRunPrefix + wait}, false, nil); err != nil {
		t.Fatal(err)
	}
	inTurn := func() bool {
		sess := e.sched.acp.session(run.ID)
		return sess != nil && sess.State().TurnInFlight
	}
	waitFor(t, "the turn", inTurn)
	state, kills := e.withoutSupervisor(t)
	contextFile := e.coord.fileBody(run.ID, coordtransport.ContextName)

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
	if err == nil || !strings.HasPrefix(err.Error(), notSwitched("Standard", state)) || strings.Contains(err.Error(), "\n") {
		t.Errorf("switch error %v", err)
	}
	e.assertUnchanged(t, run.ID, kills, contextFile)
	if execs := e.rt.all(); len(execs) != 1 || execs[0].exited() || !inTurn() {
		t.Fatalf("adapters %+v, in turn %v; want the one agent process still in its turn", execs, inTurn())
	}
	if err = os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the turn's end", func(items []acphost.Item) bool {
		return assistantSaid("finished")(items) && turnEnded("end_turn", 1)(items)
	})
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchACP || !row.ACP {
		t.Fatalf("row mode %q acp %v", row.Mode, row.ACP)
	}

	e.withSupervisor()
	if err = e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("a later switch: %v", err)
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchTUI {
		t.Fatalf("row mode %q after the later switch", row.Mode)
	}
}

// A switch from Enhanced whose supervisor is found, but not by the swap
// after the ACP server stopped, starts the server again on the same
// conversation, and its error does not say the session kept running.
func TestSwitchToStandardThatLosesTheSupervisorReopensEnhanced(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.lookupFinds.Store(true)
	state, _ := e.withoutSupervisor(t)

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
	swap := "signal the session supervisor: exit 5: the session supervisor could not be verified through " + state + ".pid or /proc: "
	if err == nil || !strings.HasPrefix(err.Error(), "switch to Standard: "+swap) || !strings.Contains(err.Error(), "\nstart the login shell: "+swap) {
		t.Fatalf("switch error %v", err)
	}
	execs := e.rt.all()
	if len(execs) != 2 || !execs[0].exited() || !slices.Contains(execs[1].agent.Methods(), acp.AgentMethodSessionResume) || e.sched.acp.session(run.ID) == nil {
		t.Fatalf("adapters %+v, want the first stopped and a second resuming the conversation", execs)
	}
}

func TestFailedRollbackKeepsTheSwitchForRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		from, to domain.LaunchMode
		failure  string
	}{
		{domain.LaunchTUI, domain.LaunchACP, "restore the agent's terminal"},
		{domain.LaunchACP, domain.LaunchTUI, "start the login shell"},
	} {
		t.Run(modeName(tc.to), func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t)
			run := e.launch(t, "", tc.from)
			if tc.from == domain.LaunchTUI {
				if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
					t.Fatal(err)
				}
			} else {
				waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			}
			e.sup.faults = []string{"lost", "down"}

			err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, tc.to, admitNow)
			if err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Fatalf("switch error %v", err)
			}
			if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.Switch == nil || sc.Switch.Mode != tc.to {
				t.Fatalf("sidecar %+v (%v), want the switch kept", sc, err)
			}

			s2 := e.restart(t)
			if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != tc.to {
				t.Fatalf("row mode %q, want %q, the mode the container reached", row.Mode, tc.to)
			}
			if tc.to == domain.LaunchACP {
				waitFor(t, "resumed session", func() bool { return s2.acp.session(run.ID) != nil })
			} else if s2.acp.session(run.ID) != nil {
				t.Fatal("recovery started an ACP server beside the resumed terminal")
			}
		})
	}
}

type failingRunModeStore struct {
	store.Store
	failed atomic.Bool
}

func (s *failingRunModeStore) SetRunMode(ctx context.Context, id domain.RunID, mode domain.LaunchMode, acp bool) error {
	if s.failed.CompareAndSwap(false, true) {
		return errors.New("database is locked")
	}
	return s.Store.SetRunMode(ctx, id, mode, acp)
}

func TestRestartRecordsAModeTheRunRowMissed(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t, func(cfg *Config) { cfg.Store = &failingRunModeStore{Store: cfg.Store} })
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })

	err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
	if err == nil || !strings.Contains(err.Error(), "record the session's mode: database is locked") {
		t.Fatalf("switch error %v", err)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.Mode != domain.LaunchTUI || sc.Switch == nil {
		t.Fatalf("sidecar %+v (%v), want Standard with the switch kept", sc, err)
	}
	if bodies := e.sup.ran(); len(bodies) != 1 || !strings.Contains(bodies[0], "export "+coordtransport.WakeEnv+"='1'\n") {
		t.Fatalf("supervisor ran %q, want the taskless terminal's idle wake", bodies)
	}

	s2 := e.restart(t)
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.Mode != domain.LaunchTUI || row.ACP {
		t.Fatalf("row mode %q acp %v, want the switch recorded on restart", row.Mode, row.ACP)
	}
	if sc, err := s2.readSidecar(run.ID); err != nil || !sc.IdleWake {
		t.Fatalf("sidecar %+v (%v), want the terminal's idle wake recorded on restart", sc, err)
	}
	if s2.acp.session(run.ID) != nil {
		t.Fatal("recovery started an ACP server beside the resumed terminal")
	}
}

func TestSwitchRefusals(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "fix the bug", domain.LaunchTUI)

	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); !errors.Is(err, ErrSessionNotReported) ||
		!errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("switch before a session id: %v", err)
	}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, func(func() error) error {
		return control.ErrStale
	}); !errors.Is(err, control.ErrStale) {
		t.Fatalf("switch refused by the lease: %v", err)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("switch to the current mode: %v", err)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("switch while paused: %v", err)
	}
	if len(e.sup.ran()) != 0 || len(e.rt.all()) != 0 || e.sched.Switching(run.ID) != "" {
		t.Fatal("a refused switch touched the session")
	}

	fake, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "t", "fake", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), fake.ID, e.member.ID, domain.LaunchTUI, admitNow); !errors.Is(err, ErrNotSwitchable) {
		t.Fatalf("switch of an agent without a verified switch: %v", err)
	}
}

func TestSwitchToEnhancedNeedsTheAdapter(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "fix the bug", domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, ".local", "bin", "omp")); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); !errors.Is(err, ErrAdapterNotInstalled) {
		t.Fatalf("switch without the adapter: %v", err)
	}
	if len(e.sup.ran()) != 0 || e.sched.Switching(run.ID) != "" {
		t.Fatal("a refused switch touched the session")
	}
}

func TestServerDefinitionMakesAnAgentUnswitchable(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"claude"}, HeadlessArgs: []string{"claude", "-p", "{task}"}}
	})
	for name, want := range map[string]bool{"claude": false, "omp": true} {
		got, err := e.sched.AgentSwitchable(t.Context(), e.member.ID, e.member.ID, name)
		if err != nil || got != want {
			t.Fatalf("AgentSwitchable(%s) = %v, %v, want %v", name, got, err, want)
		}
	}
}

func TestSwitchingRunRefusesInput(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	hold := make(chan struct{})
	e.sup.hold = hold
	done := make(chan error, 1)
	go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
	waitFor(t, "the switch", func() bool { return e.sched.Switching(run.ID) == domain.LaunchTUI })

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, ErrSwitching) {
		t.Fatalf("Inject during the switch: %v", err)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if e.sched.Switching(run.ID) != "" {
		t.Fatal("the session is still switching")
	}
}

func TestSwitchingRunIsNotWoken(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the idle session", func() bool { return e.sched.IdleEnhanced(run.ID) })
	setSwitching := func(mode domain.LaunchMode) {
		e.sched.mu.Lock()
		e.sched.runs[run.ID].switching = mode
		e.sched.mu.Unlock()
	}

	setSwitching(domain.LaunchTUI)
	if e.sched.IdleEnhanced(run.ID) {
		t.Fatal("a switching session is idle")
	}
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, "inbox hint"); !errors.Is(err, errACPBusy) {
		t.Fatalf("wake during the switch: %v, want errACPBusy", err)
	}
	setSwitching("")
	if !e.sched.IdleEnhanced(run.ID) {
		t.Fatal("the session is not idle after the switch")
	}
}

func TestReportedSessionIsRecordedForStandardRunsOnly(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	tui := e.launch(t, "t", domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), tui.ID, agentstatus.Report{State: agentstatus.Idle, SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if sc, _ := e.sched.readSidecar(tui.ID); sc.AgentSessionID != "s1" {
		t.Fatalf("sidecar session %q", sc.AgentSessionID)
	}
	enhanced := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "session", func() bool { return e.sched.acp.session(enhanced.ID) != nil })
	if err := e.sched.ReportAgentState(t.Context(), enhanced.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "hook-session"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := e.db.GetRun(t.Context(), enhanced.ID); row.HarnessSessionID != e.rt.fixture.SessionID() {
		t.Fatalf("a hook replaced the enhanced session: %q", row.HarnessSessionID)
	}
}

// heldSessionStore holds the write of session held until release closes.
type heldSessionStore struct {
	store.Store
	held    string
	entered chan struct{}
	release chan struct{}
}

func (s *heldSessionStore) SetRunAgentSession(ctx context.Context, id domain.RunID, session string) error {
	if session == s.held {
		close(s.entered)
		<-s.release
	}
	return s.Store.SetRunAgentSession(ctx, id, session)
}

func TestReportedSessionsReachTheRowInReportOrder(t *testing.T) {
	t.Parallel()
	held := &heldSessionStore{held: "s1", entered: make(chan struct{}), release: make(chan struct{})}
	e := newSwitchEnv(t, func(cfg *Config) { held.Store = cfg.Store; cfg.Store = held })
	run := e.launch(t, "t", domain.LaunchTUI)
	report := func(session string) chan error {
		done := make(chan error, 1)
		go func() {
			done <- e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: session})
		}()
		return done
	}

	first := report("s1")
	<-held.entered
	second := report("s2")
	waitFor(t, "the second report", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].agentSessionID == "s2"
	})
	close(held.release)
	for _, done := range []chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if row, _ := e.db.GetRun(t.Context(), run.ID); row.HarnessSessionID != "s2" {
		t.Fatalf("harness_session_id %q, want the later report's s2", row.HarnessSessionID)
	}
}

// The Standard command a switch writes starts Codex's app-server from the
// path the session's container has: the new one in a container this server
// created, the old one in a container an older server created.
func TestStandardCodexCommandRunsTheContainersServerPath(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	profile, ok := harness.Lookup("codex")
	if !ok {
		t.Fatal("no codex profile")
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	cid := entry.containerID
	e.sched.mu.Unlock()
	command := func() string {
		t.Helper()
		sw := modeSwitch{s: e.sched, c: e.sched.coordinationSeam(), entry: entry, run: run, profile: profile, cid: cid, session: "thread-1"}
		if _, _, _, _, err := sw.writeTerminal(t.Context(), sw.resume); err != nil {
			t.Fatal(err)
		}
		return e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	}
	launches := func(body, server string) bool { return strings.Contains(body, "exec '"+server+"' 'codex-app-server'") }
	if body := command(); !launches(body, coordtransport.CloudfieldBinaryPath) {
		t.Fatalf("next command in a container with both paths:\n%s\nwant %s codex-app-server", body, coordtransport.CloudfieldBinaryPath)
	}
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool {
		return m.ContainerPath == coordtransport.CloudfieldBinaryPath
	})
	c.mu.Unlock()
	if body := command(); !launches(body, coordtransport.BinaryPath) || strings.Contains(body, coordtransport.CloudfieldBinaryPath) {
		t.Fatalf("next command in a container with only the old path:\n%s\nwant %s codex-app-server", body, coordtransport.BinaryPath)
	}
}

// OpenCode is not Switchable yet, so this drives the Standard command a
// switch would write.
func TestStandardCommandKeepsTheOpenCodeConfig(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	installInHome(t, e.testEnv, "opencode")
	if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{
		Variables: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"theme":"night","instructions":["team.md"]}`},
	}); err != nil {
		t.Fatal(err)
	}
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "opencode", domain.LaunchACP, domain.LaunchOptions{Model: "anthropic/opus"})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	profile, _, err := e.sched.launchProfile(t.Context(), run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	sw := modeSwitch{s: e.sched, c: e.sched.coordinationSeam(), entry: entry, run: run, profile: profile, session: "ses_1"}
	if _, _, _, _, err := sw.writeTerminal(t.Context(), sw.resume); err != nil {
		t.Fatal(err)
	}
	var config string
	for line := range strings.Lines(e.coord.fileBody(run.ID, coordtransport.NextCommandName)) {
		if value, ok := strings.CutPrefix(line, "export OPENCODE_CONFIG_CONTENT="); ok {
			config = value
		}
	}
	for _, want := range []string{`"permission":"allow"`, `"theme":"night"`, `"model":"anthropic/opus"`, `"team.md"`, harness.InstructionsFileName} {
		if !strings.Contains(config, want) {
			t.Fatalf("OPENCODE_CONFIG_CONTENT %s lacks %s", config, want)
		}
	}
}
