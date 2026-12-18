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
	result    bool
	active    []ompTool
	lastEnd   float64
	atEnd     int
}

func (p *projector) ompSubagents(st *toolState, out any) {
	result, _ := out.(map[string]any)
	details, _ := result["details"].(map[string]any)
	async, _ := details["async"].(map[string]any)
	if _, task := details["projectAgentsDir"]; task || async["type"] == "task" {
		p.ompBatch(st, st.call.ParentID, details)
	}
}

func (p *projector) ompBatch(st *toolState, parent string, details map[string]any) {
	// A mixed batch repeats blocking children in progress. Prefer their
	// full results over the output previews there.
	for _, field := range []string{"results", "progress"} {
		rows, _ := details[field].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			id, _ := row["id"].(string)
			status, _ := row["status"].(string)
			// Pending children have not acquired a slot. The initial tool
			// return can even repeat pending after they started.
			if id == "" || len(id) > maxLinkBytes || status == "pending" {
				continue
			}
			key := parent + "\x00" + id
			a, seen := st.ompAgents[key]
			if a == nil {
				if !seen && len(st.ompAgents) >= maxKeptTools {
					continue
				}
				if status != "running" && (seen || len(p.ompSettled) > 0 && p.ompSettled[ompLaunchID(st.call.ID, parent, id)]) {
					continue
				}
				if st.ompAgents == nil {
					st.ompAgents = make(map[string]*ompAgent)
				}
				a = newOMPAgent(st.call.ID, parent, id, row)
				st.ompAgents[key] = a
				p.emitOMPAgent(a)
			}
			p.ompTools(a, row)
			data, _ := row["extractedToolData"].(map[string]any)
			if live, ok := row["inflightTaskDetails"].(map[string]any); ok {
				p.ompBatch(st, a.call.ID, live)
			}
			if nested, ok := data["task"].([]any); ok {
				for _, entry := range nested {
					child, _ := entry.(map[string]any)
					p.ompBatch(st, a.call.ID, child)
				}
			}
			if a.update(row, field == "results") {
				p.emitOMPAgent(a)
			}
		}
	}
}

// Provider call IDs can already fill a link. Keep the child's ID stable
// across snapshots and distinct across calls.
func ompLaunchID(batch, parent, id string) string {
	return fmt.Sprintf("omp:%x", sha256.Sum256([]byte(batch+"\x00"+parent+"\x00"+id)))
}

func newOMPAgent(batch, parent, id string, row map[string]any) *ompAgent {
	kind, _ := row["agent"].(string)
	kind, _ = cutTail(kind, maxLinkBytes)
	assignment, _ := row["assignment"].(string)
	task, _ := row["task"].(string)
	input, cut := capRaw(map[string]string{"prompt": cmp.Or(assignment, task)}, maxRawBytes)
	launch := ompLaunchID(batch, parent, id)
	return &ompAgent{call: ToolCall{ID: launch, ParentID: parent, Title: id, ToolKind: "think",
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
			return false
		}
		if a.call.Status == status {
			return false
		}
		if status != "in_progress" {
			text = ompOutput(row)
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

// A structured child may submit its whole answer with yield and never
// write prose. Otherwise omp sends the tail of its reply, newest line first.
func ompOutput(row map[string]any) string {
	data, _ := row["extractedToolData"].(map[string]any)
	yields, _ := data["yield"].([]any)
	if answer := ompYield(yields); answer != nil {
		if text, ok := answer.(string); ok {
			return text
		}
		raw, _ := capRaw(answer, maxContentBytes)
		return "```json\n" + string(raw) + "\n```"
	}
	lines, _ := row["recentOutput"].([]any)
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

// An array type submits an incremental section (e.g. one review finding).
// A terminal yield replaces earlier sections only when it supplies data.
func ompYield(yields []any) any {
	var answer any
	var sections map[string]any
	for _, raw := range yields {
		y, _ := raw.(map[string]any)
		if y["status"] == "aborted" {
			answer, sections = y["error"], nil
			continue
		}
		if y["status"] != "success" || y["data"] == nil {
			continue
		}
		labels, _ := y["type"].([]any)
		if len(labels) == 0 {
			answer, sections = y["data"], nil
			continue
		}
		if sections == nil {
			sections = make(map[string]any)
			answer = sections
		}
		var names []string
		for _, label := range labels {
			if name, ok := label.(string); ok {
				names = append(names, name)
			}
		}
		key := strings.Join(names, ", ")
		switch prev := sections[key].(type) {
		case nil:
			sections[key] = y["data"]
		case []any:
			sections[key] = append(prev, y["data"])
		default:
			sections[key] = []any{prev, y["data"]}
		}
	}
	return answer
}

// omp identifies the visible tool by start time, but its rolling list of
// finished tools only supplies end times and argument previews.
type ompTool struct {
	id, name, args string
	start          float64
}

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
		status := "completed"
		if tool["isError"] == true {
			status = "failed"
		}
		var id string
		for j, active := range a.active {
			if active.name == name && active.args == args && active.start <= when {
				id = active.id
				a.active = append(a.active[:j], a.active[j+1:]...)
				break
			}
		}
		if id == "" {
			id = fmt.Sprintf("%s:end:%g:%d", a.call.ID, when, at)
		}
		p.emitOMPTool(a.call.ID, id, name, args, status)
	}
	name, _ := row["currentTool"].(string)
	start, _ := row["currentToolStartMs"].(float64)
	if name == "" || start <= 0 || len(a.active) >= maxKeptTools {
		return
	}
	args, _ := row["currentToolArgs"].(string)
	for _, active := range a.active {
		if active.start == start && active.name == name && active.args == args {
			return
		}
	}
	id := fmt.Sprintf("%s:tool:%g:%d", a.call.ID, start, len(a.active))
	a.active = append(a.active, ompTool{id: id, name: name, args: args, start: start})
	p.emitOMPTool(a.call.ID, id, name, args, "in_progress")
}

func (p *projector) emitOMPTool(parent, id, name, args, status string) {
	title, cut := cutTail(strings.TrimSpace(name+" "+args), maxShrunkString)
	p.emit(Item{Kind: KindToolCall, ToolCall: &ToolCall{ID: id, ParentID: parent, Title: title, ToolKind: "other", Status: status}, Truncated: cut})
}
