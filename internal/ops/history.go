package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	// wholeReads bounds the segments one call reads whole because the
	// server sent them shortened.
	wholeReads = 8
	maxItem    = 2000
	// carried starts the next_before of a messages page whose scan ended
	// on its bound with something learned that the next page needs.
	carried = "p"
	wholeIn = "cloudfield_session_history with view reports returns its summary whole"
	// recordedBefore starts the next_before of a page of the conversation a
	// session that runs in a terminal recorded over ACP before, which is
	// older than its terminal. No terminal cursor holds a colon.
	recordedBefore = "acp:"

	startMissing = "this may be only the end of a message: the read stopped before it found the start. If there is more, it is the last message of the older page, at next_before, marked as a start"
	endMissing   = "this is the start of a message; its end is on the newer page, or was never stored"
	middleOnly   = "this is a part of a message whose end is on the newer page; its start, if there is more, is the last message of the older page, at next_before"
	startExpired = "the start of this message may be missing: the server no longer keeps older history"
	stillWritten = "the agent is still writing this message, or stopped before finishing it"
	interrupted  = "the agent stopped before finishing this message"
	turnStopped  = "the turn ended as %s, so this message may be unfinished"
	storedShort  = "the server stored this message cut; the rest was never kept"
)

type historyInput struct {
	RunID  string `json:"run_id"`
	View   string `json:"view,omitempty" jsonschema:"reports or messages; default every stored item"`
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
	if in.More != "" {
		return historyMore(ctx, c.read, r, in.More)
	}
	limit := min(rowLimit(in.Limit), 50)
	var before int64
	var above scanState
	recorded := !r.ACP && in.View == "" && strings.HasPrefix(in.Before, recordedBefore)
	if in.Before != "" && (r.ACP || recorded || in.View != "") {
		number := strings.TrimPrefix(in.Before, recordedBefore)
		if rest, ok := strings.CutPrefix(number, carried); ok && in.View == viewMessages {
			if number, above, ok = above.parse(rest); !ok {
				return "", nil, invalid("before %q is not a next_before this session returned", clip(in.Before, 64))
			}
		}
		if before, err = strconv.ParseInt(number, 10, 64); err != nil {
			return "", nil, invalid("before %q is not a next_before this session returned", clip(in.Before, 64))
		}
	}
	switch in.View {
	case viewReports:
		return reportHistory(ctx, c.read, r, before, limit)
	case viewMessages:
		return messageHistory(ctx, c.read, r, before, above, limit)
	}
	reps, err := reports(ctx, c.read, r.WorkspaceID, r.ID)
	if err != nil {
		return "", nil, err
	}
	untrusted := map[string]any{"reports": reps[:min(len(reps), limit)]}
	out := map[string]any{"run_id": r.ID, "mode": r.Mode, "untrusted": untrusted}
	if r.ACP || recorded {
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
			next := strconv.FormatInt(frames[0].Seq, 10)
			if recorded {
				next = recordedBefore + next
			}
			out["next_before"] = next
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
	summary := fmt.Sprintf("%d terminal lines of session %s.", len(lines), r.ID)
	if !res.HasMore {
		switch earlier, err := recordedOverACP(ctx, c.read, r.ID); {
		case err != nil:
			return "", nil, err
		case earlier:
			out["next_before"] = recordedBefore + "0"
			summary += " Older: the conversation its agent recorded over ACP before it ran in a terminal, at next_before."
		}
	}
	return summary, out, nil
}

// recordedOverACP reports whether session run, which runs in a terminal,
// recorded a conversation over ACP before, as a Background session resumed
// as a Standard one did: the server refuses the history of one that
// recorded none.
func recordedOverACP(ctx context.Context, read Call, run string) (bool, error) {
	var perr *protocol.Error
	switch _, _, err := itemsBefore(ctx, read, run, 0, 1); {
	case errors.As(err, &perr) && (perr.Code == protocol.CodeInvalidParams || perr.Code == protocol.CodeMethodNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// reportHistory is the run's newest reports before the cursor, each whole
// with its body, newest first.
func reportHistory(ctx context.Context, read Call, r protocol.Run, cursor int64, limit int) (string, any, error) {
	type wholeReport struct {
		report
		seq uint64
		// id is set for a report that may carry a body.
		id string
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
				ReportID   string `json:"report_id"`
				Outcome    string `json:"outcome"`
				Summary    string `json:"summary"`
				NextAction string `json:"next_action"`
			}
			if json.Unmarshal(ev.Payload, &p) != nil || p.Kind != "report" {
				continue
			}
			rep := wholeReport{report: report{Outcome: p.Outcome, Summary: p.Summary, NextAction: p.NextAction, At: ev.Time}, seq: ev.Seq}
			switch p.Outcome {
			case protocol.CoordOutcomeSuccess, protocol.CoordOutcomeFailure, protocol.CoordOutcomeBlocked:
				rep.id = p.ReportID
			}
			found = append(found, rep)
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
		fits := i < limit && (i == 0 || size+n <= historyText)
		if fits && rep.id != "" {
			var res protocol.RunReportGetResult
			if getErr := read(ctx, protocol.MethodRunReportGet, protocol.RunReportGetParams{RunID: r.ID, ReportID: rep.id}, &res); getErr != nil {
				return "", nil, getErr
			}
			rep.Body = res.Report.Body
			n += utf8.RuneCountInString(rep.Body)
			fits = i == 0 || size+n <= historyText
		}
		if !fits {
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
	summary := fmt.Sprintf("%d reports of session %s, each with its whole summary and any body, newest first.", len(reps), r.ID)
	if next, ok := out["next_before"]; ok {
		summary += fmt.Sprintf(" Older ones: before %s.", next)
	}
	return summary, out, nil
}

// storedItem is the part of a stored conversation item the messages view
// reads. short is set when the server sent it in its shortened wire form.
type storedItem struct {
	Seq        int64  `json:"seq"`
	Time       string `json:"time"`
	Turn       int64  `json:"turn"`
	Kind       string `json:"kind"`
	Truncated  bool   `json:"truncated"`
	StopReason string `json:"stop_reason"`
	Message    *struct {
		Role        string            `json:"role"`
		MessageID   string            `json:"message_id"`
		ParentID    string            `json:"parent_id"`
		Text        string            `json:"text"`
		Attachments []json.RawMessage `json:"attachments"`
		Complete    bool              `json:"complete"`
	} `json:"message"`

	short       bool
	attachments int
}

// said is whether it is a segment of a message the session's own agent
// wrote, not a subagent's and not a thought.
func (it storedItem) said() bool {
	return it.Kind == "message" && it.Message != nil && it.Message.Role == "assistant" && it.Message.ParentID == ""
}

// stream names the stream of text a segment belongs to. The server writes
// one stream at a time and ends each with a segment marked complete, so a
// message's segments have no other text between them. The turn is not part
// of it: text left open when a prompt arrives is ended in the next turn.
func (it storedItem) stream() string {
	m := it.Message
	return it.Kind + "\x00" + m.Role + "\x00" + m.ParentID + "\x00" + m.MessageID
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
		if it.Message != nil {
			// Only their count is used.
			it.attachments, it.Message.Attachments = len(it.Message.Attachments), nil
		}
		items = append(items, it)
	}
	return items, res, nil
}

// segmentText is a segment's whole text, how many attachments it has
// beyond those the scan counted, and whether the server stored it cut. A
// segment sent in the shortened wire form is read whole.
func segmentText(ctx context.Context, read Call, runID string, it storedItem) (text string, attachments int, lost bool, err error) {
	if !it.short {
		return it.Message.Text, 0, it.Truncated, nil
	}
	var res protocol.RunACPItemResult
	if err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: runID, Seq: it.Seq}, &res); err != nil {
		return "", 0, false, err
	}
	var whole storedItem
	if err := json.Unmarshal(res.Item, &whole); err != nil || whole.Message == nil {
		return "", 0, false, fmt.Errorf("decode stored item %d: not the message it was listed as", it.Seq)
	}
	return whole.Message.Text, whole.attachments + len(whole.Message.Attachments), whole.Truncated, nil
}

// message is one row of the messages view: the text the agent streamed as
// one message. Seq is its first stored item.
type message struct {
	Seq         int64  `json:"seq"`
	At          string `json:"at,omitempty"`
	Text        string `json:"text"`
	Attachments int    `json:"attachments,omitempty"`
	Cut         *cut   `json:"cut,omitempty"`
	// Partial says which part of a message a row is, when not all of it,
	// and Unfinished that its end is not known to be the agent's.
	Partial    string `json:"partial,omitempty"`
	Unfinished string `json:"unfinished,omitempty"`
	Lost       string `json:"lost,omitempty"`
	// NoticesAfter counts the server's notices between this message and
	// the next, and Notice is the more that reads the newest of them.
	NoticesAfter int    `json:"notices_after,omitempty"`
	Notice       string `json:"notice,omitempty"`

	stream string
	last   int64
	// segments are the message's oldest kept segments, newest first;
	// trimmed is set when newer ones were let go.
	segments []storedItem
	kept     int
	trimmed  bool
	// chars is the message's length, exact unless a segment came in the
	// shortened wire form, which counts as a page of text.
	chars int
	exact bool
	// noStart and noEnd are set when the page holds the message without
	// its start or its end.
	noStart, noEnd bool
	// cutStored is set when the server stored a segment cut.
	cutStored bool
	// stopped is how the message's turn ended, when not by the agent
	// ending it, and stoppedAt that turn end's seq.
	stopped   string
	stoppedAt int64
	// newer are the notices between the message and the next one, inside
	// those between its segments, and older those met since its oldest
	// segment: before the message, unless an older segment follows.
	newer, inside, older notices
}

// notices are server notices a scan met: how many, and the newest.
type notices struct {
	count  int
	newest int64
}

func (n *notices) met(seq int64) {
	if n.count++; n.count == 1 {
		n.newest = seq
	}
}

// and is n with the older notices o.
func (n notices) and(o notices) notices {
	if n.count == 0 {
		return o
	}
	return notices{n.count + o.count, n.newest}
}

func (m *message) add(it storedItem) {
	m.Seq = it.Seq
	// Notices met before this older segment lie inside the message.
	m.inside, m.older = m.inside.and(m.older), notices{}
	if it.short {
		m.chars, m.exact = m.chars+historyText, false
	} else {
		m.chars += utf8.RuneCountInString(it.Message.Text)
		m.Attachments += it.attachments
		m.cutStored = m.cutStored || it.Truncated
	}
	m.segments, m.kept = append(m.segments, it), m.kept+keeps(it)
	// A page shows a message from its start, so the newest segments go.
	for m.kept > keptText && len(m.segments) > 1 {
		m.kept -= keeps(m.segments[0])
		m.segments, m.trimmed = m.segments[1:], true
	}
}

// keeps is what keeping a segment costs a scan, in bytes. One sent
// shortened is read whole to be shown, so few of those are kept.
func keeps(it storedItem) int {
	if it.short {
		return len(it.Message.Text) + keptText/wholeReads
	}
	return len(it.Message.Text)
}

// fill sets the message's text from its start, up to budget characters,
// with a cut when that is not all of it.
func (m *message) fill(ctx context.Context, read Call, runID string, budget int) error {
	var b strings.Builder
	got := 0
	for i := len(m.segments) - 1; i >= 0; i-- {
		seg := m.segments[i]
		text, attachments, lost, err := segmentText(ctx, read, runID, seg)
		if err != nil {
			return err
		}
		m.Attachments += attachments
		if lost {
			m.Lost = storedShort
		}
		head, n := runePrefix(text, budget-got)
		b.WriteString(head)
		got += n
		follows := m.trimmed
		for _, later := range m.segments[:i] {
			follows = follows || later.short || later.Message.Text != ""
		}

		if len(head) < len(text) || (follows && (got >= budget || i == 0)) {
			m.Cut = &cut{Chars: got, More: moreFrom(seg, len(head) == len(text), n, m.last)}
			if m.exact {
				m.Cut.Of = m.chars
			}
			break
		}
	}
	m.Text = b.String()
	if after := m.newer.and(m.inside); after.count > 0 {
		m.NoticesAfter, m.Notice = after.count, fmt.Sprintf("i%d.0", after.newest)
	}
	switch {
	case m.noStart && m.noEnd:
		m.Partial = middleOnly
	case m.noStart:
		m.Partial = startMissing
	case m.noEnd && m.Partial == "":
		m.Partial = endMissing
	}
	return nil
}

// endsEmpty is whether the stream's segments after seq, all in items, are
// empty up to the one that ends it.
func endsEmpty(items []storedItem, seq int64, stream string) bool {
	for _, it := range items {
		switch {
		case it.Seq <= seq || it.Message == nil:
		case it.stream() != stream || it.short || it.Truncated || it.Message.Text != "" || it.attachments > 0:
			return false
		case it.Message.Complete:
			return true
		}
	}
	return false
}

// moreFrom is the cursor of a message's text after offset characters of
// segment it, or after all of it when read is set, up to the segment last.
func moreFrom(it storedItem, read bool, offset int, last int64) string {
	if read {
		return fmt.Sprintf("m%d.0.%d", it.Seq+1, last)
	}
	return fmt.Sprintf("m%d.%d.%d", it.Seq, offset, last)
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

// scanState is what a messages page whose scan ended on its bound learned
// that the page below needs: the stream of the message it ended inside of,
// as streamSum has it, or zero; whether it met no text and no turn's end, so
// that an unfinished message below may be the one the agent is writing; the
// notices it met below its last message; and the seq of a turn's end it
// passed without meeting that turn's last message.
type scanState struct {
	inside  int64
	top     bool
	notices notices
	ended   int64
}

// streamSum identifies a stream in a cursor; it is never zero.
func streamSum(stream string) int64 {
	h := fnv.New32a()
	h.Write([]byte(stream))
	return int64(h.Sum32()) + 1
}

// cursor is the next_before for the page before seq.
func (st scanState) cursor(seq int64) string {
	if st == (scanState{}) {
		return strconv.FormatInt(seq, 10)
	}
	top := 0
	if st.top {
		top = 1
	}
	return fmt.Sprintf("%s%d.%d.%d.%d.%d.%d", carried, seq, top, st.notices.count, st.notices.newest, st.ended, st.inside)
}

// parse reads what cursor wrote after carried: the seq, and the state.
func (scanState) parse(rest string) (seq string, st scanState, ok bool) {
	parts := strings.Split(rest, ".")
	if len(rest) > 96 || len(parts) != 6 {
		return "", st, false
	}
	var nums [5]int64
	for i, part := range parts[1:] {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || n < 0 {
			return "", st, false
		}
		nums[i] = n
	}
	st = scanState{top: nums[0] != 0, ended: nums[3], inside: nums[4]}
	if nums[1] > 0 {
		st.notices = notices{int(min(nums[1], 1<<20)), nums[2]}
	}
	return parts[0], st, true
}

// messageHistory is the newest messages of the run's agent before the
// cursor, each whole, oldest first. A message is stored as the segments it
// was streamed in. A page ends between two messages, so each is returned
// once and whole, but for one a bounded scan cannot read to its start,
// which is marked partial.
func messageHistory(ctx context.Context, read Call, r protocol.Run, before int64, above scanState, limit int) (string, any, error) {
	if !r.ACP {
		switch earlier, err := recordedOverACP(ctx, read, r.ID); {
		case err != nil:
			return "", nil, err
		case !earlier:
			return "", nil, invalid("session %s runs in a terminal now, where the agent's messages are not stored; read its terminal without view, or its reports with view reports", r.ID)
		}
	}
	if before <= 0 {
		above = scanState{top: true}
	}
	// rows are newest first, as a backward scan meets them; cur is the one
	// whose start the scan has not passed yet.
	rows := []*message{}
	var cur *message
	// low is the oldest item scanned and next the cursor of the page after
	// this one, zero for none, with carry for it.
	low, next, carry := max(before, 0), int64(0), scanState{}
	// top is set until the scan meets text or a turn's end: what above says
	// lies over the page holds for an unfinished message met there.
	scanned, size, expired, top, done := 0, 0, false, true, false
	// pending are the notices met since the last message began, and ended
	// how the turn whose end the scan last passed stopped, when not by the
	// agent ending it.
	pending := above.notices
	var ended string
	var endedAt int64
	if above.ended > 0 {
		// The item can have expired since the page that named it.
		var res protocol.RunACPItemResult
		var end storedItem
		var perr *protocol.Error
		switch err := read(ctx, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: r.ID, Seq: above.ended}, &res); {
		case errors.As(err, &perr) && (perr.Code == protocol.CodeNotFound || perr.Code == protocol.CodeUnavailable):
		case err != nil:
			return "", nil, err
		case json.Unmarshal(res.Item, &end) == nil && end.Kind == "turn_end" && end.StopReason != "end_turn":
			ended, endedAt = end.StopReason, above.ended
		}
	}
	// deferred is set when the oldest message met goes to the next page,
	// which starts below the last one kept so that it meets the notices
	// between the two again.
	deferred := false
	deferTo := func() int64 { return rows[len(rows)-2].Seq }
	// closed ends the open message: the scan has seen what precedes it.
	closed := func() {
		switch {
		case cur == nil:
			return
		case cur.chars == 0 && cur.Attachments == 0 && !cur.cutStored:
			// A stream the agent opened and wrote nothing to.
			next, rows = cur.Seq, rows[:len(rows)-1]
			pending = cur.newer.and(cur.inside).and(cur.older)
			ended, endedAt = cur.stopped, cur.stoppedAt
		case len(rows) > 1 && size+cur.chars > historyText:
			// It does not fit: the next page starts with it.
			next, done, deferred, pending = deferTo(), true, true, cur.newer
			rows = rows[:len(rows)-1]
		default:
			size, next = size+cur.chars, cur.Seq
			done = len(rows) == limit || size >= historyText
			pending = cur.older
		}
		cur = nil
	}
scan:
	for page := 0; ; page++ {
		if page == scanPages {
			// The scan ended on its bound. A message it is inside of goes
			// to the next page when others are on this one; alone, it is
			// returned as a part.
			switch next = low; {
			case cur != nil && len(rows) > 1:
				// The page below meets these notices again.
				next, pending = deferTo(), cur.newer
				rows = rows[:len(rows)-1]
			case cur != nil:
				cur.noStart, cur.exact, pending = true, false, cur.older
				carry = scanState{inside: streamSum(cur.stream), notices: pending}
			default:
				carry = scanState{notices: pending}
				if top {
					carry.inside, carry.top = above.inside, above.top
				}
				if ended != "" {
					carry.ended = endedAt
				}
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
					cur.newer, pending = pending, notices{}
					switch {
					case it.Message.Complete && ended != "":
						cur.Unfinished = fmt.Sprintf(turnStopped, clip(ended, 40))
						cur.stopped, cur.stoppedAt = ended, endedAt
					case it.Message.Complete:
					case top && above.inside == streamSum(cur.stream):
						cur.noEnd, cur.exact = true, false
					case top && above.top:
						cur.Unfinished = stillWritten
					default:
						// Other text or a turn's end follows it, so it was
						// never ended.
						cur.Unfinished = interrupted
					}
					ended = ""
					cur.add(it)
					rows = append(rows, cur)
				}
				top = false
			case it.Kind == "turn_end" || it.Kind == "reset":
				if closed(); done {
					break scan
				}
				top, ended = false, ""
				if it.StopReason != "end_turn" {
					ended, endedAt = it.StopReason, it.Seq
				}
			case it.Kind == "turn_start":
				ended = ""
			case it.Kind == "notice" && cur != nil:
				cur.older.met(it.Seq)
			case it.Kind == "notice":
				pending.met(it.Seq)
			}
		}
		if len(items) == 0 || items[0].Seq <= res.OldestSeq {
			// The start of the stored history: nothing is older, unless the
			// oldest message was left for the next page.
			if cur != nil && res.TruncatedBefore {
				cur.Partial = startExpired
			}
			if closed(); !deferred {
				next = 0
			}
			break
		}
	}
	out := map[string]any{"run_id": r.ID, "view": viewMessages}
	budget := historyText
	for _, m := range rows {
		if err := m.fill(ctx, read, r.ID, budget); err != nil {
			return "", nil, err
		}
		budget -= utf8.RuneCountInString(m.Text)
	}
	slices.Reverse(rows)
	out["untrusted"] = map[string]any{"messages": rows}
	summary := fmt.Sprintf("%d messages of session %s's agent, oldest first.", len(rows), r.ID)
	if next > 0 {
		cursor := carry.cursor(next)
		out["next_before"] = cursor
		summary += fmt.Sprintf(" Older ones: before %s.", cursor)
		if len(rows) == 0 {
			summary = fmt.Sprintf("No agent message in the %d stored items read of session %s; older ones: before %s.", scanned, r.ID, cursor)
		}
	}
	if pending.count > 0 {
		// Notices older than every message of the page.
		out["notices_older"], out["notice_older"] = pending.count, fmt.Sprintf("i%d.0", pending.newest)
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
	bad := invalid("more %q is not a cut's more this session returned", clip(more, 64))
	if len(more) < 2 || len(more) > 64 {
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
			out["cut"] = cut{Chars: n, Of: utf8.RuneCountInString(item), More: next}
			summary += " The rest: more " + next + "."
		}
		out["untrusted"] = map[string]any{"text": text}
		return summary, out, nil
	case more[0] == 'm' && len(nums) == 3:
		newest, _, err := itemsBefore(ctx, read, r.ID, 0, 1)
		if err != nil {
			return "", nil, err
		}
		if len(newest) == 0 || nums[0] > min(nums[2], newest[0].Seq) {
			return "", nil, bad
		}
		from, last := nums[0], min(nums[2], newest[0].Seq)
		var b strings.Builder
		got, skip, stream, reads, attachments := 0, int(min(nums[1], 1<<30)), "", 0, 0
		answer := func(next string) (string, any, error) {
			out["untrusted"] = map[string]any{"text": b.String()}
			if attachments > 0 {
				out["attachments"] = attachments
			}
			if next == "" {
				return fmt.Sprintf("The last %d characters of the message.", got), out, nil
			}
			out["cut"] = cut{Chars: got, More: next}
			return fmt.Sprintf("The next %d characters of the message. The rest: more %s.", got, next), out, nil
		}
		for page := 0; from <= last; page++ {
			if page == scanPages {
				return answer(fmt.Sprintf("m%d.0.%d", from, last))
			}
			// The items before a seq, as many as the seqs since from, hold
			// every item from from on.
			end := min(from+scanPage, last+1)
			items, _, err := itemsBefore(ctx, read, r.ID, end, int(end-from))
			if err != nil {
				return "", nil, err
			}
			for _, it := range items {
				if it.Seq < from || it.Message == nil {
					continue
				}
				if stream == "" && it.said() {
					stream = it.stream()
				}
				if it.stream() != stream {
					// Other text: the message ended before it.
					if stream == "" {
						return "", nil, bad
					}
					return answer("")
				}
				if it.short {
					if reads == wholeReads {
						return answer(fmt.Sprintf("m%d.%d.%d", it.Seq, skip, last))
					}
					reads++
				}
				text, more, lost, err := segmentText(ctx, read, r.ID, it)
				if err != nil {
					return "", nil, err
				}
				attachments += more
				if lost {
					out["lost"] = storedShort
				}
				skipped, at := runePrefix(text, skip)
				skip -= at
				head, n := runePrefix(text[len(skipped):], historyText-got)
				b.WriteString(head)
				got += n
				switch read := len(skipped)+len(head) == len(text); {
				case read && got == historyText && endsEmpty(items, it.Seq, stream):
					return answer("")
				case !read || (got == historyText && !it.Message.Complete && it.Seq < last):
					return answer(moreFrom(it, read, at+n, last))
				case it.Message.Complete:
					return answer("")
				}
			}
			from = end
		}
		if stream == "" {
			return "", nil, bad
		}
		return answer("")
	}
	return "", nil, bad
}
