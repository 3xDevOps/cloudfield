package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// MethodQuestionAnswer answers a question a session asked its owner. It
// needs Steer on the asking session, and is refused while another member
// holds its control.
const MethodQuestionAnswer = "question.answer"

// MethodQuestionDismiss closes an open question of a session that ended,
// which nobody will answer. It needs Steer on that session.
const MethodQuestionDismiss = "question.dismiss"

// MethodQuestionHistory lists the closed questions of the caller's
// sessions, the last closed first, with what closed each. It needs View.
const MethodQuestionHistory = "question.history"

// A question.history page holds QuestionHistoryPage questions unless the
// call asks for another limit, at most QuestionHistoryMaxPage.
const (
	QuestionHistoryPage    = 50
	QuestionHistoryMaxPage = 100
)

// QuestionHistoryParams narrows the list to one workspace; empty lists
// every workspace the caller reaches. Before is the Next of the previous
// page.
type QuestionHistoryParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Before      string `json:"before,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// QuestionHistoryResult is one page. Next is set while older questions
// remain; a page may hold fewer than its limit with Next set.
type QuestionHistoryResult struct {
	Items []QuestionHistoryItem `json:"items"`
	Next  string                `json:"next,omitempty"`
}

// QuestionHistoryItem is one closed question and how it closed. AskedAt
// and ClosedAt are RFC 3339. AnswerOption is the option answered or taken
// as the default, AnswerText an answer in words. AnsweredBy is the member
// who answered or dismissed it, empty when nobody did. AnsweredThrough
// names the connector and client that answered, or the grant an
// Assistant's answer passed under; it is empty for the Cloudfield app and
// CLI and for an Assistant answer a person approved on its card.
type QuestionHistoryItem struct {
	RunID           string            `json:"run_id"`
	WorkspaceID     string            `json:"workspace_id"`
	Title           string            `json:"title"`
	Harness         string            `json:"harness"`
	AskedAt         string            `json:"asked_at"`
	ClosedAt        string            `json:"closed_at"`
	Question        AttentionQuestion `json:"question"`
	AnswerOption    string            `json:"answer_option,omitempty"`
	AnswerText      string            `json:"answer_text,omitempty"`
	AnsweredBy      string            `json:"answered_by,omitempty"`
	AnsweredThrough string            `json:"answered_through,omitempty"`
}

// QuestionDismissParams names the question to dismiss.
type QuestionDismissParams struct {
	QuestionID string `json:"question_id"`
}

// CapabilityAskOwner is in coord.status's capabilities while the
// session's workspace has questions on and mail wakes the session:
// coord.ask to owner and the guide text about it.
const CapabilityAskOwner = "coord.ask.owner"

// CapabilityReportQuestions is in coord.status's capabilities while the
// session's workspace has questions on: coord.report takes questions.
const CapabilityReportQuestions = "coord.report.questions"

// CoordAskOwner is coord.ask's to for a question to the session's owner.
const CoordAskOwner = "owner"

// Question limits, enforced by the server and published so the CLI can
// refuse a question before it reaches the wire.
const (
	// CoordMaxOpenQuestions is how many open questions a live session may
	// hold; a live subsession's count against its lead.
	CoordMaxOpenQuestions = 3
	// CoordMaxReportQuestions is how many questions one report may carry.
	CoordMaxReportQuestions = 3
	// CoordMaxQuestionOptions bounds a question's options.
	CoordMaxQuestionOptions = 8
	// CoordMaxOptionIDBytes bounds an option's id, and
	// CoordMaxOptionLabelBytes its label.
	CoordMaxOptionIDBytes    = 32
	CoordMaxOptionLabelBytes = 256
	// CoordMaxPickReasonBytes bounds why the asker picks its option.
	CoordMaxPickReasonBytes = 512
	// A question's deadline, in minutes: only with a default.
	CoordMinQuestionDeadline     = 5
	CoordMaxQuestionDeadline     = 24 * 60
	CoordDefaultQuestionDeadline = 2 * 60
)

// Question urgencies.
const (
	QuestionUrgencyBlocking = "blocking"
	QuestionUrgencySoon     = "soon"
	QuestionUrgencyFYI      = "fyi"
)

// Question states.
const (
	QuestionOpen         = "open"
	QuestionAnswered     = "answered"
	QuestionDefaulted    = "defaulted"
	QuestionAnsweredLate = "answered_late"
	QuestionWithdrawn    = "withdrawn"
	QuestionStanding     = "answered_by_standing"
	QuestionOverruled    = "overruled"
	QuestionSuperseded   = "superseded"
	QuestionDismissed    = "dismissed"
)

// CoordQuestionOption is one answer a question offers.
type CoordQuestionOption struct {
	ID    string `json:"id" jsonschema:"a short id such as a, b or wait (letters, digits, - and _)"`
	Label string `json:"label" jsonschema:"what choosing it does"`
}

// CoordQuestionChoice is how a question may be answered and what happens
// when nobody answers.
type CoordQuestionChoice struct {
	Options []CoordQuestionOption `json:"options,omitempty" jsonschema:"up to 8 answers to choose from; a person may also answer in words"`
	Pick    string                `json:"pick,omitempty" jsonschema:"the option id you would choose"`
	Reason  string                `json:"reason,omitempty" jsonschema:"why you pick it, in one or two sentences"`
	Default string                `json:"default,omitempty" jsonschema:"the option id taken at the deadline if nobody answers: the one cheapest to undo, never one that skips a gate such as a review"`
	// DeadlineMinutes is when the default is taken.
	DeadlineMinutes int    `json:"deadline_minutes,omitempty" jsonschema:"minutes until the default is taken: 5 to 1440, 120 when left out; only with default"`
	Urgency         string `json:"urgency,omitempty" jsonschema:"blocking, soon (when left out) or fyi"`
	InPerson        bool   `json:"in_person,omitempty" jsonschema:"only a person in the Cloudfield app or CLI may answer; set it for releases, tags, credentials, repository settings and security disclosure"`
}

// CoordQuestion is one question a report carries for the session's owner.
type CoordQuestion struct {
	Text string `json:"text" jsonschema:"one specific question for your owner"`
	CoordQuestionChoice
}

// Empty reports a choice with nothing set.
func (c CoordQuestionChoice) Empty() bool {
	return len(c.Options) == 0 && c.Pick == "" && c.Reason == "" && c.Default == "" &&
		c.DeadlineMinutes == 0 && c.Urgency == "" && !c.InPerson
}

// Deadline is the question's deadline, zero without a default.
func (c CoordQuestionChoice) Deadline() time.Duration {
	switch {
	case c.Default == "":
		return 0
	case c.DeadlineMinutes == 0:
		return CoordDefaultQuestionDeadline * time.Minute
	}
	return time.Duration(c.DeadlineMinutes) * time.Minute
}

// ValidateQuestion refuses a question the server would not store: text
// empty or over CoordMaxBodyBytes, an option without an id or label or
// with one twice, an option id of -, a pick or default that names no option, a deadline
// without a default or out of range, or an unknown urgency.
func ValidateQuestion(text string, c CoordQuestionChoice) error {
	switch {
	case strings.TrimSpace(text) == "":
		return errors.New("the question's text is required")
	case len(text) > CoordMaxBodyBytes:
		return fmt.Errorf("the question's text exceeds %d bytes", CoordMaxBodyBytes)
	case !utf8.ValidString(text):
		return errors.New("the question's text is not valid UTF-8")
	case len(c.Options) > CoordMaxQuestionOptions:
		return fmt.Errorf("a question offers at most %d options", CoordMaxQuestionOptions)
	case len(c.Reason) > CoordMaxPickReasonBytes:
		return fmt.Errorf("reason exceeds %d bytes", CoordMaxPickReasonBytes)
	case c.Reason != "" && c.Pick == "":
		return errors.New("reason explains a pick; set pick too")
	}
	seen := map[string]bool{}
	for _, o := range c.Options {
		if o.ID == "-" {
			return errors.New("option id - is reserved: cloudfield answer reads an answer in words from stdin for it")
		}
		if !validOptionID(o.ID) {
			return fmt.Errorf("option id %q must be 1 to %d letters, digits, - or _", o.ID, CoordMaxOptionIDBytes)
		}
		if strings.TrimSpace(o.Label) == "" || len(o.Label) > CoordMaxOptionLabelBytes || !utf8.ValidString(o.Label) {
			return fmt.Errorf("option %s needs a label of at most %d bytes", o.ID, CoordMaxOptionLabelBytes)
		}
		if seen[o.ID] {
			return fmt.Errorf("option id %s is listed twice", o.ID)
		}
		seen[o.ID] = true
	}
	switch {
	case c.Pick != "" && !seen[c.Pick]:
		return fmt.Errorf("pick %q is not one of the options", c.Pick)
	case c.Default != "" && !seen[c.Default]:
		return fmt.Errorf("default %q is not one of the options", c.Default)
	case c.DeadlineMinutes != 0 && c.Default == "":
		return errors.New("deadline_minutes needs a default: the deadline is when the default is taken")
	case c.DeadlineMinutes != 0 && (c.DeadlineMinutes < CoordMinQuestionDeadline || c.DeadlineMinutes > CoordMaxQuestionDeadline):
		return fmt.Errorf("deadline_minutes must be %d to %d", CoordMinQuestionDeadline, CoordMaxQuestionDeadline)
	}
	switch c.Urgency {
	case "", QuestionUrgencyBlocking, QuestionUrgencySoon, QuestionUrgencyFYI:
		return nil
	}
	return fmt.Errorf("urgency must be %s, %s or %s", QuestionUrgencyBlocking, QuestionUrgencySoon, QuestionUrgencyFYI)
}

func validOptionID(id string) bool {
	if id == "" || len(id) > CoordMaxOptionIDBytes {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// QuestionAnswerParams answers a question with one of its options or, for
// a person, in words.
type QuestionAnswerParams struct {
	QuestionID string `json:"question_id"`
	OptionID   string `json:"option_id,omitempty"`
	Text       string `json:"text,omitempty"`
}

// QuestionAnswerResult is the question's state after the answer:
// answered, or answered_late after its default was taken.
type QuestionAnswerResult struct {
	State string `json:"state"`
}
