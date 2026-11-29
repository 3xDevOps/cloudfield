package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	viewReports  = "reports"
	viewMessages = "messages"
	// historyText is the text one page of a history view carries, in
	// characters; a page holds whole entries up to it, and at least one.
	historyText = 24000
	// scanPage and scanPages bound the stored items one messages page reads.
	scanPage  = 200
	scanPages = 10
	maxItem   = 2000
	wholeIn   = "aether_session_history with view reports returns it whole"
)

type historyInput struct {
	RunID  string `json:"run_id"`
	View   string `json:"view,omitempty" jsonschema:"reports or messages, each whole; default every stored item"`
	Tools  bool   `json:"tools,omitempty" jsonschema:"with messages, a line per tool call"`
	Before string `json:"before,omitempty" jsonschema:"next_before"`
	More   string `json:"more,omitempty" jsonschema:"a cut's more: its rest"`
	Limit  int    `json:"limit,omitempty" jsonschema:"default 20"`
}

// cut marks a text returned short: how much of it was returned, and the
// more that returns the rest.
type cut struct {
	Chars int    `json:"chars"`
	Of    int    `json:"of,omitempty"`
	More  string `json:"more"`
}

const historyExpired = "The server no longer keeps this session's oldest history, so its start is missing."

func runHistory(ctx context.Context, c calls, in historyInput) (string, any, error) {
	r, err := getRunRecord(ctx, c.read, in.RunID)
	if err != nil {
		return "", nil, err
	}
	limit := min(rowLimit(in.Limit), 50)
	switch {
	case in.More != "":
		return historyMore(ctx, c.read, r, in.More)
	case in.View == viewReports:
		return reportHistory(ctx, c.read, r, in.Before, limit)
	case in.View == viewMessages:
		return messageHistory(ctx, c.read, r, in.Before, limit, in.Tools)
	}
	reps, err := reports(ctx, c.read, r.WorkspaceID, r.ID)
	if err != nil {
		return "", nil, err
	}
	untrusted := map[string]any{"reports": reps[:min(len(reps), limit)]}
	out := map[string]any{"run_id": r.ID, "mode": r.Mode, "untrusted": untrusted}
	if r.ACP {
		before, err := beforeSeq(in.Before)
		if err != nil {
			return "", nil, err
		}
		var res protocol.RunACPHistoryResult
		if err := c.read(ctx, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: r.ID, BeforeSeq: before, Limit: limit}, &res); err != nil {
			return "", nil, err
		}
		type frame struct {
			Seq  int64  `json:"seq"`
			Item string `json:"item"`
			Cut  *cut   `json:"cut,omitempty"`
		}
		frames := make([]frame, 0, len(res.Frames))
		for _, f := range res.Frames {
			fr := frame{Seq: f.Seq, Item: clip(string(f.Item), maxItem)}
			switch n := len([]rune(string(f.Item))); {
			case f.Truncated:
				// The server sent the item cut down, so the whole one is
				// another text: more reads it from its start.
				fr.Cut = &cut{Chars: min(n, maxItem), More: fmt.Sprintf("i%d.0", f.Seq)}
			case n > maxItem:
				fr.Cut = &cut{Chars: maxItem, Of: n, More: fmt.Sprintf("i%d.%d", f.Seq, maxItem)}
			}
			frames = append(frames, fr)
		}
		untrusted["conversation"] = frames
		if len(frames) > 0 && frames[0].Seq > res.OldestSeq {
			out["next_before"] = strconv.FormatInt(frames[0].Seq, 10)
		}
		if res.TruncatedBefore {
			out["truncated_before"], out["note"] = true, historyExpired
		}
		return fmt.Sprintf("%d conversation items of session %s.", len(frames), r.ID), out, nil
	}
	var res protocol.TerminalHistoryResult
	if err := c.read(ctx, protocol.MethodTerminalHistory, protocol.TerminalHistoryParams{RunID: r.ID, Before: in.Before, Limit: limit}, &res); err != nil {
		return "", nil, err
	}
	lines := make([]string, 0, len(res.Lines))
	for _, line := range res.Lines {
		lines = append(lines, clip(line.Text, maxText))
	}
	untrusted["terminal"] = lines
	if res.HasMore {
		out["next_before"] = res.NextCursor
	}
	if res.TruncatedBefore {
		out["truncated_before"], out["note"] = true, historyExpired
	}
	return fmt.Sprintf("%d terminal lines of session %s.", len(lines), r.ID), out, nil
}

