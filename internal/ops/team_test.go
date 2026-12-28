package ops

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// steeredRun is a session a teammate launched for its owner, under a
// third member's control.
func steeredRun() protocol.Run {
	r := testRun
	r.MemberID, r.ControllerMemberID, r.LaunchedBy = "mem-own", "mem-ctl", "mem-lau"
	return r
}

func teamFake(t *testing.T) *fakeServer {
	f := newFake(t)
	f.answers[protocol.MethodRunList] = returns(protocol.RunListResult{Runs: []protocol.Run{steeredRun()}})
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: steeredRun()})
	f.answers[protocol.MethodMemberList] = returns(protocol.MemberListResult{Members: []protocol.Member{
		{ID: "mem-own", DisplayName: "Ada"}, {ID: "mem-ctl", DisplayName: "Grace"}, {ID: "mem-lau", DisplayName: "Linus"}}})
	return f
}

// sessionRows are the rows cloudfield_list_sessions and cloudfield_get_session
// return through call.
func sessionRows(t *testing.T, call func(string, map[string]any) map[string]any) []map[string]any {
	t.Helper()
	list := call("cloudfield_list_sessions", map[string]any{})
	runs, _ := list["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("cloudfield_list_sessions runs = %v, want one", list["runs"])
	}
	got := call("cloudfield_get_session", map[string]any{"run_id": "run-1"})
	row, _ := got["run"].(map[string]any)
	untrusted, _ := got["untrusted"].(map[string]any)
	if run, ok := untrusted["run"].(map[string]any); ok {
		row["untrusted"] = run
	}
	return []map[string]any{runs[0].(map[string]any), row}
}

func wantIDs(t *testing.T, surface string, row map[string]any) {
	t.Helper()
	if row["owner_id"] != "mem-own" || row["controller_id"] != "mem-ctl" || row["launched_by_id"] != "mem-lau" {
		t.Errorf("%s row = %v, want owner_id mem-own, controller_id mem-ctl, launched_by_id mem-lau", surface, row)
	}
}

// TestRowsNameOwnerControllerAndLauncher: session rows carry the owner,
// controller and launcher ids on both surfaces, and, on the assistant's
// while assistant-access is on, their names from member.list.
func TestRowsNameOwnerControllerAndLauncher(t *testing.T) {
	f := teamFake(t)
	cs := assistantSessionWith(t, f.call, true)
	call := func(name string, args map[string]any) map[string]any { _, out := run(t, cs, name, args); return out }
	for _, row := range sessionRows(t, call) {
		wantIDs(t, "assistant", row)
		u, _ := row["untrusted"].(map[string]any)
		if u["owner"] != "Ada" || u["controller"] != "Grace" || u["launched_by"] != "Linus" {
			t.Errorf("assistant row untrusted = %v, want owner Ada, controller Grace, launched_by Linus", u)
		}
	}
	g := teamFake(t)
	connector := connectorSession(t, g)
	call = func(name string, args map[string]any) map[string]any {
		_, out := run(t, connector, name, args)
		return out
	}
	for _, row := range sessionRows(t, call) {
		wantIDs(t, "connector", row)
	}
	if got := called(g, protocol.MethodMemberList); len(got) != 0 {
		t.Fatalf("connector rows read member.list %d times, want none", len(got))
	}
}

// TestRowsPrintNoNamesWhileAccessIsOff: with assistant-access off the
// assistant's rows carry the ids the server sends and no names, and
// member.list is not read for them.
func TestRowsPrintNoNamesWhileAccessIsOff(t *testing.T) {
	f := teamFake(t)
	cs := assistantSession(t, f.call)
	call := func(name string, args map[string]any) map[string]any { _, out := run(t, cs, name, args); return out }
	for _, row := range sessionRows(t, call) {
		wantIDs(t, "assistant", row)
		u, _ := row["untrusted"].(map[string]any)
		for _, name := range []string{"owner", "controller", "launched_by"} {
			if _, ok := u[name]; ok {
				t.Errorf("row untrusted = %v with access off, want no %s", u, name)
			}
		}
	}
	if got := called(f, protocol.MethodMemberList); len(got) != 0 {
		t.Fatalf("rows read member.list %d times with access off, want none", len(got))
	}
}
