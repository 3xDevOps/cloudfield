package agentstatus

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestClaudeCorrelatedInput(t *testing.T) {
	for _, tc := range []struct {
		name, payload, operation, kind, id, session string
		state                                       State
	}{
		{"question", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","session_id":"root","tool_use_id":"q","tool_input":{"questions":["private"]}}`, "open", "question", "q", "root", ""},
		{"answer", `{"hook_event_name":"PostToolUse","tool_name":"AskUserQuestion","session_id":"root","tool_use_id":"q","tool_response":"secret"}`, "close", "question", "q", "root", Working},
		{"failure", `{"hook_event_name":"PostToolUseFailure","tool_name":"AskUserQuestion","session_id":"root","tool_use_id":"q"}`, "close", "question", "q", "root", Working},
		{"elicitation", `{"hook_event_name":"Elicitation","session_id":"root","elicitation_id":"f","url":"https://private","message":"credential prompt"}`, "open", "form", "f", "root", ""},
		{"dismissal", `{"hook_event_name":"ElicitationResult","session_id":"root","elicitation_id":"f","action":"cancel","content":{"token":"secret"}}`, "close", "form", "f", "root", ""},
		{"subsession question", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","session_id":"root","agent_id":"subsession","tool_use_id":"q"}`, "open", "question", "q", `["root","subsession"]`, ""},
		{"interrupted question", `{"hook_event_name":"PostToolUseFailure","tool_name":"AskUserQuestion","session_id":"root","tool_use_id":"q","is_interrupt":true}`, "close", "question", "q", "root", ""},
		{"subsession termination", `{"hook_event_name":"SessionEnd","session_id":"root","agent_id":"subsession"}`, "clear", "", "", `["root","subsession"]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FromClaudeHook([]byte(tc.payload))
			want := Report{State: tc.state, SessionID: "root", PromptTurns: true, InputUpdates: []domain.RunInputUpdate{{
				Operation: tc.operation, Kind: tc.kind, ID: tc.id, SessionID: tc.session,
			}}}
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("report = %+v, mapped=%v; want %+v", got, ok, want)
			}
		})
	}
}

func TestClaudeDoesNotInventInput(t *testing.T) {
	for _, payload := range []string{
		`{"hook_event_name":"Notification","notification_type":"permission_prompt"}`,
		`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`,
		`{"hook_event_name":"PermissionRequest","session_id":"root","tool_name":"Bash"}`,
		`{"hook_event_name":"Elicitation","session_id":"root"}`,
		`{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","session_id":"root"}`,
		`{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_use_id":"q"}`,
		`{"hook_event_name":"Stop","agent_id":"subsession"}`,
		`{"hook_event_name":"SubagentStop","session_id":"root","agent_id":"subsession"}`,
		`not JSON`,
	} {
		if got, ok := FromClaudeHook([]byte(payload)); ok || len(got.InputUpdates) != 0 {
			t.Errorf("uncorrelated callback %s produced %+v", payload, got)
		}
	}
	if got, ok := FromClaudeHook([]byte(`{"hook_event_name":"UserPromptSubmit","session_id":"root"}`)); !ok || got.State != Working || !got.TurnStart || !got.PromptTurns {
		t.Errorf("a prompt must start a turn: %+v", got)
	}
	ended := []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}
	for _, event := range []string{"Stop", "StopFailure"} {
		got, ok := FromClaudeHook([]byte(`{"hook_event_name":"` + event + `","session_id":"root"}`))
		if !ok || got.State != Idle || got.SessionEnd || !reflect.DeepEqual(got.InputUpdates, ended) {
			t.Errorf("%s must end execution and every request: %+v", event, got)
		}
	}
	if got, _ := FromClaudeHook([]byte(`{"hook_event_name":"Stop","session_id":"root"}`)); !got.Stop {
		t.Errorf("a main agent's first stop must be one Aether may hold back: %+v", got)
	}
	for _, payload := range []string{
		`{"hook_event_name":"Stop","session_id":"root","stop_hook_active":true}`,
		`{"hook_event_name":"StopFailure","session_id":"root"}`,
		`{"hook_event_name":"Stop","session_id":"root","background_tasks":[{"id":"a","type":"local_agent"}]}`,
	} {
		if got, _ := FromClaudeHook([]byte(payload)); got.Stop {
			t.Errorf("%s must never be held back: %+v", payload, got)
		}
	}
	for _, tc := range []struct {
		tasks string
		want  Report
	}{
		{`[{"id":"a","type":"local_agent"},{"id":"m","type":"monitor_mcp"},{"id":"s","type":"local_bash"}]`, Report{State: Working, Tasks: 2}},
		{`[{"id":"w","type":"local_workflow"}]`, Report{State: Working, Tasks: 1}},
		{`[{"id":"m","type":"monitor_mcp"}]`, Report{State: Working, Tasks: 1, Tools: true}},
		{`[{"id":"s","type":"local_bash","description":"dev server"}]`, Report{State: Idle, TurnEnd: TurnDone, InputUpdates: ended}},
	} {
		got, ok := FromClaudeHook([]byte(`{"hook_event_name":"Stop","background_tasks":` + tc.tasks + `}`))
		if !ok || got.State != tc.want.State || got.Reason != "" || got.TurnEnd != tc.want.TurnEnd || got.Tasks != tc.want.Tasks ||
			got.Tools != tc.want.Tools || !reflect.DeepEqual(got.InputUpdates, tc.want.InputUpdates) {
			t.Errorf("Stop with background tasks %s = %+v, want %+v", tc.tasks, got, tc.want)
		}
	}
	got, ok := FromClaudeHook([]byte(`{"hook_event_name":"SessionEnd","session_id":"root"}`))
	if !ok || !got.SessionEnd || len(got.InputUpdates) != 1 || got.InputUpdates[0].Operation != "replace" || got.InputUpdates[0].Requests == nil {
		t.Fatalf("terminated session did not clear its request snapshot as a session's end: %+v", got)
	}
}

// A subagent's hooks, including a background one's after the main turn
// ended, never say the main agent works: the run would flap between running
// and its turn end. They only keep the run alive. Its question still opens in
// its own scope.
func TestClaudeSubagentHooksLeaveTheTurnAlone(t *testing.T) {
	for _, payload := range []string{
		`{"hook_event_name":"SubagentStart","session_id":"root","agent_id":"subsession"}`,
		`{"hook_event_name":"PreToolUse","tool_name":"Bash","session_id":"root","agent_id":"subsession","tool_use_id":"t"}`,
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","session_id":"root","agent_id":"subsession","tool_use_id":"t"}`,
		`{"hook_event_name":"PostToolUseFailure","tool_name":"Bash","session_id":"root","agent_id":"subsession","tool_use_id":"t"}`,
	} {
		if got, ok := FromClaudeHook([]byte(payload)); !ok || got.State != "" || !got.Subagent {
			t.Errorf("subagent hook %s reported %+v, want liveness only", payload, got)
		}
	}
	for _, payload := range []string{
		`{"hook_event_name":"SubagentStop","session_id":"root","agent_id":"subsession"}`,
		`{"hook_event_name":"SubagentStop","session_id":"root"}`,
		`{"hook_event_name":"Stop","session_id":"root","agent_id":"subsession"}`,
	} {
		if got, ok := FromClaudeHook([]byte(payload)); ok {
			t.Errorf("subagent stop %s reported %+v", payload, got)
		}
	}
	got, ok := FromClaudeHook([]byte(`{"hook_event_name":"PostToolUse","tool_name":"AskUserQuestion","session_id":"root","agent_id":"subsession","tool_use_id":"q"}`))
	if !ok || got.State != "" || len(got.InputUpdates) != 1 || got.InputUpdates[0].Operation != "close" {
		t.Fatalf("subagent's answered question = %+v, want only its close", got)
	}
	got, ok = FromClaudeHook([]byte(`{"hook_event_name":"PreToolUse","tool_name":"Bash","session_id":"root","tool_use_id":"t"}`))
	if !ok || got.State != Working {
		t.Fatalf("main agent tool use = %+v, want working", got)
	}
}

// Claude Code 2.1.112 StopFailure payloads: a usage limit, and a transient
// 429 that shares its error kind.
func TestClaudeStopFailureUsageLimit(t *testing.T) {
	limit := "You've hit your session limit · resets 3pm (UTC)"
	ended := []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}
	got, ok := FromClaudeHook([]byte(`{"session_id":"s1","transcript_path":"/root/.claude/projects/x/s1.jsonl","cwd":"/workspace","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"` + limit + `"}`))
	if want := (Report{State: Idle, Reason: limit, InputUpdates: ended, SessionID: "s1", UsageLimit: true, PromptTurns: true}); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("usage limit = %+v, mapped=%v; want %+v", got, ok, want)
	}
	got, ok = FromClaudeHook([]byte(`{"session_id":"s1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"API Error: Server is temporarily limiting requests (not your usage limit) · Rate limited"}`))
	if want := (Report{State: Idle, TurnEnd: TurnFailed, InputUpdates: ended, SessionID: "s1", PromptTurns: true}); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("transient 429 = %+v, mapped=%v; want %+v", got, ok, want)
	}
}

