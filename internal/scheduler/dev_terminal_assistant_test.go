package scheduler

import (
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
// needs an ended tab's place is refused, naming the tab, and the tab stays.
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
	if err == nil || !strings.Contains(err.Error(), "would close the ended tab tab-2") {
		t.Fatalf("Assistant start needing tab-2's place = %v", err)
	}
	if got := terminalTestList(t, e, run.ID); got != "tab-1=member,tab-2=member,tab-3=member,tab-4=member" {
		t.Fatalf("list after the refused start = %s", got)
	}
}
