package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestSideQuestionActivityRequiresSeparateAssistantConsent(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "mycli", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	path := e.sched.cfg.PTY.ItemLogPath(run.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := acphost.OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	add := func(item acphost.Item) {
		t.Helper()
		if appendErr := log.Append(&item); appendErr != nil {
			t.Fatal(appendErr)
		}
	}
	tool := func(c acphost.ToolCall) { add(acphost.Item{Kind: acphost.KindToolCall, ToolCall: &c}) }
	tool(acphost.ToolCall{ID: "1", Title: "old conversation"})
	add(acphost.Item{Kind: acphost.KindReset})
	add(acphost.Item{Kind: acphost.KindPlan, Plan: []acphost.PlanEntry{{Content: "old plan"}}})
	add(acphost.Item{Kind: acphost.KindNotice, Notice: &acphost.Notice{Title: acphost.SwitchedFromStandard}})
	add(acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "Test the parser"}})
	add(acphost.Item{Kind: acphost.KindPlan, Plan: []acphost.PlanEntry{{Content: "check parser", Status: "in_progress"}}})
	add(acphost.Item{Kind: acphost.KindBackground, Tasks: []acphost.Task{{Description: "check syntax"}}})
	tool(acphost.ToolCall{ID: "edit", ParentID: "child", Title: "edit", Diffs: []acphost.Diff{{Path: "parser.go", Patch: "+parse()"}}})
	tool(acphost.ToolCall{ID: "secret", Locations: []acphost.Location{{Path: "config/.env"}}})
	tool(acphost.ToolCall{ID: "test", Title: "running check", Output: "PASSWORD=hidden\nsyntax "})
	for range 130 {
		add(acphost.Item{Kind: acphost.KindThought, Message: &acphost.Message{Text: "private"}})
	}
	tool(acphost.ToolCall{ID: "secret", Output: "sensitive file contents"})
	code := 1
	tool(acphost.ToolCall{ID: "test", Title: "run checks", Status: "failed", ExitCode: &code, Output: "error", RawInput: json.RawMessage(`"private input"`), RawOutput: json.RawMessage(`"private output"`)})
	req := SideQuestionRequest{Mode: run.Mode, Harness: run.Harness, Question: "How is it going?", Assistant: func(_ context.Context, input []byte) (string, error) {
		return string(input), nil
	}}
	old, err := e.sched.AskSideQuestion(t.Context(), run.ID, req)
	if err != nil || strings.Contains(old, "activity") || !strings.Contains(old, "Test the parser") {
		t.Fatalf("Chat-only consent: %s, %v", old, err)
	}
	req.IncludeActivity = true
	data, err := e.sched.AskSideQuestion(t.Context(), run.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Test the parser", "in_progress: check parser", "check syntax", `"subagent":true`, "parser.go", "+parse()", `"exit_code":1`, "failed", "syntax error"} {
		if !strings.Contains(data, want) {
			t.Errorf("missing %q in %s", want, data)
		}
	}
	for _, unwanted := range []string{"private", "hidden", "sensitive file contents", "old plan", "old conversation", "running check"} {
		if strings.Contains(data, unwanted) {
			t.Errorf("unexpected %q in %s", unwanted, data)
		}
	}
	add(acphost.Item{Kind: acphost.KindReset})
	add(acphost.Item{Kind: acphost.KindTurnStart})
	tool(acphost.ToolCall{ID: "config", Diffs: []acphost.Diff{{Path: "values.yaml", Patch: "+password: |\n+  hidden value\n"}}})
	tool(acphost.ToolCall{ID: "stats", Content: []acphost.Content{{Type: "text", Text: "Failures: 1"}, {Type: "text", Text: "2 skipped"}}})
	add(acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "Check the build"}})
	tool(acphost.ToolCall{ID: "build", Title: "Compile", Output: "old output" + strings.Repeat("界", 12000) + "build passed"})
	for range 128 {
		add(acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "assistant", MessageID: "long", Text: strings.Repeat("x", 256)}})
	}
	next, err := e.sched.AskSideQuestion(t.Context(), run.ID, req)
	if err != nil || !strings.Contains(next, `Failures: 1\n2 skipped`) || !strings.Contains(next, "build passed") || strings.Contains(next, "old output") || strings.Contains(next, "parser") || strings.Contains(next, "hidden value") {
		t.Fatalf("after a reset, a long command and a full page of Chat: %s, %v", next[max(0, len(next)-1800):], err)
	}
}

func TestSideQuestionLateToolResultAndReusedID(t *testing.T) {
	t.Parallel()
	var activity sideActivity
	activity.tool(3, &acphost.ToolCall{ID: "build", Status: "failed", Output: "failed"})
	activity.tool(2, &acphost.ToolCall{ID: "build", Status: "in_progress", Output: "build "})
	activity.tool(1, &acphost.ToolCall{ID: "build", Status: "completed", Output: "passed"})
	activity.finish()
	if len(activity.Tools) != 2 || activity.Tools[0].Output != "passed" || activity.Tools[1].Status != "failed" || activity.Tools[1].Output != "build failed" {
		t.Fatalf("want a previous success and one late failure, got %+v", activity.Tools)
	}
}
