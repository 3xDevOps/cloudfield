package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
	// keptText is the text of one message a scan keeps, in bytes: enough
	// for a page of it from its start.
	keptText = 4 * historyText
	maxItem  = 2000
	wholeIn  = "aether_session_history with view reports returns it whole"

	startMissing = "this is the end of a message; its start is on the older page, at next_before"
	endMissing   = "this is the start of a message; its end is on the newer page, or was never stored"
	stillWritten = "the agent is still writing this message, or stopped before finishing it"
	storedShort  = "the server stored this message cut; the rest was never kept"
)

type historyInput struct {
	RunID  string `json:"run_id"`
	View   string `json:"view,omitempty" jsonschema:"reports or messages, each whole; default every stored item"`
	Before string `json:"before,omitempty" jsonschema:"next_before"`
	More   string `json:"more,omitempty" jsonschema:"a cut's more: its rest"`
	Limit  int    `json:"limit,omitempty" jsonschema:"default 20"`
}

// cut marks a text returned short. Chars is how much of it was returned
// and Of its whole length, when known. More, passed back, returns the
// rest; with Whole it returns the whole text from its start, since what
// was returned is a shortened form and not a prefix.
type cut struct {
	Chars int    `json:"chars"`
	Of    int    `json:"of,omitempty"`
	More  string `json:"more"`
	Whole bool   `json:"whole,omitempty"`
}

const historyExpired = "The server no longer keeps this session's oldest history, so its start is missing."

