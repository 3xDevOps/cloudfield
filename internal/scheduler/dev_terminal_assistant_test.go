package scheduler

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAssistantTerminalIsLabelledAndAuthorizedAsItsMember: a member's
// Assistant starts, resizes and stops a terminal as that member, the
// terminal reads started by the Assistant and counts among the people's
// shells, and its resize and stop need the Assistant's own lease.
func TestAssistantTerminalIsLabelledAndAuthorizedAsItsMember(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "assistant terminal")
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	started, err := terminalTestCall(t, e.sched, run.ID, assistant, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{Cols: 12, Rows: 3})
	if err != nil {
		t.Fatal(err)
	}
	terminal := started.(protocol.DevTerminalStartResult).Terminal
	if terminal.StartedBy != string(control.PrincipalAssistant) || terminal.TerminalID != "tab-1" {
		t.Fatalf("Assistant's terminal = %+v", terminal)
	}
	if got := terminalTestList(t, e, run.ID); got != "tab-1=assistant" {
		t.Fatalf("list = %s", got)
	}
	human := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	opened, err := terminalTestCall(t, e.sched, run.ID, human, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{Cols: 12, Rows: 3})
	if err != nil || opened.(protocol.DevTerminalStartResult).Terminal.TerminalID != "tab-2" {
		t.Fatalf("a person's shell beside the Assistant's = %+v, %v", opened, err)
	}
	resize := protocol.DevTerminalResizeParams{DevTerminalTarget: terminalTestTarget(terminal), Cols: 20, Rows: 5,
		DevControlFence: protocol.DevControlFence{ControlSessionID: "card", ControlGeneration: 1}}
	if _, err = terminalTestCall(t, e.sched, run.ID, assistant, protocol.MethodDevTerminalResize, resize); !errors.Is(err, control.ErrStale) {
		t.Fatalf("resize without a lease = %v", err)
	}
	resize.DevControlFence = terminalTestFence(t, e, run.ID, terminal, assistant, "card", false)
	resized, err := terminalTestCall(t, e.sched, run.ID, assistant, protocol.MethodDevTerminalResize, resize)
	if err != nil || resized.(protocol.DevTerminalResizeResult).Terminal.Cols != 20 {
		t.Fatalf("resize = %+v, %v", resized, err)
	}
	stop := protocol.DevTerminalStopParams{DevTerminalTarget: terminalTestTarget(terminal), DevControlFence: resize.DevControlFence}
	stopped, err := terminalTestCall(t, e.sched, run.ID, assistant, protocol.MethodDevTerminalStop, stop)
	if err != nil || !stopped.(protocol.DevTerminalStopResult).Stopped {
		t.Fatalf("stop = %+v, %v", stopped, err)
	}
	if got := terminalTestList(t, e, run.ID); got != "tab-1=assistant,tab-2=member" {
		t.Fatalf("list after the stop = %s", got)
	}
}

// TestAssistantStartClosesNoEndedTab: a start by a member's Assistant that
// needs an ended tab's place is refused, naming the tab as it reads, and the
// tab stays.
func TestAssistantStartClosesNoEndedTab(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "assistant terminal")
	human := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	var second protocol.DevTerminal
	for n := 1; n <= maxRunShells; n++ {
		started, err := terminalTestCall(t, e.sched, run.ID, human, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{Cols: 12, Rows: 3})
		if err != nil {
			t.Fatal(err)
		}
		if n == 2 {
			second = started.(protocol.DevTerminalStartResult).Terminal
		}
	}
	terminalTestProcess(t, e, run.ID, second).process.endProcess(0)
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	_, err := terminalTestCall(t, e.sched, run.ID, assistant, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{Cols: 12, Rows: 3})
	if err == nil || !strings.Contains(err.Error(), "would close the ended tab Shell 2 and its output; start one yourself with New shell in the session's Terminal tab, which takes that tab's place") {
		t.Fatalf("Assistant start needing tab-2's place = %v", err)
	}
	if got := terminalTestList(t, e, run.ID); got != "tab-1=member,tab-2=member,tab-3=member,tab-4=member" {
		t.Fatalf("list after the refused start = %s", got)
	}
}

