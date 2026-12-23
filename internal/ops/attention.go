package ops

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func attention(ctx context.Context, read Call, workspaceID string) ([]protocol.AttentionItem, error) {
	var res protocol.AttentionListResult
	if err := read(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: workspaceID}, &res); err != nil {
		return nil, err
	}
	return res.Items, nil
}

// attentionRow is an attention.list item with what answers it. answer_id
// is the id aether_answer or aether_decide_approval takes. reason is a
// fixed label for the kind; what the agent or teammate wrote, the server's
// reason included, is under untrusted.
type attentionRow struct {
	Kind        string `json:"kind"`
	Reason      string `json:"reason"`
	RunID       string `json:"run_id"`
	WorkspaceID string `json:"workspace_id"`
	Harness     string `json:"harness"`
	Since       string `json:"since,omitempty"`
	Stalled     string `json:"stalled,omitempty"`
	AnswerWith  string `json:"answer_with"`
	AnswerID    string `json:"answer_id,omitempty"`
	// Version and Pictures are set for a session's question that
	// aether_answer must name the version of.
	Version  int    `json:"version,omitempty"`
	Pictures int    `json:"pictures,omitempty"`
	URL      string `json:"url,omitempty"`
	// Cut says where the whole report is, when untrusted.reason is a report
	// the server cut.
	Cut       string         `json:"cut,omitempty"`
	Untrusted *attentionText `json:"untrusted"`
}

// reportStart is how much of a report's summary a reason must show to be
// taken for that report. The server cuts the reason a blocked report puts
// on its session at 256 characters, label included, and this tool cuts any
// reason at 600; neither is marked in the reason itself.
const reportStart = 120

// reportCut reports whether reason shows the start of a report's summary
// and not all of it. A reason the server wrote itself, or rewrote, shows
// neither and is not marked.
func reportCut(reason, summary string) bool {
	// The server turns a report's control characters into spaces.
	flat := func(s string) string {
		return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	}
	shown, whole := flat(reason), flat(summary)
	start := []rune(whole)
	if len(start) <= reportStart {
		return false
	}
	return strings.Contains(shown, string(start[:reportStart])) && !strings.Contains(shown, whole)
}

// cutOf is the cut mark of an item whose reason is its session's own, not a
// request's or a teammate's message: where the whole report is when the
// reason is the cut start of the session's newest report. The reports are
// read only for a reason long enough to be one. The mark is a hint beside
// an unchanged reason: when the reports cannot be read there is none, since
// not knowing is not a cut.
func cutOf(ctx context.Context, read Call, it protocol.AttentionItem, row attentionRow) string {
	if it.Request != nil || it.Message != nil || utf8.RuneCountInString(row.Untrusted.Reason) < reportStart {
		return ""
	}
	reps, err := reports(ctx, read, it.WorkspaceID, it.RunID)
	if err != nil || len(reps) == 0 || !reportCut(row.Untrusted.Reason, reps[0].Summary) {
		return ""
	}
	return wholeIn
}

type attentionText struct {
	Title   string                     `json:"title,omitempty"`
	Reason  string                     `json:"reason,omitempty"`
	Text    string                     `json:"text,omitempty"`
	Options []protocol.AttentionOption `json:"options,omitempty"`
	LinkURL string                     `json:"link_url,omitempty"`
	Schema  json.RawMessage            `json:"schema,omitempty"`
	// A session's question: the option it picks and why, and the one
	// taken at the deadline.
	Pick       string `json:"pick,omitempty"`
	PickReason string `json:"pick_reason,omitempty"`
	Default    string `json:"default,omitempty"`
	Deadline   string `json:"deadline,omitempty"`
	// Kept are a checkout-kept item's subsessions, at most maxKept.
	Kept []protocol.AttentionKept `json:"kept,omitempty"`
}

