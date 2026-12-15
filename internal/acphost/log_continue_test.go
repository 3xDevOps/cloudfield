package acphost

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestLogContinuesAfterContinuationRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "items.jsonl")
	l, err := CreateLogAfter(path, 4812)
	if err != nil {
		t.Fatal(err)
	}
	mark := &protocol.AssistantConversationMark{V: 1, Generation: 3, Agent: "claude", Reason: "new"}
	if err = l.Append(&Item{Kind: KindReset, Conversation: mark}); err != nil {
		t.Fatal(err)
	}
	if err = l.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: "n"}}); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reader", "writer"} {
		open := map[string]func(string) (*Log, error){"writer": OpenLog, "reader": OpenLogReadOnly}[name]
		r, openErr := open(path)
		if openErr != nil {
			t.Fatalf("%s: %v", name, openErr)
		}
		page, histErr := r.History(0x7fffffffffffffff, 10)
		if histErr != nil {
			t.Fatalf("%s: %v", name, histErr)
		}
		if len(page.Items) != 2 || page.Items[0].Seq != 4813 || page.Items[1].Seq != 4814 {
			t.Fatalf("%s: items %+v, want seqs 4813 and 4814", name, page.Items)
		}
		if page.TruncatedBefore || page.OldestSeq != 4813 {
			t.Fatalf("%s: oldest %d truncated %v, want 4813 and not truncated", name, page.OldestSeq, page.TruncatedBefore)
		}
		if got := page.Items[0].Conversation; got == nil || *got != *mark {
			t.Fatalf("%s: reset mark = %+v, want %+v", name, got, mark)
		}
		if _, found, itemErr := r.Item(4812); itemErr != nil || found {
			t.Fatalf("%s: item 4812 found=%v err=%v, want not in this log", name, found, itemErr)
		}
		if name == "writer" {
			if err = r.Append(&Item{Kind: KindNotice, Notice: &Notice{Title: "m"}}); err != nil {
				t.Fatal(err)
			}
			if r.LastSeq() != 4815 {
				t.Fatalf("last seq = %d, want 4815", r.LastSeq())
			}
		}
		_ = r.Close()
	}
	if _, err = CreateLogAfter(path, 1); err == nil {
		t.Fatal("CreateLogAfter over an existing log succeeded")
	}
}

func TestClosedItemKeepsNoToolResultBody(t *testing.T) {
	line := 3
	it := Item{Kind: KindToolCall, Raw: json.RawMessage(`{"r":1}`), ToolCall: &ToolCall{
		ID: "t1", Title: "run.get", ToolName: "mcp__aether__run_get", Status: "completed",
		Locations: []Location{{Path: "/w/a.go", Line: &line}},
		Content:   []Content{{Type: "text", Text: "secret body"}},
		Diffs:     []Diff{{Path: "a.go", Patch: "+x"}},
		RawInput:  json.RawMessage(`{"run_id":"run-1"}`), RawOutput: json.RawMessage(`{"body":"secret"}`),
		Output: "secret output",
	}}
	closed := it.Closed()
	tc := closed.ToolCall
	if closed.Raw != nil || tc.Content != nil || tc.Diffs != nil || tc.RawInput != nil || tc.RawOutput != nil || tc.Output != "" || !closed.Truncated {
		t.Fatalf("closed item keeps a result body: %+v %+v", closed, tc)
	}
	if tc.ID != "t1" || tc.Title != "run.get" || tc.ToolName != "mcp__aether__run_get" || tc.Status != "completed" || len(tc.Locations) != 1 {
		t.Fatalf("closed item lost its call: %+v", tc)
	}
	if it.ToolCall.Output != "secret output" || it.Raw == nil {
		t.Fatal("Closed changed the item it copied")
	}
	wf := Item{Kind: KindToolCall, ToolCall: &ToolCall{ID: "t2", Title: "workflow", Status: "completed", Task: &ToolTask{ID: "task-1",
		Type: "local_workflow", Status: "completed", Workflow: &Workflow{Name: "review", Logs: []string{"secret log"}, Agents: []WorkflowAgent{
			{Index: 1, Label: "reader", State: "done", Prompt: "secret prompt", Result: "secret result"},
			{Index: 2, Label: "checker", State: "failed", Error: "secret error"},
		}}}}}
	closedWF := wf.Closed()
	b, err := json.Marshal(closedWF)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") || !closedWF.Truncated {
		t.Fatalf("closed workflow keeps a body: %s", b)
	}
	if w := closedWF.ToolCall.Task.Workflow; w.Name != "review" || len(w.Agents) != 2 || w.Agents[0].Label != "reader" || w.Agents[1].State != "failed" {
		t.Fatalf("closed workflow lost its agents: %+v", w)
	}
	if wf.ToolCall.Task.Workflow.Agents[0].Prompt != "secret prompt" {
		t.Fatal("Closed changed the workflow it copied")
	}
	action := Item{Kind: KindNotice, Notice: &Notice{Severity: "warning", Title: "Merge failed", Description: "secret forge response",
		Action: &protocol.AssistantAction{Method: "run.pr.merge", Summary: "Merge the pull request", Outcome: "failed",
			Target: protocol.AssistantActionTarget{RunID: "run-1"}, Error: "secret forge response"}}}
	closedAction := action.Closed()
	if b, err := json.Marshal(closedAction); err != nil || strings.Contains(string(b), "secret") || !closedAction.Truncated {
		t.Fatalf("closed action notice keeps a result body: %s, %v", b, err)
	}
	if a := closedAction.Notice.Action; a.Method != "run.pr.merge" || a.Summary == "" || a.Outcome != "failed" || a.Target.RunID != "run-1" ||
		closedAction.Notice.Title != "Merge failed" {
		t.Fatalf("closed action notice lost what it records: %+v", closedAction.Notice)
	}
	if action.Notice.Action.Error == "" {
		t.Fatal("Closed changed the notice it copied")
	}
	msg := Item{Kind: KindMessage, Message: &Message{Role: "user", Text: "hi"}}
	if got := msg.Closed(); got.Truncated || got.Message.Text != "hi" {
		t.Fatalf("a message changed on close: %+v", got)
	}
}
