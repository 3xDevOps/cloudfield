package ops

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// wireItem is the size past which storedLog sends an item in a shortened
// form, as the server does past its wire limit.
const wireItem = 32 << 10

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
			frame := protocol.ACPFrame{Seq: int64(i + 1), Item: raw[i]}
			if len(raw[i]) > wireItem {
				var short map[string]any
				_ = json.Unmarshal(raw[i], &short)
				short["truncated"] = true
				if m, ok := short["message"].(map[string]any); ok {
					m["text"] = m["text"].(string)[:min(4096, len(m["text"].(string)))]
					delete(m, "attachments")
				}
				frame.Item, _ = json.Marshal(short)
				frame.Truncated = true
			}
			frames = append(frames, frame)
		}
		return protocol.RunACPHistoryResult{Frames: frames, OldestSeq: 1}, nil
	}
	f.answers[protocol.MethodRunACPItem] = func(params json.RawMessage) (any, error) {
		var p protocol.RunACPItemParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.Seq < 1 || int(p.Seq) > len(raw) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no such item"}
		}
		return protocol.RunACPItemResult{Item: raw[p.Seq-1]}, nil
	}
}

func textItem(kind, role, id, parent, body string, complete bool) map[string]any {
	return map[string]any{"kind": kind, "turn": 1, "time": "2026-11-29T10:00:00Z",
		"message": map[string]any{"role": role, "message_id": id, "parent_id": parent, "text": body, "complete": complete}}
}

// said is a message of the session's agent as the server stores it: its
// segments, the last marked complete.
func said(id string, segments ...string) []map[string]any {
	var items []map[string]any
	for i, s := range segments {
		items = append(items, textItem("message", "assistant", id, "", s, i == len(segments)-1))
	}
	return items
}

func toolCall(id, status, output string) map[string]any {
	return map[string]any{"kind": "tool_call", "turn": 1, "time": "2026-11-29T10:00:00Z",
		"tool_call": map[string]any{"id": id, "title": "go test ./...", "status": status, "output": output}}
}

func stored(groups ...[]map[string]any) []map[string]any {
	var items []map[string]any
	for _, g := range groups {
		items = append(items, g...)
	}
	return items
}

func one(item map[string]any) []map[string]any { return []map[string]any{item} }

func messageRows(out map[string]any) []map[string]any {
	rows := []map[string]any{}
	for _, m := range out["untrusted"].(map[string]any)["messages"].([]any) {
		rows = append(rows, m.(map[string]any))
	}
	return rows
}

func messageTexts(out map[string]any) []string {
	texts := []string{}
	for _, row := range messageRows(out) {
		texts = append(texts, row["text"].(string))
	}
	return texts
}

// allMessages follows next_before from the newest page and returns every
// row oldest first.
func allMessages(t *testing.T, f *fakeServer, limit int) []map[string]any {
	t.Helper()
	cs := connectorSession(t, f)
	var rows []map[string]any
	args := map[string]any{"run_id": "run-1", "view": "messages", "limit": limit}
	for page := 0; ; page++ {
		if page == 100 {
			t.Fatal("next_before never ended")
		}
		_, out := run(t, cs, "cloudfield_session_history", args)
		rows = append(messageRows(out), rows...)
		next, more := out["next_before"]
		if !more {
			return rows
		}
		if args["before"] == next {
			t.Fatalf("next_before %v repeats", next)
		}
		args["before"] = next
	}
}

// A busy session's newest stored items are tool calls with long output and
// the fragments of its messages. The messages view returns the agent's own
// messages whole, newest page first, and nothing else.
func TestSessionHistoryMessages(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	wall := strings.Repeat("make: *** error\n", 400)
	storedLog(f, stored(
		one(map[string]any{"kind": "turn_start", "turn": 1}),
		one(textItem("message", "user", "u1", "", "fix it", true)),
		said("m1", "I will ", "look.", ""),
		one(toolCall("t1", "completed", wall)),
		one(textItem("message", "assistant", "s1", "t9", "a subagent's words", true)),
		one(textItem("thought", "assistant", "m2", "", "thinking", true)),
		said("m2", "The test ", "fails."),
		one(toolCall("t2", "in_progress", wall)), one(toolCall("t2", "completed", wall)),
		said("m3", "Pushed."),
		one(toolCall("t3", "completed", wall)),
	))

	text, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 2})
	if want := []string{"The test fails.", "Pushed."}; fmt.Sprint(messageTexts(out)) != fmt.Sprint(want) ||
		out["next_before"] != "9" || text != "2 messages of session run-1's agent, oldest first. Older ones: before 9." {
		t.Fatalf("messages = %q %v, next_before %v", text, messageTexts(out), out["next_before"])
	}
	if row := messageRows(out)[0]; row["seq"] != float64(9) || row["at"] != "2026-11-29T10:00:00Z" || row["cut"] != nil || row["partial"] != nil {
		t.Fatalf("row = %v", row)
	}
	if len(jsonOf(t, out)) > 400 {
		t.Fatalf("the messages view carries %d bytes of a session whose tool output is a wall", len(jsonOf(t, out)))
	}
	if strings.Contains(trusted(t, out), "Pushed") {
		t.Fatalf("an agent's message is outside untrusted: %v", out)
	}
	text, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 2, "before": out["next_before"]})
	if fmt.Sprint(messageTexts(out)) != "[I will look.]" || out["next_before"] != nil || text != "1 messages of session run-1's agent, oldest first." {
		t.Fatalf("older page = %q %v, next_before %v", text, messageTexts(out), out["next_before"])
	}

	terminal := testRun
	terminal.ACP, terminal.Mode = false, "tui"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: terminal})
	f.answers[protocol.MethodRunACPHistory] = notOverACP
	if text, _, failed := try(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); !failed || !strings.Contains(text, "runs in a terminal") {
		t.Fatalf("messages of a terminal session = %q", text)
	}
}