// The exact reasons reporters staged before turn_end and tasks send, and
// only those, say what those values say.
func TestLegacyReasons(t *testing.T) {
	for _, tc := range []struct {
		state   State
		reason  string
		turnEnd TurnEnd
		tasks   int
	}{
		{Idle, "agent idle", TurnDone, 0},
		{Idle, "agent failed", TurnFailed, 0},
		{Idle, "turn cancelled", TurnCancelled, 0},
		{Working, "working in background: 1 task", "", 1},
		{Working, "working in background: 2 tasks", "", 2},
		{Working, "working in background: 17 tasks", "", 17},
		{Working, "agent idle", "", 0},
		{Idle, "working in background: 1 task", "", 0},
		{Working, "working in background", "", 0},
		{Working, "working in background: 1 tasks", "", 0},
		{Working, "working in background: +2 tasks", "", 0},
		{Working, "working in background: 0 tasks", "", 0},
		{Idle, "agent idle ", "", 0},
		{Idle, "Agent failed", "", 0},
		{Idle, "agent reported failure", "", 0},
	} {
		if turnEnd, tasks := Legacy(tc.state, tc.reason); turnEnd != tc.turnEnd || tasks != tc.tasks {
			t.Errorf("Legacy(%s, %q) = %q, %d; want %q, %d", tc.state, tc.reason, turnEnd, tasks, tc.turnEnd, tc.tasks)
		}
	}
}

