package ops

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// storedLog answers run.acp.history and run.acp.item from items, whose
// seqs are their positions from 1.
func storedLog(f *fakeServer, items []map[string]any) {
	raw := make([]json.RawMessage, len(items))
	for i, it := range items {
		it["seq"] = i + 1
		raw[i], _ = json.Marshal(it)
	}
	f.answers[protocol.MethodRunACPHistory] = func(params json.RawMessage) (any, error) {
		var p protocol.RunACPHistoryParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		end := len(raw)
		if p.BeforeSeq > 0 {
			end = min(end, int(p.BeforeSeq)-1)
		}
		start := max(0, end-p.Limit)
		frames := []protocol.ACPFrame{}
		for i := start; i < end; i++ {
			frames = append(frames, protocol.ACPFrame{Seq: int64(i + 1), Item: raw[i]})
		}
		return protocol.RunACPHistoryResult{Frames: frames, OldestSeq: 1}, nil
	}
	f.answers[protocol.MethodRunACPItem] = func(params json.RawMessage) (any, error) {
		var p protocol.RunACPItemParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return protocol.RunACPItemResult{Item: raw[p.Seq-1]}, nil
	}
}

func segment(id, parent, text string) map[string]any {
	return map[string]any{"kind": "message", "time": "2026-11-29T10:00:00Z",
		"message": map[string]any{"role": "assistant", "message_id": id, "parent_id": parent, "text": text}}
}

func toolCall(id, title, output string) map[string]any {
	return map[string]any{"kind": "tool_call", "time": "2026-11-29T10:00:00Z",
		"tool_call": map[string]any{"id": id, "title": title, "status": "completed", "exit_code": 0, "output": output}}
}

func messagesOf(out map[string]any) (texts, tools []string) {
	for _, m := range out["untrusted"].(map[string]any)["messages"].([]any) {
		row := m.(map[string]any)
		if tool, ok := row["tool"].(string); ok {
			tools = append(tools, tool)
			continue
		}
		texts = append(texts, row["text"].(string))
	}
	return texts, tools
}

// A busy session's newest stored items are tool calls with long output and
// the fragments of its messages. The messages view returns the agent's own
// messages whole and leaves the tool calls out, or reduces each to a line.
func TestSessionHistoryMessages(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	wall := strings.Repeat("make: *** error\n", 400)
	storedLog(f, []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "message_id": "u1", "text": "fix it"}},
		segment("m1", "", "I will "),
		segment("m1", "", "look."),
		toolCall("t1", "go test ./...", wall),
		segment("s1", "t9", "a subagent's words"),
		{"kind": "thought", "message": map[string]any{"role": "assistant", "message_id": "m2", "text": "thinking"}},
		segment("m2", "", "The test "),
		toolCall("t2", "make\nlint", wall),
		toolCall("t2", "make\nlint", wall),
		segment("m2", "", "fails."),
		toolCall("t3", "git push", wall),
		segment("m3", "", "Pushed."),
	})

	text, out := run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 2})
	texts, tools := messagesOf(out)
	if want := []string{"The test fails.", "Pushed."}; fmt.Sprint(texts) != fmt.Sprint(want) || len(tools) != 0 ||
		out["next_before"] != "4" || text != "2 whole messages of session run-1's agent, oldest first. Older ones: before 4." {
		t.Fatalf("messages = %q %v, tools %v, next_before %v", text, texts, tools, out["next_before"])
	}
	if len(jsonOf(t, out)) > 400 {
		t.Fatalf("the messages view carries %d bytes of a session whose tool output is a wall", len(jsonOf(t, out)))
	}
	text, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 2, "before": out["next_before"]})
	if texts, _ = messagesOf(out); fmt.Sprint(texts) != "[I will look.]" || out["next_before"] != nil || text != "1 whole messages of session run-1's agent, oldest first." {
		t.Fatalf("older page = %q %v, next_before %v", text, texts, out["next_before"])
	}

	_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages", "tools": true})
	texts, tools = messagesOf(out)
	if want := []string{"go test ./... (completed, exit 0)", "make lint (completed, exit 0)", "git push (completed, exit 0)"}; fmt.Sprint(tools) != fmt.Sprint(want) ||
		fmt.Sprint(texts) != "[I will look. The test fails. Pushed.]" {
		t.Fatalf("with tools: messages %v, tools %v", texts, tools)
	}
	if strings.Contains(trusted(t, out), "Pushed") {
		t.Fatalf("an agent's message is outside untrusted: %v", out)
	}

	terminal := testRun
	terminal.ACP, terminal.Mode = false, "tui"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: terminal})
	if text, _, failed := try(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); !failed || !strings.Contains(text, "runs in a terminal") {
		t.Fatalf("messages of a terminal session = %q", text)
	}
}