// notOverACP answers run.acp.history as the server does for a session that
// runs in a terminal and recorded nothing over ACP.
var notOverACP = fails(&protocol.Error{Code: protocol.CodeInvalidParams, Message: "session run-1 does not run its agent over ACP"})

// A session that runs in a terminal keeps the conversation it recorded over
// ACP before, as a Background session resumed as a Standard one does: its
// terminal's oldest page leads on to it, and its messages read.
func TestSessionHistoryReadsTheConversationATerminalSessionRecordedBefore(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	terminal := testRun
	terminal.ACP, terminal.Mode = false, "tui"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: terminal})
	f.answers[protocol.MethodTerminalHistory] = returns(protocol.TerminalHistoryResult{Lines: []protocol.TerminalHistoryLine{{Text: "$ omp --resume"}}})
	storedLog(f, stored(one(map[string]any{"kind": "turn_start", "turn": 1}), said("m1", "Fixed."), one(toolCall("t1", "completed", "ok"))))

	text, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1"})
	if out["next_before"] != "acp:0" || !strings.Contains(text, "recorded over ACP") {
		t.Fatalf("the terminal's oldest page = %q, next_before %v; want it to lead on to the recorded conversation", text, out["next_before"])
	}
	text, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "before": out["next_before"], "limit": 2})
	if frames, _ := out["untrusted"].(map[string]any)["conversation"].([]any); len(frames) != 2 || out["next_before"] != "acp:2" {
		t.Fatalf("the recorded conversation = %q %v, next_before %v", text, frames, out["next_before"])
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "before": out["next_before"]})
	if frames, _ := out["untrusted"].(map[string]any)["conversation"].([]any); len(frames) != 1 || out["next_before"] != nil {
		t.Fatalf("the recorded conversation's oldest page = %v, next_before %v", frames, out["next_before"])
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); fmt.Sprint(messageTexts(out)) != "[Fixed.]" {
		t.Fatalf("messages = %v", messageTexts(out))
	}

	f.answers[protocol.MethodRunACPHistory] = notOverACP
	if text, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1"}); out["next_before"] != nil || strings.Contains(text, "ACP") {
		t.Fatalf("a terminal session that recorded nothing over ACP = %q, next_before %v", text, out["next_before"])
	}
}

// Whatever the page size, following next_before returns every message once
// and whole: message ids repeat across turns, a thought or a tool call can
// sit between two messages of one id, and a message can span more stored
// items than one read of the server returns.
func TestSessionHistoryMessagesPageWithoutSplitsOrRepeats(t *testing.T) {
	f := newFake(t)
	var long []string
	for i := range scanPage + 50 {
		long = append(long, fmt.Sprintf("part %d. ", i))
	}
	second := said("answer", "failed")
	second[0]["turn"] = 2
	half := strings.Repeat("x", historyText/2+1)
	storedLog(f, stored(
		one(map[string]any{"kind": "turn_start", "turn": 1}),
		said("long", long...),
		one(toolCall("bg", "in_progress", "")),
		said("x", "X first half, "),
		one(textItem("thought", "assistant", "x", "", "hm", true)),
		said("x", "X second half."),
		one(toolCall("bg", "completed", "")),
		said("answer", "passed"),
		one(map[string]any{"kind": "turn_start", "turn": 2}),
		second,
		said("a", half), said("b", half),
		said("empty", ""),
	))
	want := []string{strings.Join(long, ""), "X first half, ", "X second half.", "passed", "failed", half, half}
	for _, limit := range []int{1, 2, 3, 50} {
		var got []string
		for _, row := range allMessages(t, f, limit) {
			if row["partial"] != nil || row["cut"] != nil {
				t.Fatalf("limit %d: a whole message is marked %v", limit, row)
			}
			got = append(got, row["text"].(string))
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			lens := []int{}
			for _, text := range got {
				lens = append(lens, len(text))
			}
			t.Fatalf("limit %d: paging returned %d messages of %v characters, want the %d stored, each once and whole", limit, len(got), lens, len(want))
		}
	}
	cs := connectorSession(t, f)
	if _, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); len(messageRows(out)) != 1 {
		t.Fatalf("the newest page holds %d messages, want the one that fits %d characters", len(messageRows(out)), historyText)
	}
}