// The reported values decide the reason the scheduler reads; any other text
// is shown as the reporter's own.
func TestStateReasonComesFromValues(t *testing.T) {
	limit := "You've hit your session limit · resets 3pm (UTC)"
	for _, tc := range []struct {
		state      State
		turnEnd    TurnEnd
		tasks      int
		usageLimit bool
		text, want string
	}{
		{Idle, TurnDone, 0, false, "", ReasonIdle},
		{Idle, TurnFailed, 0, false, "", ReasonFailed},
		{Idle, TurnCancelled, 0, false, "", ReasonCancelled},
		{Idle, TurnDone, 0, false, "needs input: which one?", ReasonIdle},
		{Working, "", 3, false, "", "working in background: 3 tasks"},
		{Idle, "", 0, false, "agent failed", ReasonFailed},
		{Idle, "", 0, true, limit, limit},
		{Idle, "", 0, false, limit, "agent: " + limit},
		{Idle, "", 0, true, "Usage limit reached on x", "agent: Usage limit reached on x"},
		{Idle, "", 0, false, "needs input: which one?", "agent: needs input: which one?"},
		{Idle, "", 0, false, "agent reported failure", "agent: agent reported failure"},
		{Idle, "", 0, false, "agent: reported success", "agent: agent: reported success"},
		{Idle, "", 0, false, "stalled: possibly — no output", "agent: stalled: possibly — no output"},
		{Working, "", 0, false, "working in background", "agent: working in background"},
		{Idle, "", 0, false, "", ""},
		{"", "", 0, false, "agent idle", ""},
	} {
		if got := StateReason(tc.state, tc.turnEnd, tc.tasks, tc.usageLimit, tc.text); got != tc.want {
			t.Errorf("StateReason(%s, %q, %d, %v, %q) = %q, want %q", tc.state, tc.turnEnd, tc.tasks, tc.usageLimit, tc.text, got, tc.want)
		}
	}
}