// A message is whole even when its segments span more stored items than
// one read of the server returns, and a page that would pass the text
// budget ends at a message boundary.
func TestSessionHistoryMessagesAcrossPages(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	var items []map[string]any
	var long strings.Builder
	for i := range scanPage + 50 {
		part := fmt.Sprintf("part %d. ", i)
		long.WriteString(part)
		items = append(items, segment("long", "", part), toolCall(fmt.Sprint("t", i), "ls", ""))
	}
	half := strings.Repeat("x", historyText/2+1)
	items = append(items, segment("a", "", half), segment("b", "", half))
	storedLog(f, items)

	_, out := run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	texts, _ := messagesOf(out)
	if len(texts) != 1 || texts[0] != half || out["next_before"] == nil {
		t.Fatalf("first page holds %d messages, next_before %v; want the newest alone under the budget", len(texts), out["next_before"])
	}
	_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 1, "before": out["next_before"]})
	if texts, _ = messagesOf(out); len(texts) != 1 || texts[0] != half {
		t.Fatalf("second page = %d messages", len(texts))
	}
	_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if texts, _ = messagesOf(out); len(texts) != 1 || texts[0] != long.String() || out["next_before"] != nil {
		t.Fatalf("a message of %d segments came back as %d messages, %d of %d characters", scanPage+50, len(texts), len(strings.Join(texts, "")), long.Len())
	}
}

// A tool call can sit inside a message. A page that would end on it ends
// before the message instead, so no page returns half of one.
func TestSessionHistoryMessagesToolInside(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	first, second := strings.Repeat("a", historyText/2), strings.Repeat("b", historyText/2-10)
	storedLog(f, []map[string]any{segment("old", "", "Starting."), segment("k", "", first), toolCall("t1", "go build ./...", ""),
		segment("k", "", second), segment("new", "", "0123456789")})
	var texts []string
	args := map[string]any{"run_id": "run-1", "view": "messages", "tools": true}
	for page := 0; page < 4; page++ {
		_, out := run(t, cs, "aether_session_history", args)
		got, _ := messagesOf(out)
		texts = append(got, texts...)
		next, more := out["next_before"]
		if !more {
			break
		}
		args["before"] = next
	}
	if want := []string{"Starting.", first + second, "0123456789"}; fmt.Sprint(texts) != fmt.Sprint(want) {
		lens := []int{}
		for _, text := range texts {
			lens = append(lens, len(text))
		}
		t.Fatalf("paging returned messages of %v characters, want %d, %d and %d, each once", lens, len(want[0]), len(want[1]), len(want[2]))
	}
}