// A scan reads a bounded number of stored items. A message it cannot read
// to its start is returned as a part and marked, and so is the rest on the
// older page; a message the agent is still writing is marked too.
func TestSessionHistoryMessagesMarkParts(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	items := stored(said("old", "Earlier."), one(textItem("message", "assistant", "m", "", "start ", false)))
	for range scanPage * scanPages {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	items = append(items, textItem("message", "assistant", "m", "", "middle ", false))
	for range scanPage * scanPages {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	items = append(items, textItem("message", "assistant", "m", "", "end.", true), textItem("message", "assistant", "live", "", "Writing", false))
	storedLog(f, items)

	_, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 1})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["text"] != "Writing" || rows[0]["unfinished"] != stillWritten {
		t.Fatalf("a message still being written = %v", rows)
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["text"] != "end." || rows[0]["partial"] != startMissing || out["next_before"] == nil {
		t.Fatalf("a message past the scan's bound = %v, next_before %v", rows, out["next_before"])
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["text"] != "middle " || rows[0]["partial"] != middleOnly || out["next_before"] == nil {
		t.Fatalf("the middle of a message past two scans = %v, next_before %v", rows, out["next_before"])
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if rows := messageRows(out); len(rows) != 2 || rows[0]["text"] != "Earlier." || rows[0]["partial"] != nil ||
		rows[1]["text"] != "start " || rows[1]["partial"] != endMissing || out["next_before"] != nil {
		t.Fatalf("the page with its start = %v, next_before %v", rows, out["next_before"])
	}

	// A server restart ends an open turn without ending its message; later
	// turns follow it.
	storedLog(f, stored(one(textItem("message", "assistant", "cut", "", "The fix is to", false)),
		one(map[string]any{"kind": "turn_end", "turn": 1}), one(map[string]any{"kind": "turn_start", "turn": 2}), said("next", "Done.")))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 2 || rows[0]["text"] != "The fix is to" || rows[0]["unfinished"] != interrupted || rows[1]["partial"] != nil {
		t.Fatalf("a message a restart cut off, with a later turn = %v, want it marked", rows)
	}

	// The same, read from a page that begins below the later turn: the cut
	// message continues nothing on the newer page.
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": "4"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["unfinished"] != interrupted {
		t.Fatalf("a message a restart cut off, on a page of its own = %v, want it marked as never finished", rows)
	}

	// A newer message that fills the page leaves the cut one for the next
	// page, which must not call it the start of that newer message.
	storedLog(f, stored(one(textItem("message", "assistant", "cut", "", "The fix is to", false)),
		one(map[string]any{"kind": "turn_end", "turn": 1}), one(map[string]any{"kind": "turn_start", "turn": 2}), said("next", strings.Repeat("n", historyText-10))))
	if rows := allMessages(t, f, 20); len(rows) != 2 || rows[0]["unfinished"] != interrupted || rows[1]["partial"] != nil {
		t.Fatalf("a cut message left for the next page = %v, want it marked as never finished", rows[0]["partial"])
	}
	// The same below 1999 tool records: the scan ends on the newer message,
	// whose start it has in fact read, and the cut one is not its start.
	items = stored(one(textItem("message", "assistant", "cut", "", "The fix is to", false)),
		one(map[string]any{"kind": "turn_end", "turn": 1}), one(map[string]any{"kind": "turn_start", "turn": 2}), said("next", "Done."))
	for range scanPage*scanPages - 1 {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	storedLog(f, items)
	if rows := allMessages(t, f, 20); len(rows) != 2 || rows[0]["unfinished"] != interrupted || rows[1]["text"] != "Done." {
		t.Fatalf("a cut message below a message the scan ended on = %v, %v", rows[0], rows[1]["partial"])
	}
	// Text still open when a prompt arrives is ended in the next turn: one
	// message, finished.
	late := textItem("message", "assistant", "late", "", "", true)
	late["turn"] = 2
	storedLog(f, stored(one(textItem("message", "assistant", "late", "", "Late words.", false)), one(map[string]any{"kind": "turn_start", "turn": 2}),
		one(late), one(textItem("message", "user", "u2", "", "next task", true))))
	if rows := allMessages(t, f, 20); len(rows) != 1 || rows[0]["text"] != "Late words." || rows[0]["partial"] != nil {
		t.Fatalf("a message ended in the turn after it began = %v, want it whole and unmarked", rows)
	}

	// A message the agent is still writing, under a page's worth of records
	// of a background command: the first page is empty, and the next still
	// says the message may be being written.
	items = one(textItem("message", "assistant", "live", "", "Working on", false))
	for range scanPage * scanPages {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	storedLog(f, items)
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 0 || out["next_before"] != "p2.1.0.0.0.0" {
		t.Fatalf("a page of tool records over a live message = %v, next_before %v", rows, out["next_before"])
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["unfinished"] != stillWritten {
		t.Fatalf("a live message below a page of tool records = %v, want it marked as still being written", rows)
	}

	// A turn the user cancelled: the server ends the open message itself.
	storedLog(f, stored(said("c", "The cause is"), one(map[string]any{"kind": "turn_end", "turn": 1, "stop_reason": "cancelled"}),
		one(map[string]any{"kind": "turn_start", "turn": 2}), said("d", "Done."), one(map[string]any{"kind": "turn_end", "turn": 2, "stop_reason": "end_turn"})))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 2 || rows[0]["unfinished"] != fmt.Sprintf(turnStopped, "cancelled") || rows[1]["partial"] != nil {
		t.Fatalf("the last message of a cancelled turn = %v, want it marked as possibly unfinished", rows)
	}

	// A cancelled reply longer than one scan: the page with its end says the
	// turn was cancelled as well as that the start is on the older page.
	items = one(textItem("message", "assistant", "long", "", "It begins. ", false))
	for range scanPage * scanPages {
		items = append(items, textItem("message", "assistant", "long", "", "more ", false))
	}
	items = append(items, textItem("message", "assistant", "long", "", "and stops", true), map[string]any{"kind": "turn_end", "turn": 1, "stop_reason": "cancelled"})
	storedLog(f, items)
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["partial"] != startMissing || rows[0]["unfinished"] != fmt.Sprintf(turnStopped, "cancelled") {
		t.Fatalf("the end of a long cancelled reply: partial %v, unfinished %v, want both", rows[0]["partial"], rows[0]["unfinished"])
	}

	// The last message of a cancelled turn and a notice after it, under a
	// page's worth of tool records: the empty page hands both on.
	items = said("c", "The cause is")
	for range scanPage*scanPages - 2 {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	items = append(items, map[string]any{"kind": "notice", "turn": 1, "notice": map[string]any{"severity": "info", "title": "Switched to Standard"}},
		map[string]any{"kind": "turn_end", "turn": 1, "stop_reason": "cancelled"})
	storedLog(f, items)
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 0 || out["notices_older"] != float64(1) {
		t.Fatalf("a page of tool records over a cancelled turn's message = %v, notices_older %v", rows, out["notices_older"])
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": out["next_before"]})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["unfinished"] != fmt.Sprintf(turnStopped, "cancelled") || rows[0]["notices_after"] != float64(1) || rows[0]["notice"] != fmt.Sprintf("i%d.0", len(items)-1) {
		t.Fatalf("a cancelled turn's message below a page of tool records = %v, want it marked and its notice counted", rows)
	}
	for _, bad := range []string{"p", "p5", "p5.1.2", "p5.x.0.0.0.0", "p5.1.-1.0.0.0", "px.0.0.0.0.0", "p5.1.0.0.0"} {
		if text, _, failed := try(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "before": bad}); !failed {
			t.Fatalf("before %q = %q, want a refusal", bad, text)
		}
	}

	// The same turn with a stream the agent opened and left empty after its
	// last words: the mark stays with those words.
	storedLog(f, stored(said("c", "The cause is"), said("e", ""), one(map[string]any{"kind": "turn_end", "turn": 1, "stop_reason": "cancelled"})))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["unfinished"] != fmt.Sprintf(turnStopped, "cancelled") {
		t.Fatalf("a cancelled turn's last message, below an empty stream = %v, want it marked", rows)
	}

	// A notice between two messages a page boundary separates stays with
	// the older one.
	big := strings.Repeat("n", historyText/2+1000)
	storedLog(f, stored(said("a", big), one(map[string]any{"kind": "notice", "turn": 1, "notice": map[string]any{"severity": "info", "title": "Switched to Standard"}}), said("b", big)))
	if rows := allMessages(t, f, 20); len(rows) != 2 || rows[0]["notices_after"] != float64(1) || rows[0]["notice"] != "i2.0" || rows[1]["notices_after"] != nil {
		t.Fatalf("a notice between two pages' messages: %v then %v, want it after the older one", rows[0]["notices_after"], rows[1]["notices_after"])
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); out["notices_older"] != float64(1) || out["notice_older"] != "i2.0" {
		t.Fatalf("the newer of those pages: notices_older %v, notice_older %v, want the notice below its message", out["notices_older"], out["notice_older"])
	}

	// A restart the agent survived: an unfinished message, then another one
	// with nothing between them, the newer under 1999 tool records. The scan
	// ends on the newer one, and the older is not its start.
	items = stored(one(textItem("message", "assistant", "a", "", "Before the restart", false)), said("b", "After it."))
	for range scanPage*scanPages - 1 {
		items = append(items, toolCall("bg", "in_progress", "."))
	}
	storedLog(f, items)
	if rows := allMessages(t, f, 20); len(rows) != 2 || rows[0]["partial"] != nil || rows[0]["unfinished"] != interrupted || rows[1]["text"] != "After it." {
		t.Fatalf("an unfinished message below another the scan ended on = %v, want it unfinished and not a part", rows[0])
	}

	// A switch to the agent's terminal and back: what the agent said there
	// is not stored, and the notices that say so are counted.
	notice := func(title string) map[string]any {
		return map[string]any{"kind": "notice", "turn": 1, "notice": map[string]any{"severity": "info", "title": title}}
	}
	storedLog(f, stored(one(notice("Started")), said("a", "Deployed."), one(notice("Switched to Standard")), one(notice("Switched from Standard"))))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	rows := messageRows(out)
	if len(rows) != 1 || rows[0]["notices_after"] != float64(2) || rows[0]["notice"] != "i4.0" || out["notices_older"] != float64(1) {
		t.Fatalf("a message with two notices after it and one before = %v, notices_older %v", rows, out["notices_older"])
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": rows[0]["notice"]}); !strings.Contains(out["untrusted"].(map[string]any)["text"].(string), "Switched from Standard") {
		t.Fatalf("a row's notice read with more = %v", out)
	}

	storedLog(f, []map[string]any{toolCall("t", "completed", "")})
	text, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows, ok := out["untrusted"].(map[string]any)["messages"].([]any); !ok || len(rows) != 0 || text != "0 messages of session run-1's agent, oldest first." {
		t.Fatalf("a session that said nothing = %q %v, want an empty list", text, out)
	}
}

// A text returned short says so, with the cursor that returns the rest: a
// message past the page's budget, and a stored item past its 2000
// characters. Reading a long message costs what is returned, not what is
// stored.
func TestSessionHistoryCuts(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	whole := strings.Repeat("0123456789", historyText/4)
	storedLog(f, stored(said("m1", whole[:10000], whole[10000:30000], whole[30000:]), one(toolCall("t1", "completed", ""))))

	_, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	row := messageRows(out)[0]
	mark, _ := row["cut"].(map[string]any)
	if mark == nil || mark["of"] != float64(len(whole)) || mark["chars"] != float64(historyText) || row["text"] != whole[:historyText] {
		t.Fatalf("a %d-character message came back as %d characters with cut %v", len(whole), len(row["text"].(string)), mark)
	}
	got := row["text"].(string)
	for mark != nil {
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		got += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	if got != whole {
		t.Fatalf("following more returned %d characters, want the message's %d", len(got), len(whole))
	}

	if text, _, failed := try(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": "m5000.0.9000"}); !failed {
		t.Fatalf("a more past the newest stored item = %q, want a refusal", text)
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": "m1.0.9000"}); out["untrusted"].(map[string]any)["text"] != whole[:historyText] {
		t.Fatalf("a more that names a last item past the message = %v, want the message's start", out["cut"])
	}

	// A message that fills a page exactly, with the empty segment that ends it.
	storedLog(f, said("exact", strings.Repeat("q", historyText), ""))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if row = messageRows(out)[0]; row["cut"] != nil || len(row["text"].(string)) != historyText {
		t.Fatalf("a message of exactly a page = %d characters, cut %v, want it whole and unmarked", len(row["text"].(string)), row["cut"])
	}

	// A segment the server stored cut, past the first page of its message.
	stub := textItem("message", "assistant", "kept", "", "tail", true)
	stub["truncated"] = true
	storedLog(f, stored(one(textItem("message", "assistant", "kept", "", strings.Repeat("k", historyText+1000), false)), one(stub)))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	row = messageRows(out)[0]
	lost := row["lost"]
	for mark, _ = row["cut"].(map[string]any); mark != nil; mark, _ = out["cut"].(map[string]any) {
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		if out["lost"] != nil {
			lost = out["lost"]
		}
	}
	if lost != storedShort {
		t.Fatalf("reading a message to its end never said the server stored it cut: lost = %v", lost)
	}

	// Two segments of a page each and the empty one that ends the message:
	// the second page is the last.
	storedLog(f, stored(one(textItem("message", "assistant", "two", "", strings.Repeat("a", historyText), false)),
		one(textItem("message", "assistant", "two", "", strings.Repeat("b", historyText), false)), said("two", "")))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	mark, _ = messageRows(out)[0]["cut"].(map[string]any)
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]}); out["cut"] != nil || out["untrusted"].(map[string]any)["text"] != strings.Repeat("b", historyText) {
		t.Fatalf("the last page of a message carries cut %v", out["cut"])
	}

	// A message far past what a scan keeps of one, in 2000-character segments.
	huge := strings.Repeat("abcdefghij", 30000)
	var parts []string
	for i := 0; i < len(huge); i += 2000 {
		parts = append(parts, huge[i:i+2000])
	}
	storedLog(f, said("huge", parts...))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	row = messageRows(out)[0]
	if mark, _ = row["cut"].(map[string]any); mark == nil || mark["of"] != float64(len(huge)) || row["text"] != huge[:historyText] || out["next_before"] != nil {
		t.Fatalf("a %d-character message came back as %d characters with cut %v, next_before %v", len(huge), len(row["text"].(string)), mark, out["next_before"])
	}
	got = row["text"].(string)
	for mark != nil {
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		got += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	if got != huge {
		t.Fatalf("following more returned %d characters, want the message's %d", len(got), len(huge))
	}
	storedLog(f, stored(said("m1", whole[:10000], whole[10000:30000], whole[30000:]), one(toolCall("t1", "completed", ""))))

	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "limit": 2})
	frame := out["untrusted"].(map[string]any)["conversation"].([]any)[0].(map[string]any)
	if mark, _ = frame["cut"].(map[string]any); mark == nil || mark["whole"] != nil {
		t.Fatalf("a stored item cut at 2000 characters carries cut %v", mark)
	}
	item := strings.TrimSuffix(frame["item"].(string), "…")
	for mark != nil {
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		item += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	var back storedItem
	if err := json.Unmarshal([]byte(item), &back); err != nil || back.Message.Text != whole[30000:] {
		t.Fatalf("following more on a stored item returned %d characters that do not decode to it: %v", len(item), err)
	}
	for _, bad := range []string{"x", "i3", "m1.3", "i9.-1", "m3.1.2", "i3.999999", "m4.0.4", "m9223372036854775807.0.9223372036854775807"} {
		if text, _, failed := try(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": bad}); !failed {
			t.Fatalf("more %q = %q, want a refusal", bad, text)
		}
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "before": "0", "limit": 1}); len(out["untrusted"].(map[string]any)["conversation"].([]any)) != 1 {
		t.Fatalf("before 0 = %v, want the newest item as before", out)
	}

	// Two 18000-character messages the server sends shortened, as their
	// JSON is over its wire limit: each fits a page, so each comes whole.
	escaped := strings.Repeat("<", 18000)
	storedLog(f, stored(said("older", escaped), said("newer", escaped)))
	for _, row := range allMessages(t, f, 20) {
		if row["text"] != escaped || row["cut"] != nil {
			t.Fatalf("a message that fits a page came back as %d characters with cut %v", len(row["text"].(string)), row["cut"])
		}
	}
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"}); len(messageRows(out)) != 1 {
		t.Fatalf("a page holds %d messages of unknown length, want one", len(messageRows(out)))
	}

	// A message of 40 attachments too long for the wire: one call reads a
	// bounded number of them whole.
	var links []map[string]any
	for range 40 {
		link := textItem("message", "assistant", "links", "", "", false)
		link["message"].(map[string]any)["attachments"] = []map[string]any{{"type": "resource_link", "uri": "file:///" + strings.Repeat("d", 40<<10)}}
		links = append(links, link)
	}
	storedLog(f, stored(one(textItem("message", "assistant", "links", "", "See the files.", false)), links, said("links", "")))
	f.calls = nil
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	row = messageRows(out)[0]
	mark, _ = row["cut"].(map[string]any)
	if n := len(called(f, protocol.MethodRunACPItem)); n > wholeReads+1 || row["text"] != "See the files." || mark == nil {
		t.Fatalf("a message of 40 shortened attachments read %d stored items whole and returned %v", n, row)
	}
	listed, _ := row["attachments"].(float64)
	for steps := 0; mark != nil; steps++ {
		f.calls = nil
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		if n := len(called(f, protocol.MethodRunACPItem)); n > wholeReads || steps > 40 {
			t.Fatalf("a more over shortened attachments read %d stored items whole at step %d", n, steps)
		}
		more, _ := out["attachments"].(float64)
		listed += more
		mark, _ = out["cut"].(map[string]any)
	}
	if listed != 40 {
		t.Fatalf("reading a message of 40 attachments to its end listed %v of them", listed)
	}

	// 300 messages of one 40 KiB segment each, which the server sends
	// shortened: a page of one reads one of them whole, and its text is the
	// stored one, not the shortened form.
	big := strings.Repeat("y", 40<<10)
	var many [][]map[string]any
	for i := range 300 {
		many = append(many, said(fmt.Sprint("big", i), big))
	}
	storedLog(f, stored(many...))
	f.calls = nil
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages", "limit": 1})
	row = messageRows(out)[0]
	if mark, _ = row["cut"].(map[string]any); row["text"] != big[:historyText] || mark == nil || mark["of"] != nil {
		t.Fatalf("a message of one shortened segment = %d characters, cut %v", len(row["text"].(string)), mark)
	}
	if n := len(called(f, protocol.MethodRunACPItem)); n != 1 {
		t.Fatalf("a page of one message read %d stored items whole, want 1", n)
	}
	if n := len(called(f, protocol.MethodRunACPHistory)); n != 1 {
		t.Fatalf("a page of one message read %d pages of stored items, want 1", n)
	}
	rest := row["text"].(string)
	for mark != nil {
		_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "more": mark["more"]})
		rest += out["untrusted"].(map[string]any)["text"].(string)
		mark, _ = out["cut"].(map[string]any)
	}
	if rest != big {
		t.Fatalf("following more over a shortened segment returned %d characters, want %d", len(rest), len(big))
	}
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "limit": 1})
	frame = out["untrusted"].(map[string]any)["conversation"].([]any)[0].(map[string]any)
	if mark, _ = frame["cut"].(map[string]any); mark == nil || mark["whole"] != true || mark["more"] != "i300.0" {
		t.Fatalf("a stored item the server sent shortened carries cut %v, want one whose more returns it whole", mark)
	}

	terminal := testRun
	terminal.ACP, terminal.Mode = false, "tui"
	f.answers[protocol.MethodRunGet] = returns(protocol.RunResult{Run: terminal})
	f.answers[protocol.MethodTerminalHistory] = returns(protocol.TerminalHistoryResult{Lines: []protocol.TerminalHistoryLine{{Text: "$ make"}, {Text: strings.Repeat("z", maxText+1)}}})
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1"}); fmt.Sprint(out["cut_lines"]) != "[1]" {
		t.Fatalf("a terminal line cut at %d characters: cut_lines = %v", maxText, out["cut_lines"])
	}
}