// TestAssistantCallStartsNoSandbox: a call of a member's Assistant on a
// session with no sandbox is refused and builds none.
func TestAssistantCallStartsNoSandbox(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.Control = control.New(control.Config{})
	})
	run := e.idleSession(t)
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	raw, err := json.Marshal(protocol.DevTerminalStartParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	_, err = e.sched.CallDevelopment(t.Context(), run.ID, assistant, protocol.MethodDevTerminalStart, raw, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "the session has no sandbox; resume it first") {
		t.Fatalf("Assistant start with no sandbox = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if state := e.sched.Sandbox(run.ID).State; state != protocol.SandboxNone {
		t.Fatalf("sandbox after the refused start = %s, want none", state)
	}
}

// TestFailedAcquireLeavesNoLease: an acquisition whose call fails after the
// lease was installed, as when its authority can no longer be read, gives
// that lease up.
func TestFailedAcquireLeavesNoLease(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "assistant terminal")
	human := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	started, err := terminalTestCall(t, e.sched, run.ID, human, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{Cols: 12, Rows: 3})
	if err != nil {
		t.Fatal(err)
	}
	terminal := started.(protocol.DevTerminalStartResult).Terminal
	surface := control.Surface{Kind: control.SurfaceTerminal, ID: terminal.TerminalID, Incarnation: terminal.Incarnation}
	raw, err := json.Marshal(protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)},
		Surface: protocol.DevSurface{Kind: string(surface.Kind), ID: surface.ID, Incarnation: surface.Incarnation}}, ControlSessionID: "card"})
	if err != nil {
		t.Fatal(err)
	}
	gone := errors.New("authority unreadable")
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	// The call reads its authority before, while and after it installs
	// the lease; the read after fails.
	reads := 0
	_, err = e.sched.CallDevelopment(t.Context(), run.ID, assistant, protocol.MethodDevControlAcquire, raw, func() error {
		if reads++; reads > 2 {
			return gone
		}
		return nil
	})
	if !errors.Is(err, gone) {
		t.Fatalf("acquire = %v, want %v", err, gone)
	}
	if snap, held := e.sched.cfg.Control.SurfaceStatus(string(run.ID), surface); held {
		t.Fatalf("the failed acquire left the terminal held: %+v", snap)
	}
}

// TestAssistantStepWakesASleepingSession: an Assistant call that runs a
// step, unmarked as a card's read, wakes a sleeping session whose sandbox
// is kept, whatever the step itself then returns.
func TestAssistantStepWakesASleepingSession(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	raw, err := json.Marshal(protocol.DevTerminalStartParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	_, _ = e.sched.CallDevelopment(t.Context(), run.ID, assistant, protocol.MethodDevTerminalStart, raw, func() error { return nil })
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(e.container(t, run.ID)) != "running" {
		t.Fatal("the Assistant's step did not wake the session")
	}
}

// TestAssistantCallBuildsNoSandboxOnWake: an Assistant call that finds a
// sleeping session's sandbox removed builds no new one, while it wakes or
// tries the wake again.
func TestAssistantCallBuildsNoSandboxOnWake(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	removed := e.container(t, run.ID)
	e.rt.mu.Lock()
	delete(e.rt.containers, removed.id)
	e.rt.mu.Unlock()
	raw, err := json.Marshal(protocol.DevTerminalStartParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	_, err = e.sched.CallDevelopment(t.Context(), run.ID, assistant, protocol.MethodDevTerminalStart, raw, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "the session has no sandbox; resume it first") {
		t.Fatalf("Assistant start on a removed sleeping sandbox = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if sandbox := e.sched.Sandbox(run.ID); e.rt.byName(string(run.ID)) != nil || sandbox.State != protocol.SandboxNone {
		t.Fatalf("after the Assistant's start: sandbox %+v; want none", sandbox)
	}
}

// TestAssistantCallBuildsNoSandboxAfterARelease: a release that lands
// after an Assistant call's check leaves the session without a sandbox,
// and neither the start nor the wake that follow build one.
func TestAssistantCallBuildsNoSandboxAfterARelease(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.Control = control.New(control.Config{})
	})
	run := e.idleSession(t)
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	ctx := withoutSandboxBuild(t.Context())
	if err := e.sched.startingSandbox(ctx, run.ID); !errors.Is(err, errSandboxNotLive) {
		t.Fatalf("start with no sandbox = %v, want %v", err, errSandboxNotLive)
	}
	if release, err := e.sched.holdAwake(ctx, run.ID); !errors.Is(err, errSandboxNotLive) {
		if err == nil {
			release()
		}
		t.Fatalf("wake with no sandbox = %v, want %v", err, errSandboxNotLive)
	}
	time.Sleep(50 * time.Millisecond)
	if state := e.sched.Sandbox(run.ID).State; state != protocol.SandboxNone {
		t.Fatalf("sandbox after the refused calls = %s, want none", state)
	}
}
