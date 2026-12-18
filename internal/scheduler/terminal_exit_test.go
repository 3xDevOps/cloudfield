package scheduler

import (
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func terminalExitOf(t *testing.T, e *testEnv, run domain.RunID, terminal protocol.DevTerminal) TerminalExit {
	t.Helper()
	exit, err := e.sched.DevelopmentTerminalExit(t.Context(), run, terminal.TerminalID, terminal.Incarnation)
	if err != nil {
		t.Fatalf("DevelopmentTerminalExit: %v", err)
	}
	return exit
}

func TestTerminalExitTellsAnExitCodeFromAStopAndALoss(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "terminal exit")
	build := startTestTerminal(t, e, run.ID, "build")
	if _, err := e.sched.DevelopmentTerminalExit(t.Context(), run.ID, build.TerminalID, build.Incarnation); !errors.Is(err, errRecovering) {
		t.Fatalf("read before recovery = %v, want it refused", err)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })

	if exit := terminalExitOf(t, e, run.ID, build); !exit.Known || exit.Ended {
		t.Fatalf("running = %+v, want known and not ended", exit)
	}
	terminalTestProcess(t, e, run.ID, build).process.endProcess(7)
	if exit := terminalExitOf(t, e, run.ID, build); !exit.Ended || exit.Stopped || exit.ExitCode == nil || *exit.ExitCode != 7 {
		t.Fatalf("exited = %+v, want ended by itself with code 7", exit)
	}

	tests := startTestTerminal(t, e, run.ID, "tests")
	principal := control.Principal{Kind: control.PrincipalRunAgent, RunID: run.ID}
	fence := terminalTestFence(t, e, run.ID, tests, principal, "agent-control", false)
	if _, err := terminalTestCall(t, e.sched, run.ID, principal, protocol.MethodDevTerminalStop,
		protocol.DevTerminalStopParams{DevTerminalTarget: terminalTestTarget(tests), DevControlFence: fence}); err != nil {
		t.Fatal(err)
	}
	if exit := terminalExitOf(t, e, run.ID, tests); !exit.Ended || !exit.Stopped || exit.ExitCode == nil || *exit.ExitCode != 143 {
		t.Fatalf("stopped = %+v, want ended as stopped with code 143", exit)
	}

	again := startTestTerminal(t, e, run.ID, "tests")
	if exit := terminalExitOf(t, e, run.ID, tests); exit.Known || exit.Ended {
		t.Fatalf("old incarnation under a reused name = %+v, want unknown", exit)
	}
	if exit := terminalExitOf(t, e, run.ID, again); !exit.Known || exit.Ended {
		t.Fatalf("new incarnation = %+v, want known and running", exit)
	}
	if exit, err := e.sched.DevelopmentTerminalExit(t.Context(), run.ID, "absent", again.Incarnation); err != nil || exit.Known {
		t.Fatalf("absent terminal = %+v, %v; want unknown", exit, err)
	}

	if err := e.sched.MarkDevelopmentContainerEnded(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if exit := terminalExitOf(t, e, run.ID, again); !exit.Ended || exit.ExitCode != nil || exit.Reason == "" {
		t.Fatalf("sandbox ended = %+v, want ended with no exit code and a reason", exit)
	}
	if exit := terminalExitOf(t, e, run.ID, build); exit.ExitCode == nil || *exit.ExitCode != 7 {
		t.Fatalf("an exit recorded before the sandbox ended = %+v, want its code kept", exit)
	}
}