func TestParseState(t *testing.T) {
	for _, state := range []State{Working, Idle} {
		if got, ok := ParseState(string(state)); !ok || got != state {
			t.Errorf("ParseState(%q) = %q, %v", state, got, ok)
		}
	}
	for _, bad := range []string{"", "Working", "idle", "running"} {
		if _, ok := ParseState(bad); ok {
			t.Errorf("accepted invalid execution state %q", bad)
		}
	}
}

func runExtension(t *testing.T, scenario string) ([]Report, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("native extension needs a POSIX reporter")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skipf("bun is not installed: %v", err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "reports")
	reporter := filepath.Join(dir, "reporter")
	body := "#!/bin/sh\nprintf '%s\\n' \"$4\" >> " + log + "\n"
	if scenario == "unreachable" {
		body += "echo 'coordination socket unavailable' >&2\n"
	}
	mustWriteFile(t, reporter, body, 0o700)
	staged := strings.Replace(string(PiExtension), "const REPORTER = '"+ReporterCommand+"'", "const REPORTER = '"+reporter+"'", 1)
	mustWriteFile(t, filepath.Join(dir, "status.ts"), staged, 0o600)
	mustWriteFile(t, filepath.Join(dir, "status-copy.ts"), staged, 0o600)
	driver, err := os.ReadFile(filepath.Join("testdata", "drive.ts"))
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(dir, "drive.ts"), string(driver), 0o600)
	cmd := exec.Command(bun, "run", "drive.ts", scenario, log)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("extension scenario %s: %v\n%s", scenario, err, out)
	}
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var reports []Report
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var report Report
		if err := json.Unmarshal([]byte(line), &report); err != nil {
			t.Fatalf("decode native report: %v (%s)", err, line)
		}
		// These assertions cover execution/request transitions, not callback
		// counts. Identical Working reports are liveness heartbeats, exercised
		// through the production stall detector by the scheduler regression.
		if len(reports) != 0 && reflect.DeepEqual(reports[len(reports)-1], report) {
			continue
		}
		reports = append(reports, report)
	}
	return reports, string(out)
}

func mustWriteFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionExecutionLifetimes(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		states   []State
	}{
		{"turn", []State{Working, Idle}},
		{"late-message", []State{Idle}},
		{"settled", []State{Idle}},
		{"idle-later", []State{Idle}},
		{"foreign-owner", nil},
		{"will-continue", nil},
		{"double", []State{Working, Idle}},
		{"omp-background", []State{Working, Idle}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			reports, _ := runExtension(t, tc.scenario)
			var states []State
			for _, report := range reports {
				states = append(states, report.State)
				if len(report.InputUpdates[0].Requests) != 0 {
					t.Fatalf("execution event fabricated input: %+v", report)
				}
			}
			if !reflect.DeepEqual(states, tc.states) {
				t.Fatalf("execution = %v, want %v", states, tc.states)
			}
			if tc.scenario == "turn" && reports[0].SessionID != "root" {
				t.Fatalf("a turn's report without its session: %+v", reports[0])
			}
		})
	}
}