// A text returned short says so, with the cursor that returns the rest: a
// message past the page's budget, and a stored item past its 2000
// characters.
func TestSessionHistoryCuts(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	whole := strings.Repeat("0123456789", historyText/4)
	storedLog(f, []map[string]any{segment("m1", "", whole[:10000]), toolCall("t1", "ls", ""), segment("m1", "", whole[10000:])})

	_, out := run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	row := out["untrusted"].(map[string]any)["messages"].([]any)[0].(map[string]any)
	mark, _ := row["cut"].(map[string]any)
	if mark == nil || mark["of"] != float64(len(whole)) || mark["chars"] != float64(historyText) || row["text"] != whole[:historyText] {
		t.Fatalf("a %d-character message came back as %d characters with cut %v", len(whole), len(row["text"].(string)), mark)
	}
	got := row["text"].(string)
	for mark != nil {
		_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		got += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	if got != whole {
		t.Fatalf("following more returned %d characters, want the message's %d", len(got), len(whole))
	}

	_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "limit": 1})
	frame := out["untrusted"].(map[string]any)["conversation"].([]any)[0].(map[string]any)
	if mark, _ = frame["cut"].(map[string]any); mark == nil {
		t.Fatalf("a stored item cut at 2000 characters carries no cut: %v", frame)
	}
	item := strings.TrimSuffix(frame["item"].(string), "…")
	for mark != nil {
		_, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		item += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	var stored storedItem
	if err := json.Unmarshal([]byte(item), &stored); err != nil || stored.Message.Text != whole[10000:] {
		t.Fatalf("following more on a stored item returned %d characters that do not decode to it: %v", len(item), err)
	}
	for _, bad := range []string{"x", "i3", "m1.3", "i9.-1", "m3.1.0", "i3.999999"} {
		if text, _, failed := try(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "more": bad}); !failed {
			t.Fatalf("more %q = %q, want a refusal", bad, text)
		}
	}
}

// A report's summary reaches the default history read cut at 600
// characters; the cut is marked, and the reports view returns every report
// whole, a page at a time.
func TestSessionHistoryReports(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	storedLog(f, nil)
	var events []protocol.Event
	for i := 1; i <= 9; i++ {
		ev := reportEvent("run-1", "success", fmt.Sprintf("report %d %s end %d", i, strings.Repeat("x", 3900), i))
		ev.Seq = uint64(i * 10)
		events = append(events, ev)
	}
	f.answers[protocol.MethodWorkspaceTimeline] = func(raw json.RawMessage) (any, error) {
		var p protocol.WorkspaceTimelineParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		// Two events a read, as a filtered timeline page can hold few.
		var page []protocol.Event
		for _, ev := range events {
			if p.BeforeSeq == 0 || ev.Seq < p.BeforeSeq {
				page = append(page, ev)
			}
		}
		res := protocol.WorkspaceTimelineResult{Events: page[max(0, len(page)-2):]}
		if len(page) > 2 {
			res.More, res.OlderSeq = true, res.Events[0].Seq
		}
		return res, nil
	}

	_, out := run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1"})
	newest := out["untrusted"].(map[string]any)["reports"].([]any)[0].(map[string]any)
	if len([]rune(newest["summary"].(string))) != maxText+1 || newest["cut"] != wholeIn {
		t.Fatalf("the default read's report = %d characters, cut %v", len([]rune(newest["summary"].(string))), newest["cut"])
	}

	var ends []string
	args := map[string]any{"run_id": "run-1", "view": "reports"}
	for page := 0; page < 5; page++ {
		_, out = run(t, cs, "aether_session_history", args)
		reps := out["untrusted"].(map[string]any)["reports"].([]any)
		if page == 0 && len(reps) != 6 {
			t.Fatalf("first page holds %d reports, want the 6 that fit %d characters", len(reps), historyText)
		}
		for _, rep := range reps {
			summary := rep.(map[string]any)["summary"].(string)
			if rep.(map[string]any)["cut"] != nil || len(summary) < 3900 {
				t.Fatalf("the reports view returned a report cut: %d characters", len(summary))
			}
			ends = append(ends, summary[strings.LastIndex(summary, " ")+1:])
		}
		next, more := out["next_before"]
		if !more {
			break
		}
		args["before"] = next
	}
	if want := "9 8 7 6 5 4 3 2 1"; strings.Join(ends, " ") != want {
		t.Fatalf("the reports view paged %q, want %q", strings.Join(ends, " "), want)
	}
	if _, out = run(t, cs, "aether_session_history", map[string]any{"run_id": "run-1", "view": "reports", "limit": 2}); len(out["untrusted"].(map[string]any)["reports"].([]any)) != 2 || out["next_before"] != "80" {
		t.Fatalf("limit 2 = %v", out)
	}
}
