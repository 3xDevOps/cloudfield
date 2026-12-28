package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/store"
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
// AnswerKind is option, words or default, empty for a question closed
// before kinds were kept; AnswerVersion is the version answered. Earlier
// lists the versions a replacement retired, oldest first.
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
	AnswerKind      string            `json:"answer_kind,omitempty"`
	AnswerVersion   int               `json:"answer_version,omitempty"`
	AnsweredBy      string            `json:"answered_by,omitempty"`
	AnsweredThrough string            `json:"answered_through,omitempty"`
	Earlier         []QuestionVersion `json:"earlier,omitempty"`
	// AnswerCheckout, AnswerCheckoutDirty, AnswerCheckoutObservedAt and
	// PicturesOutOfDate are as Checkout, CheckoutDirty, CheckoutObservedAt
	// and PicturesOutOfDate in QuestionAnswerRecord.
	AnswerCheckout           string `json:"answer_checkout,omitempty"`
	AnswerCheckoutDirty      bool   `json:"answer_checkout_dirty,omitempty"`
	AnswerCheckoutObservedAt string `json:"answer_checkout_observed_at,omitempty"`
	PicturesOutOfDate        bool   `json:"pictures_out_of_date,omitempty"`
}

// QuestionVersion is a version of a question that a later one replaced:
// its options and pictures, and when it was asked.
type QuestionVersion struct {
	Version int                   `json:"version"`
	AskedAt string                `json:"asked_at"`
	Options []CoordQuestionOption `json:"options,omitempty"`
	Pick    string                `json:"pick,omitempty"`
	Reason  string                `json:"reason,omitempty"`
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

// CapabilityAskPictures is in coord.status's capabilities while questions
// to the owner may carry pictures, a group and replaces.
const CapabilityAskPictures = "coord.ask.pictures"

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

// Picture and group limits. Asked pictures count toward
// CoordMaxOptionPictures per option.
const (
	CoordMaxOptionPictures      = 4
	CoordMaxPictureIDBytes      = 128
	CoordMaxPictureCaptionBytes = 256
	CoordMaxPictureAltBytes     = 1024
	CoordMaxGroupIDBytes        = 64
	CoordMaxGroupNameBytes      = 128
)

// Picture viewports.
const (
	PictureViewportDesktop = "desktop"
	PictureViewportPhone   = "phone"
)

// QuestionPicture is one retained capture an option shows. The asker sets
// PacketID, ArtifactID, Viewport, Caption and Alt; the server fills the
// rest from the capture and ignores what the asker sent for them.
// Revision is the checkout the capture was taken at; Verified is false
// when the revision is dirty or unknown. Expired says the capture is no
// longer kept.
type QuestionPicture = store.QuestionPicture

// QuestionGroup puts questions of one session asked under the same ID
// together; each keeps its own question ID and answer.
type QuestionGroup struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// CoordQuestionOption is one answer a question offers.
type CoordQuestionOption struct {
	ID       string            `json:"id" jsonschema:"a short id such as a, b or wait (letters, digits, - and _)"`
	Label    string            `json:"label" jsonschema:"what choosing it does"`
	Pictures []QuestionPicture `json:"pictures,omitempty"`
}

// CoordQuestionChoice is how a question may be answered and what happens
// when nobody answers.
type CoordQuestionChoice struct {
	Options []CoordQuestionOption `json:"options,omitempty" jsonschema:"up to 8 answers to choose from; a person may also answer in words"`
	Pick    string                `json:"pick,omitempty" jsonschema:"the option id you would choose"`
	Reason  string                `json:"reason,omitempty" jsonschema:"why you pick it, in one or two sentences"`
	Default string                `json:"default,omitempty" jsonschema:"the option id taken at the deadline if nobody answers: the one cheapest to undo, never one that skips a gate such as a review"`
	// DeadlineMinutes is when the default is taken.
	DeadlineMinutes int            `json:"deadline_minutes,omitempty" jsonschema:"minutes until the default is taken: 5 to 1440, 120 when left out; only with default"`
	Urgency         string         `json:"urgency,omitempty" jsonschema:"blocking, soon (when left out) or fyi"`
	InPerson        bool           `json:"in_person,omitempty" jsonschema:"only a person in the Cloudfield app or CLI may answer; set it for releases, tags, credentials, repository settings and security disclosure"`
	Group           *QuestionGroup `json:"group,omitempty"`
}

// CoordQuestion is one question a report carries for the session's owner.
type CoordQuestion struct {
	Text string `json:"text" jsonschema:"one specific question for your owner"`
	CoordQuestionChoice
	// Replaces is kept only so a report that names it is refused.
	Replaces string `json:"replaces,omitempty"`
}

// Empty reports a choice with nothing set.
func (c CoordQuestionChoice) Empty() bool {
	return len(c.Options) == 0 && c.Pick == "" && c.Reason == "" && c.Default == "" &&
		c.DeadlineMinutes == 0 && c.Urgency == "" && !c.InPerson && c.Group == nil
}

// HasPictures reports whether any option shows a picture.
func (c CoordQuestionChoice) HasPictures() bool {
	for _, o := range c.Options {
		if len(o.Pictures) > 0 {
			return true
		}
	}
	return false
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
		if !validID(o.ID, CoordMaxOptionIDBytes) {
			return fmt.Errorf("option id %q must be 1 to %d letters, digits, - or _", o.ID, CoordMaxOptionIDBytes)
		}
		if strings.TrimSpace(o.Label) == "" || len(o.Label) > CoordMaxOptionLabelBytes || !utf8.ValidString(o.Label) {
			return fmt.Errorf("option %s needs a label of at most %d bytes", o.ID, CoordMaxOptionLabelBytes)
		}
		if seen[o.ID] {
			return fmt.Errorf("option id %s is listed twice", o.ID)
		}
		seen[o.ID] = true
		if err := validatePictures(o); err != nil {
			return err
		}
	}
	if g := c.Group; g != nil {
		if !validID(g.ID, CoordMaxGroupIDBytes) {
			return fmt.Errorf("group id %q must be 1 to %d letters, digits, - or _", g.ID, CoordMaxGroupIDBytes)
		}
		if len(g.Name) > CoordMaxGroupNameBytes || !utf8.ValidString(g.Name) {
			return fmt.Errorf("group name exceeds %d bytes or is not valid UTF-8", CoordMaxGroupNameBytes)
		}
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

func validatePictures(o CoordQuestionOption) error {
	if len(o.Pictures) > CoordMaxOptionPictures {
		return fmt.Errorf("option %s shows at most %d pictures", o.ID, CoordMaxOptionPictures)
	}
	for i, p := range o.Pictures {
		switch {
		case !validID(p.PacketID, CoordMaxPictureIDBytes) || !validID(p.ArtifactID, CoordMaxPictureIDBytes):
			return fmt.Errorf("option %s picture %d needs a packet_id and an artifact_id of letters, digits, - or _", o.ID, i+1)
		case p.Viewport != PictureViewportDesktop && p.Viewport != PictureViewportPhone:
			return fmt.Errorf("option %s picture %d: viewport must be %s or %s", o.ID, i+1, PictureViewportDesktop, PictureViewportPhone)
		case strings.TrimSpace(p.Caption) == "" || len(p.Caption) > CoordMaxPictureCaptionBytes || !utf8.ValidString(p.Caption):
			return fmt.Errorf("option %s picture %d needs a caption of at most %d bytes", o.ID, i+1, CoordMaxPictureCaptionBytes)
		case strings.TrimSpace(p.Alt) == "" || len(p.Alt) > CoordMaxPictureAltBytes || !utf8.ValidString(p.Alt):
			return fmt.Errorf("option %s picture %d needs alt text of at most %d bytes", o.ID, i+1, CoordMaxPictureAltBytes)
		}
	}
	return nil
}

func validID(id string, most int) bool {
	if id == "" || len(id) > most {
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
// a person, in words. Version is the question version the person saw; it
// is required for a question with pictures or past version 1, and an
// answer to another version is refused. A retry with the same
// IdempotencyKey and answer returns the first answer's result.
type QuestionAnswerParams struct {
	QuestionID     string         `json:"question_id"`
	OptionID       string         `json:"option_id,omitempty"`
	Text           string         `json:"text,omitempty"`
	Version        int            `json:"version,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	ShownCheckout  *ShownCheckout `json:"shown_checkout,omitempty"`
	// RunID, when set, must be the question's session; ReplayOnly needs it.
	RunID string `json:"run_id,omitempty"`
	// ReplayOnly answers nothing: it returns the result the Assistant's
	// answer under IdempotencyKey already had, while assistant-actions is
	// on, and refuses any other call.
	ReplayOnly bool `json:"replay_only,omitempty"`
}

// ShownCheckout is the asking session's checkout as the answerer's Needs
// you list showed it: the question's current_revision and current_dirty.
type ShownCheckout struct {
	Revision string `json:"revision"`
	Dirty    bool   `json:"dirty,omitempty"`
}

// QuestionAnswerResult is the question's state after the answer:
// answered, or answered_late after its default was taken, and the version
// answered.
type QuestionAnswerResult struct {
	State   string `json:"state"`
	Version int    `json:"version,omitempty"`
	// Delivery is AnswerDeliveryQueued on a replay of an answer whose
	// prompt still waits in the room or for the agent; "" once delivered.
	Delivery string `json:"delivery,omitempty"`
}

// AnswerDeliveryQueued is the Delivery of an answer not delivered yet.
const AnswerDeliveryQueued = "queued"

// ErrorReasonVersionChanged is the data.reason of the CodeConflict
// question.answer returns when the question is at another version than
// the answer names; ErrorReasonAlreadyAnswered when another answer won;
// ErrorReasonPicturesExpired when every picture of the option picked has
// expired. Data is a QuestionRefusal. No
// other refusal carries any of them.
const (
	ErrorReasonVersionChanged  = "version_changed"
	ErrorReasonPicturesExpired = "pictures_expired"
)

// QuestionRefusal is the data of a version_changed, already_answered or
// pictures_expired refusal: the question's version and state now and, once answered, who
// answered and when. AnsweredBy is a member id, AnsweredByName their
// display name.
type QuestionRefusal struct {
	Reason          string `json:"reason"`
	Version         int    `json:"version"`
	State           string `json:"state"`
	AnsweredBy      string `json:"answered_by,omitempty"`
	AnsweredByName  string `json:"answered_by_name,omitempty"`
	AnsweredThrough string `json:"answered_through,omitempty"`
	ClosedAt        string `json:"closed_at,omitempty"`
}

// Answer kinds: an option, words, or the default taken at the deadline.
const (
	AnswerKindOption  = "option"
	AnswerKindWords   = "words"
	AnswerKindDefault = "default"
)

// MethodCoordQuestion reads one version of a question the session asked,
// or whose answer reached it as its parent, with its answer once given.
const MethodCoordQuestion = "coord.question"

// CoordQuestionParams names the question and version to read.
type CoordQuestionParams struct {
	QuestionID string `json:"question_id"`
	Version    int    `json:"version"`
}

// QuestionAnswerRecord is one version of a question and the answer given
// to that version. Options are the options and pictures that version
// offered; an answer in words maps to no option. AnsweredAt is RFC 3339.
type QuestionAnswerRecord struct {
	QuestionID string                `json:"question_id"`
	Version    int                   `json:"version"`
	Current    int                   `json:"current_version"`
	State      string                `json:"state"`
	Text       string                `json:"text"`
	Options    []CoordQuestionOption `json:"options"`
	Kind       string                `json:"kind,omitempty"`
	OptionID   string                `json:"option_id,omitempty"`
	Words      string                `json:"words,omitempty"`
	AnsweredAt string                `json:"answered_at,omitempty"`
	// Checkout is the asking session's HEAD as the server last saw it,
	// at most a minute before an option with pictures was chosen, empty
	// when it had not seen it in that time; CheckoutDirty is whether the
	// checkout had changes against it and CheckoutObservedAt (RFC 3339) when
	// the server saw it. PicturesOutOfDate is true when a verified picture
	// of the chosen option showed another checkout.
	Checkout           string `json:"checkout,omitempty"`
	CheckoutDirty      bool   `json:"checkout_dirty,omitempty"`
	CheckoutObservedAt string `json:"checkout_observed_at,omitempty"`
	PicturesOutOfDate  bool   `json:"pictures_out_of_date,omitempty"`
}