var attentionLabels = map[string]string{
	protocol.AttentionKindPermission:      "The agent asks permission",
	protocol.AttentionKindQuestion:        "The agent asks a question",
	protocol.AttentionKindQueuedMessage:   "A message awaits your approval to deliver",
	protocol.AttentionKindRoomQuestion:    "A teammate asked a question",
	protocol.AttentionKindConversation:    "The session's agent has no conversation open, for the reason given, and messages wait: a person chooses Retry, Resume or Start a new conversation on its page",
	protocol.AttentionKindDisconnected:    "Agent disconnected",
	protocol.AttentionKindMachineGone:     "The session's machine was removed; a person starts it again on the main server, on its page",
	protocol.AttentionKindBlocked:         "The agent reports it is blocked",
	protocol.AttentionKindNeedsInput:      "The agent needs your input",
	protocol.AttentionKindReady:           "Finished: review the result. Not blocking; nothing waits on the user",
	protocol.AttentionKindFailed:          "The agent reported failure",
	protocol.AttentionKindEnded:           "The server ended the session before it finished; nobody has opened it since",
	protocol.AttentionKindCheckoutKept:    "The server keeps checkouts of the ended session, or of the subsessions under untrusted.kept, for work no branch holds: a person resumes each session or discards its checkout on its page",
	protocol.AttentionKindCheckoutRefused: "The server refused part of this session's checkout, so its diff is out of date. The reason says what to do in the session.",
	protocol.AttentionKindAsk:             "The session asks its owner a question",
}

// stalledLabels replace the kind's label on a stalled session's row, by the
// rule that holds: the agent asked nothing. A rule with no label here is
// named by its value, never by another rule's words.
var stalledLabels = map[string]string{
	string(domain.StallOwedWake):          "Stalled: unread mail started no turn",
	string(domain.StallReadyNotQueued):    "Stalled: a pull request it waits on can merge and nobody queued or merged it",
	string(domain.StallMessageBehindTurn): "Stalled: a message waits behind a turn that shows no progress",
}

func attentionLabel(kind string) string {
	return cmp.Or(attentionLabels[kind], kind)
}

// attentionRowOf is it as surface s lists it; with actions, the
// Assistant answers a replaced question no person-only mark keeps from it,
// by the version the row shows.
func attentionRowOf(it protocol.AttentionItem, l links, s Surface, actions bool) attentionRow {
	text := &attentionText{Title: clip(it.Title, maxReport), Reason: clip(it.Reason, maxText)}
	row := attentionRow{Kind: it.Kind, Reason: attentionLabel(it.Kind), RunID: it.RunID, WorkspaceID: it.WorkspaceID,
		Harness: it.Harness, Since: it.Since, Stalled: it.Stalled, URL: l.run(it.RunID), Untrusted: text}
	if it.Stalled != "" {
		row.Reason = cmp.Or(stalledLabels[it.Stalled], "Stalled: "+it.Stalled)
	}
	for _, k := range it.Kept[:min(len(it.Kept), maxKept)] {
		text.Kept = append(text.Kept, protocol.AttentionKept{RunID: k.RunID, Title: clip(k.Title, maxReport), Repository: clip(k.Repository, maxReport), Branch: clip(k.Branch, maxReport), Reason: clip(k.Reason, maxReport)})
	}
	switch {
	case it.Request != nil:
		row.AnswerID = it.Request.ID
		text.Text, text.LinkURL, text.Schema = clip(it.Request.Title, maxText), it.Request.URL, it.Request.Schema
		text.Options = it.Request.Options
	case it.Message != nil:
		row.AnswerID = it.Message.ID
		text.Text = clip(it.Message.Body, maxText)
		if it.Message.Via == domain.ViaAgentMail {
			row.Reason = domain.AgentMailReason
		}
	case it.Question != nil:
		row.AnswerID = it.Question.ID
		q := it.Question
		text.Text = clip(q.Text, maxText)
		for _, o := range q.Options {
			text.Options = append(text.Options, protocol.AttentionOption{ID: o.ID, Label: o.Label})
		}
		text.Pick, text.PickReason, text.Default, text.Deadline = q.Pick, q.Reason, q.Default, q.Deadline
	}
	row.AnswerWith = answerWith(it)
	switch q := it.Question; {
	case q == nil:
	case s == Assistant && (strings.HasPrefix(row.AnswerWith, personAnswers) || pinned(q) && !actions && strings.HasPrefix(row.AnswerWith, "aether_answer")):
		row.AnswerWith = personAnswers + "; the Assistant may not answer it"
	case pinned(q) && (s != Assistant || actions):
		row.Version, row.Pictures = q.Version, pictures(q)
	}
	return row
}

const personAnswers = "a person in Needs you in the Cloudfield dashboard or cloudfield answer"

// personOnly reports whether only a person answers q.
func personOnly(q *protocol.AttentionQuestion) bool {
	return q.InPerson || q.Group != nil || pictures(q) > 0
}