func TestExtensionCorrelatedRequests(t *testing.T) {
	reports, _ := runExtension(t, "requests")
	want := [][]domain.RunInputRequest{
		{},
		{{ID: "same", SessionID: "root", Kind: "question"}},
		{{ID: "same", SessionID: "root", Kind: "question"}, {ID: "same", SessionID: "child", Kind: "permission"}},
		{{ID: "same", SessionID: "child", Kind: "permission"}},
		{},
		{},
	}
	if len(reports) != len(want) {
		t.Fatalf("reports = %+v", reports)
	}
	for i, requests := range want {
		if !reflect.DeepEqual(reports[i].InputUpdates[0].Requests, requests) {
			t.Errorf("snapshot %d = %+v, want %+v", i, reports[i], requests)
		}
		state := Working
		if i == len(want)-1 {
			state = Idle
		}
		if reports[i].State != state {
			t.Errorf("request changed execution: %+v", reports[i])
		}
	}
}

func TestExtensionPromptSurvivesSettlement(t *testing.T) {
	reports, _ := runExtension(t, "ui-prompt")
	if len(reports) != 4 {
		t.Fatalf("reports = %+v", reports)
	}
	open := reports[1].InputUpdates[0].Requests
	if len(open) != 1 || open[0].Kind != "extension_ui" || open[0].SessionID != "root" || open[0].ID == "" {
		t.Fatalf("prompt identity = %+v", open)
	}
	if reports[2].State != Idle || !reflect.DeepEqual(reports[2].InputUpdates[0].Requests, open) {
		t.Fatalf("settlement cleared an unresolved prompt: %+v", reports[2])
	}
	if reports[3].State != Idle || len(reports[3].InputUpdates[0].Requests) != 0 {
		t.Fatalf("dismissal fabricated execution or retained prompt: %+v", reports[3])
	}
}

func TestExtensionWarnsReporterFailureOnce(t *testing.T) {
	_, out := runExtension(t, "unreachable")
	if strings.Count(out, "coordination socket unavailable") != 1 {
		t.Fatalf("reporter diagnostics = %q", out)
	}
}

// A mail wake's text reaching Claude Code as a submitted prompt starts no
// turn, wrapped in the harness's words or naming another CLI path; any
// other prompt does, and every report says so.
func TestClaudeMailWakeStartsNoPromptTurn(t *testing.T) {
	wake := protocol.CoordInboxContext(2) + protocol.CoordReportReminder
	for name, prompt := range map[string]string{
		"as sent":          wake,
		"wrapped":          "Stop hook feedback:\n" + wake,
		"another CLI path": strings.ReplaceAll(wake, "/usr/local/bin/aether-internal", "/usr/local/bin/cloudfield-internal"),
	} {
		payload, _ := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": "root", "prompt": prompt})
		if got, ok := FromClaudeHook(payload); !ok || got.State != Working || got.TurnStart || !got.PromptTurns {
			t.Errorf("%s: mail wake prompt = %+v, %v; want working with no turn start", name, got, ok)
		}
	}
	for _, prompt := range []string{"us-east", "Cloudfield has a question for you", "Cloudfield has 2 open questions"} {
		payload, _ := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": "root", "prompt": prompt})
		if got, ok := FromClaudeHook(payload); !ok || !got.TurnStart || !got.PromptTurns {
			t.Errorf("prompt %q = %+v, %v; want a turn start", prompt, got, ok)
		}
	}
	if got, ok := FromClaudeHook([]byte(`{"hook_event_name":"PreToolUse","session_id":"root","tool_name":"Bash"}`)); !ok || got.TurnStart || !got.PromptTurns {
		t.Errorf("tool use = %+v, %v; want prompt_turns and no turn start", got, ok)
	}
}