func beforeSeq(before string) (int64, error) {
	if before == "" {
		return 0, nil
	}
	seq, err := strconv.ParseInt(before, 10, 64)
	if err != nil || seq <= 0 {
		return 0, invalid("before %q is not a next_before this session returned", before)
	}
	return seq, nil
}

// reportHistory is the run's newest reports before the cursor, each whole,
// newest first.
func reportHistory(ctx context.Context, read Call, r protocol.Run, before string, limit int) (string, any, error) {
	cursor, err := beforeSeq(before)
	if err != nil {
		return "", nil, err
	}
	type wholeReport struct {
		report
		seq uint64
	}
	var found []wholeReport
	more := false
	for page := 0; page < scanPages && len(found) <= limit; page++ {
		var res protocol.WorkspaceTimelineResult
		if err := read(ctx, protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: r.WorkspaceID, RunID: r.ID,
			Types: []string{timelineEvent}, Newest: true, BeforeSeq: uint64(cursor), Limit: maxRows}, &res); err != nil {
			return "", nil, err
		}
		for _, ev := range slices.Backward(res.Events) {
			var p struct {
				Kind       string `json:"kind"`
				Outcome    string `json:"outcome"`
				Summary    string `json:"summary"`
				NextAction string `json:"next_action"`
			}
			if json.Unmarshal(ev.Payload, &p) == nil && p.Kind == "report" {
				found = append(found, wholeReport{report{Outcome: p.Outcome, Summary: p.Summary, NextAction: p.NextAction, At: ev.Time}, ev.Seq})
			}
		}
		if more = res.More && res.OlderSeq > 0; !more {
			break
		}
		cursor = int64(res.OlderSeq)
	}
	out := map[string]any{"run_id": r.ID, "view": viewReports}
	reps, size := []report{}, 0
	for i, rep := range found {
		n := len([]rune(rep.Summary)) + len([]rune(rep.NextAction))
		if i == limit || (i > 0 && size+n > historyText) {
			out["next_before"] = strconv.FormatUint(found[i-1].seq, 10)
			break
		}
		reps, size = append(reps, rep.report), size+n
	}
	if _, paged := out["next_before"]; !paged && more {
		// The scan ended on its bound, with older history unread.
		out["next_before"] = strconv.FormatInt(cursor, 10)
	}
	out["untrusted"] = map[string]any{"reports": reps}
	summary := fmt.Sprintf("%d reports of session %s, whole, newest first.", len(reps), r.ID)
	if next, ok := out["next_before"]; ok {
		summary += fmt.Sprintf(" Older ones: before %s.", next)
	}
	return summary, out, nil
}

// storedItem is the part of a stored conversation item the messages view
// reads.
type storedItem struct {
	Seq       int64  `json:"seq"`
	Time      string `json:"time"`
	Kind      string `json:"kind"`
	Truncated bool   `json:"truncated"`
	Message   *struct {
		Role      string `json:"role"`
		MessageID string `json:"message_id"`
		ParentID  string `json:"parent_id"`
		Text      string `json:"text"`
	} `json:"message"`
	ToolCall *struct {
		ID       string `json:"id"`
		ParentID string `json:"parent_id"`
		Title    string `json:"title"`
		ToolName string `json:"tool_name"`
		Status   string `json:"status"`
		ExitCode *int   `json:"exit_code"`
	} `json:"tool_call"`
}

// said is whether it is a segment of a message the session's own agent
// wrote, not a subagent's and not a thought.
func (it storedItem) said() bool {
	return it.Kind == "message" && it.Message != nil && it.Message.Role == "assistant" && it.Message.ParentID == ""
}

// entry is one row of the messages view: a whole message, or a tool call
// as one line. Seq is its first stored item.
type entry struct {
	Seq  int64  `json:"seq"`
	At   string `json:"at,omitempty"`
	Text string `json:"text,omitempty"`
	Tool string `json:"tool,omitempty"`
	Cut  *cut   `json:"cut,omitempty"`

	id   string
	last int64
}