// A message that is only a file or a link has no text; the row says how
// many such parts it left out.
func TestSessionHistoryMessagesCountAttachments(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	link := textItem("message", "assistant", "m1", "", "", false)
	link["message"].(map[string]any)["attachments"] = []map[string]any{{"type": "resource_link", "uri": "file:///report.pdf"}}
	storedLog(f, stored(one(link), said("m1", "")))
	_, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["attachments"] != float64(1) || rows[0]["text"] != "" {
		t.Fatalf("a message of one attachment = %v", rows)
	}
	// A link too long to store: the server kept an empty message marked cut.
	gone := textItem("message", "assistant", "m3", "", "", true)
	gone["truncated"] = true
	storedLog(f, one(gone))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["lost"] != storedShort {
		t.Fatalf("a message the server stored cut to nothing = %v, want it listed as lost", rows)
	}
	// A link too long for the wire, which the server sends without it.
	long := textItem("message", "assistant", "m2", "", "", true)
	long["message"].(map[string]any)["attachments"] = []map[string]any{{"type": "resource_link", "uri": "file:///" + strings.Repeat("d", 40<<10)}}
	storedLog(f, one(long))
	_, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "messages"})
	if rows := messageRows(out); len(rows) != 1 || rows[0]["attachments"] != float64(1) {
		t.Fatalf("a message of one attachment the server sent shortened = %v, want it listed", rows)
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

	_, out := run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1"})
	newest := out["untrusted"].(map[string]any)["reports"].([]any)[0].(map[string]any)
	if len([]rune(newest["summary"].(string))) != maxText+1 || newest["cut"] != wholeIn {
		t.Fatalf("the default read's report = %d characters, cut %v", len([]rune(newest["summary"].(string))), newest["cut"])
	}
	_, out = run(t, cs, "cloudfield_list_sessions", nil)
	if row := out["runs"].([]any)[0].(map[string]any)["untrusted"].(map[string]any); row["last_report_cut"] != true {
		t.Fatalf("a list row's report cut at %d characters is not marked: %v", maxReport, row)
	}

	var ends []string
	args := map[string]any{"run_id": "run-1", "view": "reports"}
	for page := 0; page < 5; page++ {
		_, out = run(t, cs, "cloudfield_session_history", args)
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
	if _, out = run(t, cs, "cloudfield_session_history", map[string]any{"run_id": "run-1", "view": "reports", "limit": 2}); len(out["untrusted"].(map[string]any)["reports"].([]any)) != 2 || out["next_before"] != "80" {
		t.Fatalf("limit 2 = %v", out)
	}
}

// The reports view returns each report's body whole under untrusted,
// pages by summaries and bodies together, and reads no body of a
// report whose outcome cannot carry one.
func TestSessionHistoryReportBodies(t *testing.T) {
	f := newFake(t)
	cs := connectorSession(t, f)
	bodies := map[string]string{"rep-1": strings.Repeat("a", 10000), "rep-3": "",
		"rep-4": injection + strings.Repeat("b", 10000), "rep-5": strings.Repeat("c", protocol.CoordMaxReportBodyBytes)}
	var events []protocol.Event
	for i, r := range []struct{ outcome, id string }{
		{"success", "rep-1"}, {"waiting", "waiting:run-1:k2"}, {"success", "rep-3"},
		{"blocked", "rep-4"}, {"failure", "rep-5"}, {"answered", "answered:run-1:k6"},
	} {
		payload, _ := json.Marshal(map[string]any{"kind": "report", "report_id": r.id, "outcome": r.outcome, "summary": fmt.Sprintf("r%d", i+1)})
		events = append(events, protocol.Event{RunID: "run-1", WorkspaceID: "ws-1", Type: "workspace.timeline",
			Time: "2026-10-22T10:05:00Z", Seq: uint64(10 * (i + 1)), Payload: payload})
	}
	f.answers[protocol.MethodWorkspaceTimeline] = func(raw json.RawMessage) (any, error) {
		var p protocol.WorkspaceTimelineParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		var page []protocol.Event
		for _, ev := range events {
			if p.BeforeSeq == 0 || ev.Seq < p.BeforeSeq {
				page = append(page, ev)
			}
		}
		return protocol.WorkspaceTimelineResult{Events: page}, nil
	}
	f.answers[protocol.MethodRunReportGet] = func(raw json.RawMessage) (any, error) {
		var p protocol.RunReportGetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		body, ok := bodies[p.ReportID]
		if !ok || p.RunID != "run-1" {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "session " + p.RunID + " has no report " + p.ReportID}
		}
		return protocol.RunReportGetResult{Report: protocol.StoredReport{ID: p.ReportID, RunID: p.RunID, Body: body}}, nil
	}
	reads := func() []string {
		var ids []string
		for _, c := range called(f, protocol.MethodRunReportGet) {
			var p protocol.RunReportGetParams
			if err := json.Unmarshal([]byte(c.params), &p); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, p.ReportID)
		}
		return ids
	}
	page := func(args map[string]any) (string, map[string]any, []map[string]any) {
		text, out := run(t, cs, "cloudfield_session_history", args)
		var reps []map[string]any
		size := 0
		for _, rep := range out["untrusted"].(map[string]any)["reports"].([]any) {
			m := rep.(map[string]any)
			body, _ := m["body"].(string)
			size += len([]rune(m["summary"].(string))) + len([]rune(body))
			reps = append(reps, m)
		}
		if size > historyText {
			t.Fatalf("a reports page holds %d characters, over %d", size, historyText)
		}
		return text, out, reps
	}

	text, out, reps := page(map[string]any{"run_id": "run-1", "view": "reports"})
	var summaries []string
	for _, rep := range reps {
		summaries = append(summaries, rep["summary"].(string))
	}
	if strings.Join(summaries, " ") != "r6 r5 r4 r3 r2" || out["next_before"] != "20" {
		t.Fatalf("first page = %v next_before %v, want r6 to r2 and 20", summaries, out["next_before"])
	}
	if got := reps[2]["body"]; got != bodies["rep-4"] {
		t.Fatalf("blocked report's body = %.40q, want it whole under untrusted", got)
	}
	if strings.Contains(text, injection) || strings.Contains(trusted(t, out), injection) {
		t.Fatalf("a report body reached trusted text: %q", text)
	}
	if got := reps[1]["body"]; got != bodies["rep-5"] {
		t.Fatalf("the longest body a report can carry came back as %d characters, want it whole", len(fmt.Sprint(got)))
	}
	for _, i := range []int{0, 3, 4} {
		if _, has := reps[i]["body"]; has {
			t.Fatalf("report %v has a body it was sent without", reps[i])
		}
	}
	if got := strings.Join(reads(), " "); got != "rep-5 rep-4 rep-3 rep-1" {
		t.Fatalf("body reads = %q, want one per report that can carry a body, up to the one that ended the page", got)
	}

	_, out, reps = page(map[string]any{"run_id": "run-1", "view": "reports", "before": out["next_before"]})
	if len(reps) != 1 || reps[0]["summary"] != "r1" || reps[0]["body"] != bodies["rep-1"] || out["next_before"] != nil {
		t.Fatalf("second page = %v, want r1 with its body and nothing older", out)
	}
}
