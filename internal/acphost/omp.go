package acphost

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"strings"
)

// omp reports a whole batch on one task call, even after the call returned.
// Its progress rows, not the call's status, say which children are still busy.
// These are display snapshots, not extra tools the session waits on.
type ompAgent struct {
	call      ToolCall
	truncated bool
	lastEnd   float64
	atEnd     int
	result    bool
}

func (p *projector) ompSubagents(st *toolState, out any) {
	result, _ := out.(map[string]any)
	details, _ := result["details"].(map[string]any)
	async, _ := details["async"].(map[string]any)
	if _, task := details["projectAgentsDir"]; !task && async["type"] != "task" {
		return
	}
	// A mixed batch repeats blocking children in progress. Prefer their
	// full results over the output previews there.
	for _, field := range []string{"results", "progress"} {
		rows, _ := details[field].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			id, _ := row["id"].(string)
			if id == "" || len(id) > maxLinkBytes {
				continue
			}
			a := st.ompAgents[id]
			if a == nil {
				if len(st.ompAgents) >= maxKeptTools {
					continue
				}
				if st.ompAgents == nil {
					st.ompAgents = make(map[string]*ompAgent)
				}
				a = newOMPAgent(&st.call, id, row)
				st.ompAgents[id] = a
				p.emitOMPAgent(a)
			}
			p.ompTools(a, row)
			if a.update(row, field == "results") {
				p.emitOMPAgent(a)
			}
		}
	}
}

func newOMPAgent(batch *ToolCall, id string, row map[string]any) *ompAgent {
	kind, _ := row["agent"].(string)
	kind, _ = cutTail(kind, maxLinkBytes)
	assignment, _ := row["assignment"].(string)
	task, _ := row["task"].(string)
	input, cut := capRaw(map[string]string{"prompt": cmp.Or(assignment, task)}, maxRawBytes)
	// Provider call IDs can already fill a link. Keep the child's ID
	// stable across snapshots and distinct across calls.
	launch := fmt.Sprintf("omp:%x", sha256.Sum256([]byte(batch.ID+"\x00"+id)))
	return &ompAgent{call: ToolCall{ID: launch, ParentID: batch.ParentID, Title: id, ToolKind: "think",
		Subagent: &Subagent{Description: id, Type: kind}, RawInput: input, Status: "in_progress"}, truncated: cut}
}

func (p *projector) emitOMPAgent(a *ompAgent) {
	snap := a.call
	p.emit(Item{Kind: KindToolCall, ToolCall: &snap, Truncated: a.truncated})
}

func (a *ompAgent) update(row map[string]any, result bool) bool {
	if a.result {
		return false
	}
	var text string
	status, _ := row["status"].(string)
	if result {
		a.result = true
		status = "completed"
		text, _ = row["output"].(string)
		err, _ := row["error"].(string)
		if row["exitCode"] != float64(0) || row["aborted"] == true || err != "" {
			status, text = "failed", cmp.Or(err, text)
		}
	} else {
		switch status {
		case "running":
			status = "in_progress"
		case "aborted":
			status = "failed"
		case "completed", "failed":
		default:
			// The initial return can replay a stale pending snapshot.
			return false
		}
		if a.call.Status == status {
			return false
		}
		if status != "in_progress" {
			lines, _ := row["recentOutput"].([]any)
			text = ompOutput(lines)
		}
	}
	a.call.Status, a.call.Content = status, nil
	if text != "" {
		preview, cut := cutTail(text, maxContentBytes)
		a.truncated = a.truncated || cut
		a.call.Content = []Content{{Type: "text", Text: preview}}
	}
	return true
}

// omp sends the tail of the child's response, newest line first.
func ompOutput(lines []any) string {
	var b strings.Builder
	for i := len(lines) - 1; i >= 0 && b.Len() < maxContentBytes; i-- {
		if line, ok := lines[i].(string); ok {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(line)
		}
	}
	return b.String()
}

// recentTools is a rolling window, newest first, with no call IDs. Multiple
// calls can end in the same millisecond.
func (p *projector) ompTools(a *ompAgent, row map[string]any) {
	tools, _ := row["recentTools"].([]any)
	var end float64
	var at int
	for i := len(tools) - 1; i >= 0; i-- {
		tool, _ := tools[i].(map[string]any)
		when, _ := tool["endMs"].(float64)
		name, _ := tool["tool"].(string)
		if name == "" || when <= 0 || when < a.lastEnd {
			continue
		}
		if when != end {
			end, at = when, 0
		}
		at++
		if when == a.lastEnd && at <= a.atEnd {
			continue
		}
		a.lastEnd, a.atEnd = when, at
		args, _ := tool["args"].(string)
		title, cut := cutTail(strings.TrimSpace(name+" "+args), maxShrunkString)
		status := "completed"
		if tool["isError"] == true {
			status = "failed"
		}
		id := fmt.Sprintf("%s:%.0f:%d", a.call.ID, when, at)
		p.emit(Item{Kind: KindToolCall, ToolCall: &ToolCall{ID: id, ParentID: a.call.ID, Title: title, ToolKind: "other", Status: status}, Truncated: cut})
	}
}