// itemPage reads the run's stored items before seq, oldest first, each
// whole: the server sends an item over its wire limit cut down, and the
// item read returns it whole.
func itemPage(ctx context.Context, read Call, runID string, before int64, limit int) ([]storedItem, protocol.RunACPHistoryResult, error) {
	var res protocol.RunACPHistoryResult
	if err := read(ctx, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: runID, BeforeSeq: before, Limit: limit}, &res); err != nil {
		return nil, res, err
	}
	items := make([]storedItem, 0, len(res.Frames))
	for _, f := range res.Frames {
		var it storedItem
		if err := json.Unmarshal(f.Item, &it); err != nil {
			return nil, res, fmt.Errorf("decode stored item %d: %w", f.Seq, err)
		}
		it.Seq = f.Seq
		if f.Truncated && it.said() {
			var whole protocol.RunACPItemResult
			if err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: runID, Seq: f.Seq}, &whole); err != nil {
				return nil, res, err
			}
			if err := json.Unmarshal(whole.Item, &it); err != nil {
				return nil, res, fmt.Errorf("decode stored item %d: %w", f.Seq, err)
			}
		}
		items = append(items, it)
	}
	return items, res, nil
}

// messageHistory is the newest whole messages of the run's agent before
// the cursor, oldest first, with each tool call as one line when tools is
// set. A message is stored as segments; a page ends at a message boundary,
// so every message it returns has all of its segments.
func messageHistory(ctx context.Context, read Call, r protocol.Run, before string, limit int, tools bool) (string, any, error) {
	if !r.ACP {
		return "", nil, invalid("session %s runs in a terminal, which stores no messages; read its terminal without view, or its reports with view reports", r.ID)
	}
	cursor, err := beforeSeq(before)
	if err != nil {
		return "", nil, err
	}
	// entries are newest first, in the order a backward scan meets them.
	var entries []*entry
	byID := map[string]*entry{}
	messages, read0, expired := 0, 0, false
	// next is the cursor of the page after this one; zero when the scan
	// reached the start of the stored history.
	next, bounded := int64(0), true
scan:
	for page := 0; page < scanPages; page++ {
		items, res, err := itemPage(ctx, read, r.ID, cursor, scanPage)
		if err != nil {
			return "", nil, err
		}
		expired = res.TruncatedBefore
		if len(items) == 0 {
			next, bounded = 0, false
			break
		}
		read0 += len(items)
		for _, it := range slices.Backward(items) {
			switch {
			case it.said():
				e := byID["m"+it.Message.MessageID]
				if e == nil {
					if messages == limit {
						// One message more than asked for has begun, so
						// the ones collected are whole.
						next, bounded = it.Seq+1, false
						break scan
					}
					messages++
					e = &entry{id: "m" + it.Message.MessageID, At: it.Time, last: it.Seq}
					byID[e.id], entries = e, append(entries, e)
				}
				e.Seq, e.Text = it.Seq, it.Message.Text+e.Text
			case tools && it.Kind == "tool_call" && it.ToolCall != nil && it.ToolCall.ParentID == "":
				e := byID["t"+it.ToolCall.ID]
				if e == nil {
					e = &entry{id: "t" + it.ToolCall.ID, At: it.Time, Tool: toolLine(it), last: it.Seq}
					byID[e.id], entries = e, append(entries, e)
				}
				e.Seq = it.Seq
			}
		}
		cursor, next = items[0].Seq, items[0].Seq
		if items[0].Seq <= res.OldestSeq {
			next, bounded = 0, false
			break
		}
	}
	out := map[string]any{"run_id": r.ID, "view": viewMessages}
	if bounded {
		// The scan ended on its bound, perhaps inside the oldest message:
		// the next page reads that one whole.
		oldest := -1
		for i, e := range entries {
			if e.Tool == "" {
				oldest = i
			}
		}
		switch {
		case messages > 1:
			next, entries = entries[oldest].last+1, entries[:oldest]
		case messages == 1:
			out["note"] = fmt.Sprintf("the message at seq %d may lack its start: it began more than %d stored items back", entries[oldest].Seq, scanPage*scanPages)
		}
	}
	fits, size := len(entries), 0
	for i, e := range entries {
		if size += len([]rune(e.Text)) + len([]rune(e.Tool)); i > 0 && size > historyText {
			fits = i
			break
		}
	}
	// The page ends before entries[end], where no message it holds has a
	// segment older than the cut: a tool call can sit inside a message.
	// With no such place under the budget, the nearest one over it.
	whole := func(end int) bool {
		for _, e := range entries[:end] {
			if e.Tool == "" && e.Seq <= entries[end].last {
				return false
			}
		}
		return true
	}
	end := fits
	for end > 0 && end < len(entries) && !whole(end) {
		end--
	}
	for end == 0 && fits < len(entries) {
		if fits++; fits == len(entries) || whole(fits) {
			end = fits
		}
	}
	if end < len(entries) {
		next = entries[end].last + 1
	}
	kept := entries[:end]
	for _, e := range kept {
		if n := len([]rune(e.Text)); n > historyText {
			e.Cut = &cut{Chars: historyText, Of: n, More: fmt.Sprintf("m%d.%d.%d", e.Seq, e.last, historyText)}
			e.Text = string([]rune(e.Text)[:historyText])
		}
	}
	slices.Reverse(kept)
	said := 0
	for _, e := range kept {
		if e.Tool == "" {
			said++
		}
	}
	out["untrusted"] = map[string]any{"messages": kept}
	summary := fmt.Sprintf("%d whole messages of session %s's agent, oldest first.", said, r.ID)
	if next > 0 {
		out["next_before"] = strconv.FormatInt(next, 10)
		summary += fmt.Sprintf(" Older ones: before %d.", next)
		if said == 0 {
			summary = fmt.Sprintf("No agent message in the %d stored items read of session %s; older ones: before %d.", read0, r.ID, next)
		}
	}
	if expired {
		out["truncated_before"], out["note"] = true, historyExpired
	}
	return summary, out, nil
}