// pinned reports whether an answer to q must name the version answered.
func pinned(q *protocol.AttentionQuestion) bool {
	return q.Version > 1 || q.Group != nil || pictures(q) > 0
}

func pictures(q *protocol.AttentionQuestion) int {
	n := 0
	for _, o := range q.Options {
		n += len(o.Pictures)
	}
	return n
}

func answerWith(it protocol.AttentionItem) string {
	const dashboard = "the session in the Cloudfield dashboard"
	switch it.Kind {
	case protocol.AttentionKindPermission:
		if it.Request != nil && len(it.Request.Options) > 0 {
			return "aether_decide_approval"
		}
		return "the session's terminal in the Cloudfield dashboard"
	case protocol.AttentionKindQuestion:
		switch {
		case it.Request == nil || len(it.Request.Options) == 0:
			return "the session's terminal in the Cloudfield dashboard"
		case it.Request.URL != "":
			return "open untrusted.link_url, then aether_answer with an option"
		}
		return "aether_answer"
	case protocol.AttentionKindRoomQuestion:
		if it.Message != nil {
			return "aether_answer"
		}
		return dashboard
	case protocol.AttentionKindAsk:
		switch q := it.Question; {
		case q == nil:
			return dashboard
		case q.Ended && !q.ToParent:
			return "Follow up or Dismiss in Needs you in the Cloudfield dashboard: the session ended and nothing reads an answer"
		case personOnly(q):
			return personAnswers + "; a connector may not answer it"
		case pinned(q):
			return "aether_answer with version and option_id or answer"
		}
		return "aether_answer with option_id or answer"
	case protocol.AttentionKindNeedsInput, protocol.AttentionKindBlocked:
		if it.Stalled == string(domain.StallMessageBehindTurn) {
			// A message would wait behind the same turn.
			return dashboard + " (interrupt its turn)"
		}
		return "aether_message_session"
	case protocol.AttentionKindReady:
		return "aether_pr_status, then aether_mark_reviewed or aether_stop_session with outcome"
	case protocol.AttentionKindFailed:
		return "aether_get_session, then aether_message_session or aether_stop_session with outcome"
	}
	return dashboard
}

// ShownAttention is items in the order aether_needs_attention lists them,
// cut where it stops: a request blocks its agent and a sudo request
// expires in minutes, so past the cap it must not fall behind other
// items; a finished session blocks nothing, so it comes last. It sorts
// items in place.
func ShownAttention(items []protocol.AttentionItem) []protocol.AttentionItem {
	slices.SortStableFunc(items, func(a, b protocol.AttentionItem) int {
		return cmp.Compare(rank(a), rank(b))
	})
	return items[:min(len(items), maxAttention)]
}

func rank(it protocol.AttentionItem) int {
	switch it.Kind {
	case protocol.AttentionKindPermission, protocol.AttentionKindQuestion, protocol.AttentionKindQueuedMessage, protocol.AttentionKindRoomQuestion,
		protocol.AttentionKindAsk:
		return 0
	case protocol.AttentionKindReady:
		return 2
	}
	return 1
}

func needsAttention(ctx context.Context, c calls, in workspaceFilterInput) (string, any, error) {
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	var res protocol.AttentionListResult
	if err = c.read(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: in.WorkspaceID, Shown: c.surface == Assistant}, &res); err != nil {
		return "", nil, err
	}
	items := res.Items
	shown := ShownAttention(items)
	rows := make([]attentionRow, 0, len(shown))
	for _, it := range shown {
		row := attentionRowOf(it, l, c.surface, c.actions)
		row.Cut = cutOf(ctx, c.read, it, row)
		rows = append(rows, row)
	}
	out := map[string]any{"items": rows}
	finished := 0
	for _, it := range items {
		if it.Kind == protocol.AttentionKindReady {
			finished++
		}
	}
	text := fmt.Sprintf("%d items need you, pending requests first, then oldest first.", len(items)-finished)
	if finished == len(items) {
		text = "Nothing needs you."
	}
	if finished > 0 {
		text += fmt.Sprintf(" %d finished sessions await review last; they are not blocking.", finished)
	}
	switch {
	case len(items) == 0:
		return "Nothing needs you.", out, nil
	case len(items) > len(rows):
		out["total"], out["truncated"] = len(items), true
		return fmt.Sprintf("Showing %d of %d items. ", len(rows), len(items)) + text, out, nil
	}
	return text, out, nil
}