func runHistory(ctx context.Context, c calls, in historyInput) (string, any, error) {
	r, err := getRunRecord(ctx, c.read, in.RunID)
	if err != nil {
		return "", nil, err
	}
	limit := min(rowLimit(in.Limit), 50)
	var before int64
	if in.Before != "" && (r.ACP || in.View != "") {
		if before, err = strconv.ParseInt(in.Before, 10, 64); err != nil {
			return "", nil, invalid("before %q is not a next_before this session returned", in.Before)
		}
	}
	switch {
	case in.More != "":
		return historyMore(ctx, c.read, r, in.More)
	case in.View == viewReports:
		return reportHistory(ctx, c.read, r, before, limit)
	case in.View == viewMessages:
		return messageHistory(ctx, c.read, r, before, limit)
	}
	reps, err := reports(ctx, c.read, r.WorkspaceID, r.ID)
	if err != nil {
		return "", nil, err
	}
	untrusted := map[string]any{"reports": reps[:min(len(reps), limit)]}
	out := map[string]any{"run_id": r.ID, "mode": r.Mode, "untrusted": untrusted}
	if r.ACP {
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
			switch n := utf8.RuneCount(f.Item); {
			case f.Truncated:
				// The server sent the item in a shortened form, which is not
				// a prefix of the stored one.
				fr.Cut = &cut{Chars: min(n, maxItem), More: fmt.Sprintf("i%d.0", f.Seq), Whole: true}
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
	var short []int
	for i, line := range res.Lines {
		text := clip(line.Text, maxText)
		if text != line.Text {
			short = append(short, i)
		}
		lines = append(lines, text)
	}
	untrusted["terminal"] = lines
	if len(short) > 0 {
		out["cut_lines"] = short
	}
	if res.HasMore {
		out["next_before"] = res.NextCursor
	}
	if res.TruncatedBefore {
		out["truncated_before"], out["note"] = true, historyExpired
	}
	return fmt.Sprintf("%d terminal lines of session %s.", len(lines), r.ID), out, nil
}

// reportHistory is the run's newest reports before the cursor, each whole,
// newest first.
func reportHistory(ctx context.Context, read Call, r protocol.Run, cursor int64, limit int) (string, any, error) {
	type wholeReport struct {
		report
		seq uint64
	}
	var found []wholeReport
	more := false
	for page := 0; page < scanPages && len(found) <= limit; page++ {
		var res protocol.WorkspaceTimelineResult
		if err := read(ctx, protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: r.WorkspaceID, RunID: r.ID,
			Types: []string{timelineEvent}, Newest: true, BeforeSeq: uint64(max(cursor, 0)), Limit: maxRows}, &res); err != nil {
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
		n := utf8.RuneCountInString(rep.Summary) + utf8.RuneCountInString(rep.NextAction)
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
// reads. short is set when the server sent it in its shortened wire form.
type storedItem struct {
	Seq       int64  `json:"seq"`
	Time      string `json:"time"`
	Turn      int64  `json:"turn"`
	Kind      string `json:"kind"`
	Truncated bool   `json:"truncated"`
	Message   *struct {
		Role        string            `json:"role"`
		MessageID   string            `json:"message_id"`
		ParentID    string            `json:"parent_id"`
		Text        string            `json:"text"`
		Attachments []json.RawMessage `json:"attachments"`
		Complete    bool              `json:"complete"`
	} `json:"message"`

	short bool
}

// said is whether it is a segment of a message the session's own agent
// wrote, not a subagent's and not a thought.
func (it storedItem) said() bool {
	return it.Kind == "message" && it.Message != nil && it.Message.Role == "assistant" && it.Message.ParentID == ""
}

// stream names the stream of text a segment belongs to. The server writes
// one stream at a time and ends each with a segment marked complete, so a
// message's segments have no other text between them.
func (it storedItem) stream() string {
	m := it.Message
	return fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s", it.Turn, it.Kind, m.Role, m.ParentID, m.MessageID)
}

// itemsBefore reads up to limit of the run's stored items before seq,
// oldest first.
func itemsBefore(ctx context.Context, read Call, runID string, before int64, limit int) ([]storedItem, protocol.RunACPHistoryResult, error) {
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
		it.Seq, it.short = f.Seq, f.Truncated
		items = append(items, it)
	}
	return items, res, nil
}

// segmentText is a segment's whole text, and whether the server stored it
// cut. A segment sent in the shortened wire form is read whole.
func segmentText(ctx context.Context, read Call, runID string, it storedItem) (string, bool, error) {
	if !it.short {
		return it.Message.Text, it.Truncated, nil
	}
	var res protocol.RunACPItemResult
	if err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: runID, Seq: it.Seq}, &res); err != nil {
		return "", false, err
	}
	var whole storedItem
	if err := json.Unmarshal(res.Item, &whole); err != nil || whole.Message == nil {
		return "", false, fmt.Errorf("decode stored item %d: not the message it was listed as", it.Seq)
	}
	return whole.Message.Text, whole.Truncated, nil
}

// message is one row of the messages view: the text the agent streamed as
// one message. Seq is its first stored item.
type message struct {
	Seq         int64  `json:"seq"`
	At          string `json:"at,omitempty"`
	Text        string `json:"text"`
	Attachments int    `json:"attachments,omitempty"`
	Cut         *cut   `json:"cut,omitempty"`
	Partial     string `json:"partial,omitempty"`
	Lost        string `json:"lost,omitempty"`

	stream string
	last   int64
	// segments are the message's oldest kept segments, newest first;
	// trimmed is set when newer ones were let go.
	segments []storedItem
	kept     int
	trimmed  bool
	chars    int
	exact    bool
}

func (m *message) add(it storedItem) {
	m.Seq = it.Seq
	m.Attachments += len(it.Message.Attachments)
	m.chars += utf8.RuneCountInString(it.Message.Text)
	m.exact = m.exact && !it.short
	m.segments, m.kept = append(m.segments, it), m.kept+len(it.Message.Text)
	// A page shows a message from its start, so the newest segments go.
	for m.kept > keptText && len(m.segments) > 1 {
		m.kept -= len(m.segments[0].Message.Text)
		m.segments, m.trimmed = m.segments[1:], true
	}
}

// fill sets the message's text from its start, up to budget characters,
// with a cut when that is not all of it.
func (m *message) fill(ctx context.Context, read Call, runID string, budget int) error {
	var b strings.Builder
	got := 0
	for i := len(m.segments) - 1; i >= 0; i-- {
		seg := m.segments[i]
		text, lost, err := segmentText(ctx, read, runID, seg)
		if err != nil {
			return err
		}
		if lost {
			m.Lost = storedShort
		}
		head, n := runePrefix(text, budget-got)
		b.WriteString(head)
		got += n
		if follows := i > 0 || m.trimmed; len(head) < len(text) || (follows && (got >= budget || i == 0)) {
			m.Cut = &cut{Chars: got, More: fmt.Sprintf("m%d.%d.%d", seg.Seq, n, m.last)}
			if m.exact {
				m.Cut.Of = m.chars
			}
			break
		}
	}
	m.Text = b.String()
	return nil
}

// runePrefix is the first n characters of s, and how many it holds.
func runePrefix(s string, n int) (string, int) {
	count := 0
	for i := range s {
		if count == n {
			return s[:i], count
		}
		count++
	}
	return s, count
}

// messageHistory is the newest messages of the run's agent before the
// cursor, each whole, oldest first. A message is stored as the segments it
// was streamed in. A page ends between two messages, so each is returned
// once and whole, but for one a bounded scan cannot read to its start,
// which is marked partial.
func messageHistory(ctx context.Context, read Call, r protocol.Run, before int64, limit int) (string, any, error) {
	if !r.ACP {
		return "", nil, invalid("session %s runs in a terminal, which stores no messages; read its terminal without view, or its reports with view reports", r.ID)
	}
	// rows are newest first, as a backward scan meets them; cur is the one
	// whose start the scan has not passed yet.
	rows := []*message{}
	var cur *message
	// low is the oldest item scanned and next the cursor of the page after
	// this one, zero for none.
	low, next := max(before, 0), int64(0)
	scanned, size, expired, firstText, done := 0, 0, false, true, false
	// closed ends the open message: the scan has seen what precedes it.
	closed := func() {
		switch {
		case cur == nil:
			return
		case cur.chars == 0 && cur.Attachments == 0:
			// A stream the agent opened and wrote nothing to.
			next, rows = cur.Seq, rows[:len(rows)-1]
		case len(rows) > 1 && size+cur.chars > historyText:
			// It does not fit: the next page starts with it.
			next, rows, done = cur.last+1, rows[:len(rows)-1], true
		default:
			size, next = size+cur.chars, cur.Seq
			done = len(rows) == limit || size >= historyText
		}
		cur = nil
	}
scan:
	for page := 0; ; page++ {
		if page == scanPages {
			// The scan ended on its bound. A message it is inside of goes
			// to the next page when others are on this one; alone, it is
			// returned as a part.
			next = low
			if cur != nil && len(rows) > 1 {
				next, rows = cur.last+1, rows[:len(rows)-1]
			} else if cur != nil {
				cur.Partial = startMissing
			}
			break
		}
		items, res, err := itemsBefore(ctx, read, r.ID, low, scanPage)
		if err != nil {
			return "", nil, err
		}
		expired = res.TruncatedBefore
		scanned += len(items)
		for _, it := range slices.Backward(items) {
			low = it.Seq
			switch {
			case it.Message != nil:
				if cur != nil && it.stream() == cur.stream && !it.Message.Complete {
					cur.add(it)
					continue
				}
				if closed(); done {
					break scan
				}
				if it.said() {
					cur = &message{At: it.Time, stream: it.stream(), last: it.Seq, exact: true}
					if firstText && !it.Message.Complete {
						cur.Partial = stillWritten
						if before > 0 {
							cur.Partial = endMissing
						}
					}
					cur.add(it)
					rows = append(rows, cur)
				}
				firstText = false
			case it.Kind == "turn_start" || it.Kind == "reset":
				if closed(); done {
					break scan
				}
			}
		}
		if len(items) == 0 || items[0].Seq <= res.OldestSeq {
			// The start of the stored history: nothing is older, unless the
			// oldest message was left for the next page.
			fits := len(rows)
			if closed(); len(rows) == fits {
				next = 0
			}
			break
		}
	}
	out := map[string]any{"run_id": r.ID, "view": viewMessages}
	budget := historyText
	for _, m := range rows {
		if err := m.fill(ctx, read, r.ID, max(budget, 1)); err != nil {
			return "", nil, err
		}
		budget -= utf8.RuneCountInString(m.Text)
	}
	slices.Reverse(rows)
	out["untrusted"] = map[string]any{"messages": rows}
	summary := fmt.Sprintf("%d messages of session %s's agent, oldest first.", len(rows), r.ID)
	if next > 0 {
		out["next_before"] = strconv.FormatInt(next, 10)
		summary += fmt.Sprintf(" Older ones: before %d.", next)
		if len(rows) == 0 {
			summary = fmt.Sprintf("No agent message in the %d stored items read of session %s; older ones: before %d.", scanned, r.ID, next)
		}
	}
	if expired {
		out["truncated_before"], out["note"] = true, historyExpired
	}
	return summary, out, nil
}

// historyMore returns the rest of a text a history read cut, from the
// cut's more: i<seq>.<offset> for a stored item's JSON, and
// m<seq>.<offset>.<last> for a message, from that offset of its segment at
// or after seq up to its last segment.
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
	out := map[string]any{"run_id": r.ID}
	switch {
	case more[0] == 'i' && len(nums) == 2:
		var res protocol.RunACPItemResult
		if err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: r.ID, Seq: nums[0]}, &res); err != nil {
			return "", nil, err
		}
		item := string(res.Item)
		head, skipped := runePrefix(item, int(min(nums[1], int64(len(item)))))
		rest := item[len(head):]
		if rest == "" {
			return "", nil, bad
		}
		text, n := runePrefix(rest, historyText)
		summary := fmt.Sprintf("Characters %d to %d of stored item %d.", skipped, skipped+n, nums[0])
		if len(text) < len(rest) {
			next := fmt.Sprintf("i%d.%d", nums[0], skipped+n)
			out["cut"] = cut{Chars: n, Of: utf8.RuneCountInString(rest), More: next}
			summary += " The rest: more " + next + "."
		}
		out["untrusted"] = map[string]any{"text": text}
		return summary, out, nil
	case more[0] == 'm' && len(nums) == 3 && nums[0] <= nums[2] && nums[2] < 1<<50:
		var b strings.Builder
		got, skip, found := 0, int(min(nums[1], 1<<30)), false
		short := func(next string) (string, any, error) {
			out["cut"], out["untrusted"] = cut{Chars: got, More: next}, map[string]any{"text": b.String()}
			return fmt.Sprintf("The next %d characters of the message. The rest: more %s.", got, next), out, nil
		}
		from := nums[0]
		for page := 0; from <= nums[2]; page++ {
			if page == scanPages {
				return short(fmt.Sprintf("m%d.0.%d", from, nums[2]))
			}
			// A read of the scanPage items before from+scanPage holds
			// every item in [from, from+scanPage).
			items, _, err := itemsBefore(ctx, read, r.ID, from+scanPage, scanPage)
			if err != nil {
				return "", nil, err
			}
			for _, it := range items {
				if it.Seq < from || it.Seq > nums[2] || !it.said() {
					continue
				}
				found = true
				text, _, err := segmentText(ctx, read, r.ID, it)
				if err != nil {
					return "", nil, err
				}
				skipped, at := runePrefix(text, skip)
				skip -= at
				head, n := runePrefix(text[len(skipped):], historyText-got)
				b.WriteString(head)
				got += n
				if len(skipped)+len(head) < len(text) || (got == historyText && it.Seq < nums[2]) {
					return short(fmt.Sprintf("m%d.%d.%d", it.Seq, at+n, nums[2]))
				}
			}
			from += scanPage
		}
		if !found {
			return "", nil, bad
		}
		out["untrusted"] = map[string]any{"text": b.String()}
		return fmt.Sprintf("The last %d characters of the message.", got), out, nil
	}
	return "", nil, bad
}