func toolLine(it storedItem) string {
	tc := it.ToolCall
	line := strings.Join(strings.Fields(tc.Title), " ")
	if line == "" {
		line = tc.ToolName
	}
	line = clip(line, maxReport)
	if tc.Status != "" {
		line += " (" + tc.Status
		if tc.ExitCode != nil {
			line += fmt.Sprintf(", exit %d", *tc.ExitCode)
		}
		line += ")"
	}
	return line
}

// historyMore returns the rest of a text a history read cut, from the
// cut's more: i<seq>.<offset> for a stored item's JSON and
// m<first>.<last>.<offset> for a message.
func historyMore(ctx context.Context, read Call, r protocol.Run, more string) (string, any, error) {
	bad := invalid("more %q is not a cut's more this session returned", more)
	if !r.ACP || len(more) < 2 {
		return "", nil, bad
	}
	var nums []int64
	for _, part := range strings.Split(more[1:], ".") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || n < 0 {
			return "", nil, bad
		}
		nums = append(nums, n)
	}
	var text []rune
	var offset int64
	switch {
	case more[0] == 'i' && len(nums) == 2:
		var res protocol.RunACPItemResult
		if err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: r.ID, Seq: nums[0]}, &res); err != nil {
			return "", nil, err
		}
		text, offset = []rune(string(res.Item)), nums[1]
	case more[0] == 'm' && len(nums) == 3 && nums[0] <= nums[1]:
		var segments []storedItem
		for before, page := nums[1]+1, 0; before > nums[0] && page < scanPages; page++ {
			items, _, err := itemPage(ctx, read, r.ID, before, scanPage)
			if err != nil {
				return "", nil, err
			}
			if len(items) == 0 {
				break
			}
			segments, before = append(items, segments...), items[0].Seq
		}
		var id string
		var b strings.Builder
		for _, it := range segments {
			if it.Seq == nums[0] && it.said() {
				id = it.Message.MessageID
			}
			if id != "" && it.said() && it.Message.MessageID == id {
				b.WriteString(it.Message.Text)
			}
		}
		text, offset = []rune(b.String()), nums[2]
	default:
		return "", nil, bad
	}
	if offset >= int64(len(text)) {
		return "", nil, bad
	}
	rest := text[offset:]
	out := map[string]any{"run_id": r.ID}
	untrusted := map[string]any{"text": string(rest[:min(len(rest), historyText)])}
	summary := fmt.Sprintf("Characters %d to %d of %d.", offset, offset+int64(min(len(rest), historyText)), len(text))
	if len(rest) > historyText {
		next := more[:strings.LastIndex(more, ".")+1] + strconv.FormatInt(offset+historyText, 10)
		out["cut"] = cut{Chars: historyText, Of: len(rest), More: next}
		summary += " The rest: more " + next + "."
	}
	out["untrusted"] = untrusted
	return summary, out, nil
}
