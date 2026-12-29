package scheduler

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEnhancedRunStartsItsKeeperAsTheCommandItsContainerHas(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	started := func(n int) bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return len(rt.specs) == n && len(rt.bridges) == n
	}
	ranAs := func(i int, want string) {
		t.Helper()
		rt.mu.Lock()
		keeper, bridge := rt.specs[i].Argv[0], rt.bridges[i].Argv[0]
		rt.mu.Unlock()
		if keeper != want || bridge != want {
			t.Errorf("keeper %d ran as %s and its bridge as %s, want %s", i, keeper, bridge, want)
		}
	}
	waitFor(t, "the keeper and its bridge", func() bool { return started(1) })
	ranAs(0, coordtransport.CLIPath)
	killAgent(t, rt.all()[0])
	waitFor(t, "the agent restarted", func() bool { return started(2) })
	ranAs(1, coordtransport.CLIPath)
}

// A development terminal's keeper runs as the command its container has,
// as an agent's keeper does.
func TestDevelopmentTerminalKeeperRunsAsTheCommandItsContainerHas(t *testing.T) {
	e := newTerminalTestEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	rt := e.sched.cfg.Runtime.(*terminalTestRuntime)
	rt.keepers = true
	withCoordination(t, e)
	run, _ := e.launchFake(t, "kept")
	startTestTerminal(t, e, run.ID, "first")
	rt.mu.Lock()
	defer rt.mu.Unlock()
	terms := slices.DeleteFunc(slices.Clone(rt.keeperArgv), func(argv []string) bool { return argv[2] != "term" })
	if got := terms[len(terms)-1][0]; got != coordtransport.CLIPath {
		t.Errorf("terminal keeper ran as %s, want %s", got, coordtransport.CLIPath)
	}
}

func TestWakePromptNamesTheContainersCommand(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	inbox := protocol.CoordInboxContext(1)
	reminder := coordhooks.ReportReminder(coordhooks.Guide{Role: coordhooks.RoleInteractive, Wake: true, Questions: true})
	wake := func(prompt string) {
		t.Helper()
		if err := e.sched.Wake(t.Context(), run.ID, prompt); err != nil {
			t.Fatalf("Wake: %v", err)
		}
		waitItems(t, e.sched, run.ID, "the woken turn's end", func(items []acphost.Item) bool {
			asked := slices.IndexFunc(items, func(it acphost.Item) bool {
				return it.Kind == acphost.KindMessage && it.Message.Role == "user" && it.Message.Text == prompt
			})
			return asked >= 0 && slices.ContainsFunc(items[asked:], func(it acphost.Item) bool { return it.Kind == acphost.KindTurnEnd })
		})
	}
	wake(inbox)
	wake(reminder)
	// The repository a wait quotes is no command.
	waited := protocol.CoordWaitContext("pr:acme/cloudfield-internal#3:merged resolved", "", 0)
	wake(inbox + waited)
}
