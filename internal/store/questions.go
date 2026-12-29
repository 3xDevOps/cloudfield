package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Where a question came from.
const (
	QuestionFromAsk        = "ask"
	QuestionFromReport     = "report"
	QuestionFromNeedsInput = "needs-input"
)

// ErrQuestionCap refuses a question past the open questions its session,
// or its lead, may hold.
var ErrQuestionCap = errors.New("store: too many open questions")

// ErrQuestionKeyConflict refuses a question whose idempotency key the
// session used for another question.
var ErrQuestionKeyConflict = errors.New("store: question idempotency key was used for another question")

// QuestionKeyCap is the most new idempotency keys a repeated ask may match
// to one question, and QuestionVersionCap the most versions a question may
// have. A report's match past QuestionKeyCap takes the place of the
// question's oldest key; no other key or version row is removed before its
// session's.
const (
	QuestionKeyCap     = 16
	QuestionVersionCap = 16
)

// ErrQuestionKeysFull refuses an ask under a new idempotency key that
// matches an open question already matched under QuestionKeyCap keys.
var ErrQuestionKeysFull = errors.New("store: the question already matched as many idempotency keys as it may")

// QuestionKeysFullError is ErrQuestionKeysFull for the question ID.
type QuestionKeysFullError struct{ ID string }

func (e *QuestionKeysFullError) Error() string {
	return ErrQuestionKeysFull.Error() + ": question " + e.ID
}

func (e *QuestionKeysFullError) Unwrap() error { return ErrQuestionKeysFull }

// ErrQuestionVersionsFull refuses a replacement of a question that has
// QuestionVersionCap versions.
var ErrQuestionVersionsFull = errors.New("store: the question has as many versions as it may")

// QuestionVersionsFullError is ErrQuestionVersionsFull for the question ID,
// which NoDefault says has no default.
type QuestionVersionsFullError struct {
	ID        string
	NoDefault bool
}

func (e *QuestionVersionsFullError) Error() string {
	return ErrQuestionVersionsFull.Error() + ": question " + e.ID
}

func (e *QuestionVersionsFullError) Unwrap() error { return ErrQuestionVersionsFull }

// ErrQuestionClosed is a state change that lost: the question is no
// longer in the state it changes from.
var ErrQuestionClosed = errors.New("store: question already closed")

// ErrUnknownOption is an answer that names no option of its question.
var ErrUnknownOption = errors.New("store: not one of the question's options")

// ErrAnswerTooLong is an answer whose reply mail would not fit.
var ErrAnswerTooLong = errors.New("store: answer too long")

// ErrQuestionNoReader refuses an answer to a question of a run that
// ended with no live parent it is attached to: nothing would read it.
var ErrQuestionNoReader = errors.New("store: no session reads an answer to the question")

// ErrQuestionReaderChanged refuses an answer whose ReadBy is not the session
// that would read it now.
var ErrQuestionReaderChanged = errors.New("store: another session reads an answer to the question now")

// ErrQuestionsOff refuses to change a question while its workspace has
// the questions setting off.
var ErrQuestionsOff = errors.New("store: the workspace's questions setting is off")

// ErrQuestionVersionRequired refuses an answer that names no version to
// a question with pictures or past version 1.
var ErrQuestionVersionRequired = errors.New("store: the answer must name the question version it answers")

// QuestionAnswer is a person's answer to a question: an option's id, or
// words in Text. Version is the version answered, 0 for version 1 of a
// question without pictures; Key the answer's idempotency key.
type QuestionAnswer struct {
	ID       string
	OptionID string
	Text     string
	Version  int
	Key      string
	By       domain.MemberID
	ByName   string
	// Through names the connector and client that answered, "" for the
	// Cloudfield app and CLI.
	Through string
	// Device is the device the answer came from, "" when not known.
	Device domain.DeviceID
	// Delegate is the delegate's intended call this answer is, which turns
	// done in the answer's transaction; nil for an answer a person gave.
	Delegate *DelegateAction
	// OpenOnly closes only an open question, never one whose default was
	// taken: an answer a grant a level wrote passed, judged while open.
	OpenOnly bool
	// Checkout is the asking session's HEAD as the answerer's list showed
	// it and the server read it when an option with pictures was chosen,
	// "" when there is none; CheckoutDirty is whether the checkout had
	// changes against it and CheckoutObservedAt when that read started. The answer records them
	// only when CheckoutObservedAt is at most AnswerCheckoutMaxAge before
	// the answer.
	Checkout           string
	CheckoutDirty      bool
	CheckoutObservedAt time.Time
	// PictureRevisions are, once each, the revisions of the chosen
	// option's verified pictures that had not expired when the answer was
	// judged; the answer is marked out of date by them and Checkout.
	PictureRevisions []string
	// ReadBy, when set, is the session the answer must reach: the asking
	// session while it is live, else its live parent. The answer is refused
	// with ErrQuestionReaderChanged when another would read it.
	ReadBy domain.RunID
}

// AnswerCheckoutMaxAge is the oldest checkout reading an answer records.
const AnswerCheckoutMaxAge = 60 * time.Second

// QuestionOption is one answer a question offers.
type QuestionOption struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Pictures []QuestionPicture `json:"pictures,omitempty"`
}

// QuestionPicture is one retained capture an option shows
// (protocol.QuestionPicture).
type QuestionPicture struct {
	PacketID   string `json:"packet_id"`
	ArtifactID string `json:"artifact_id"`
	Viewport   string `json:"viewport"`
	Caption    string `json:"caption"`
	Alt        string `json:"alt"`
	Digest     string `json:"digest,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Verified   bool   `json:"verified,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Expired    bool   `json:"expired,omitempty"`
}

// Question is a question a session asked its owner. OwnerMemberID follows
// the run through a handoff. State is a protocol.Question* value.
type Question struct {
	ID             string
	RunID          domain.RunID
	WorkspaceID    domain.WorkspaceID
	OwnerMemberID  domain.MemberID
	Source         string
	IdempotencyKey string
	Text           string
	Options        []QuestionOption
	Pick           string
	Reason         string
	Default        string
	Deadline       *time.Time
	// DeadlineMinutes is the deadline's duration as asked. To ReplaceQuestion
	// it is the one the replacement names, 0 for none.
	DeadlineMinutes int
	Urgency         string
	InPerson        bool
	State           string
	// Version counts the question's versions: a replacement of its
	// pictures adds one.
	Version   int
	GroupID   string
	GroupName string
	// Answer is the option id or words an answer chose, as rows from
	// before AnswerKind keep it. AnswerKind is option, words or default,
	// and AnswerVersion the version answered.
	Answer        string
	AnswerKind    string
	AnswerOption  string
	AnswerWords   string
	AnswerVersion int
	AnswerKey     string
	// PicturesRequested is the newest request for new pictures, for the
	// version it names; nil when none was made.
	PicturesRequested *PicturesRequest
	AnsweredBy        domain.MemberID
	AnsweredThrough   string
	// AnsweredDevice is the device the answer or dismissal came from, ""
	// when not known.
	AnsweredDevice domain.DeviceID
	// AnswerCheckout, AnswerCheckoutDirty and AnswerCheckoutObservedAt are
	// the answer's QuestionAnswer.Checkout, CheckoutDirty and
	// CheckoutObservedAt; AnswerOutOfDate is true when a verified picture of
	// the chosen option showed another checkout.
	AnswerCheckout           string
	AnswerCheckoutDirty      bool
	AnswerCheckoutObservedAt *time.Time
	AnswerOutOfDate          bool
	CreatedAt                time.Time
	ClosedAt                 *time.Time
}

// Label is option id's label, or "" for an answer in words.
func (q *Question) Label(id string) string {
	for _, o := range q.Options {
		if o.ID == id {
			return o.Label
		}
	}
	return ""
}

// QuestionStore keeps questions.
type QuestionStore interface {
	CreateQuestion(ctx context.Context, q *Question, maxOpen int) (bool, error)
	ReplaceQuestion(ctx context.Context, id string, q *Question) (bool, error)
	QuestionByID(ctx context.Context, id string) (*Question, error)
	QuestionForReader(ctx context.Context, id string, reader domain.RunID) (*Question, error)
	QuestionVersions(ctx context.Context, ids []string) (map[string][]QuestionVersion, error)
	CloseQuestion(ctx context.Context, c QuestionClose) (*Question, *RunMessage, error)
	ReopenQuestion(ctx context.Context, id string, by domain.MemberID, at time.Time) (string, error)
	DismissQuestion(ctx context.Context, id string, by domain.MemberID, device domain.DeviceID, at time.Time) (*Question, error)
	WithdrawQuestion(ctx context.Context, id string, run domain.RunID, at time.Time) (*Question, error)
	DueQuestions(ctx context.Context, now time.Time, limit int) ([]*Question, error)
	OpenQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID) ([]*Question, error)
	DefaultedQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID, since time.Time) ([]*Question, error)
	RunQuestions(ctx context.Context, runs []domain.RunID, defaultedSince time.Time) ([]*Question, error)
	ClosedQuestionsOwnedBy(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID, before *QuestionCursor, limit int) ([]*Question, error)
	SupersedeNeedsInputQuestions(ctx context.Context, run domain.RunID, keep string) ([]*Question, error)
	SupersedeNeedsInputPostedBy(ctx context.Context, run domain.RunID, posted time.Time) ([]*Question, error)
	RequestQuestionPictures(ctx context.Context, id string, r PicturesRequest, mail *RunMessage) (bool, *RunMessage, *Question, error)
}

var _ QuestionStore = (*DB)(nil)

const questionCols = `id, run_id, workspace_id, owner_member_id, source, idempotency_key, text, options, asker_pick, asker_reason,
	default_option, deadline, urgency, in_person, state, answer, answered_by, answered_through, answered_device, created_at, closed_at,
	version, group_id, group_name, answer_kind, answer_option, answer_words, answer_version, answer_key, deadline_minutes,
	pictures_requested_version, pictures_requested_at, pictures_requested_by, pictures_requested_by_name, pictures_requested_key,
	answer_checkout, answer_checkout_dirty, answer_out_of_date, answer_checkout_observed_at`

const liveRunStatus = `status NOT IN (` + terminalStatuses + `)`

func scanQuestion(row interface{ Scan(...any) error }) (*Question, error) {
	var (
		q                             Question
		options                       string
		deadline, closedAt, requestAt *int64
		observedAt                    *int64
		createdAt, inPerson           int64
		dirty, outOfDate              int64
		request                       PicturesRequest
	)
	if err := row.Scan(&q.ID, &q.RunID, &q.WorkspaceID, &q.OwnerMemberID, &q.Source, &q.IdempotencyKey, &q.Text, &options,
		&q.Pick, &q.Reason, &q.Default, &deadline, &q.Urgency, &inPerson, &q.State, &q.Answer, &q.AnsweredBy,
		&q.AnsweredThrough, &q.AnsweredDevice, &createdAt, &closedAt, &q.Version, &q.GroupID, &q.GroupName,
		&q.AnswerKind, &q.AnswerOption, &q.AnswerWords, &q.AnswerVersion, &q.AnswerKey, &q.DeadlineMinutes,
		&request.Version, &requestAt, &request.By, &request.ByName, &request.Key,
		&q.AnswerCheckout, &dirty, &outOfDate, &observedAt); err != nil {
		return nil, err
	}
	if request.Version > 0 && requestAt != nil {
		request.At = decodeTime(*requestAt)
		q.PicturesRequested = &request
	}
	if err := json.Unmarshal([]byte(options), &q.Options); err != nil {
		return nil, fmt.Errorf("question %s options: %w", q.ID, err)
	}
	q.Deadline, q.ClosedAt = decodeTimePtr(deadline), decodeTimePtr(closedAt)
	q.CreatedAt, q.InPerson = decodeTime(createdAt), inPerson != 0
	q.AnswerCheckoutDirty, q.AnswerOutOfDate = dirty != 0, outOfDate != 0
	q.AnswerCheckoutObservedAt = decodeTimePtr(observedAt)
	return &q, nil
}

// CreateQuestion stores q as version 1 of an open question for its run's
// current owner and reports whether it is new. A retry under an
// idempotency key the run used returns the question filed under it, or
// ErrQuestionKeyConflict unless it asks what that key asked (askedAlike)
// with no weaker in_person; an open question of the run that q asks alike
// is returned instead too, so neither returns one with weaker admission.
// With maxOpen above zero it fails ErrQuestionCap when the open questions
// of the run's lead and the lead's live subsessions reach maxOpen; those
// of runs that ended count against no one.
func (d *DB) CreateQuestion(ctx context.Context, q *Question, maxOpen int) (bool, error) {
	if q == nil || q.RunID == "" || q.IdempotencyKey == "" || q.Text == "" {
		return false, errors.New("store: create question: run_id, idempotency_key and text are required")
	}
	if q.Urgency == "" {
		q.Urgency = "soon"
	}
	id, ts, err := prepareCreate("q", q.CreatedAt)
	if err != nil {
		return false, err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return false, fmt.Errorf("store: create question: %w", err)
	}
	deadline, err := encodeTimePtr(q.Deadline)
	if err != nil {
		return false, fmt.Errorf("store: create question: %w", err)
	}
	if q.Options == nil {
		q.Options = []QuestionOption{}
	}
	options, err := json.Marshal(q.Options)
	if err != nil {
		return false, fmt.Errorf("store: create question: %w", err)
	}
	created := false
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		prior, asked, _, txErr := questionByKey(ctx, tx, q.RunID, q.IdempotencyKey)
		if txErr == nil {
			// A needs-input question may have been filed in person because
			// of another open in-person question; a retry may not know that.
			weaker := prior.InPerson != q.InPerson && (q.Source != QuestionFromNeedsInput || !prior.InPerson)
			alike := askedAlike(asked, q) && asked.DeadlineMinutes == q.DeadlineMinutes
			if plainAsk(asked) && plainAsk(q) {
				alike = asked.Text == q.Text && asked.Urgency == q.Urgency
			}
			if weaker || prior.Source != q.Source || !alike {
				return fmt.Errorf("%w: %q", ErrQuestionKeyConflict, q.IdempotencyKey)
			}
			*q = *prior
			return nil
		}
		if !errors.Is(txErr, sql.ErrNoRows) {
			return txErr
		}
		if q.Source == QuestionFromNeedsInput && !q.InPerson {
			// While the run waits on an in-person question, a needs-input
			// question is in person too: its answer is the next prompt.
			if txErr = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM questions WHERE run_id = ? AND state = 'open' AND in_person = 1)`,
				q.RunID).Scan(&q.InPerson); txErr != nil {
				return txErr
			}
		}
		rows, txErr := tx.QueryContext(ctx,
			`SELECT `+questionCols+` FROM questions WHERE run_id = ? AND state = 'open' AND source = ? AND text = ? AND in_person = ? AND urgency = ?`,
			q.RunID, q.Source, q.Text, boolToInt(q.InPerson), q.Urgency)
		if txErr != nil {
			return txErr
		}
		alike, txErr := scanQuestions(rows)
		if txErr != nil {
			return txErr
		}
		for _, open := range alike {
			if plainAsk(open) && plainAsk(q) {
				*q = *open
				return nil
			}
			if askedAlike(open, q) && open.DeadlineMinutes == q.DeadlineMinutes {
				var keys int
				if txErr = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM question_keys WHERE question_id = ?`, open.ID).Scan(&keys); txErr != nil {
					return txErr
				}
				switch {
				case keys >= QuestionKeyCap && q.Source == QuestionFromReport:
					// A report's retry must still find its question, so the
					// latest reports keep their keys.
					if _, txErr = tx.ExecContext(ctx, `DELETE FROM question_keys WHERE rowid = (SELECT MIN(rowid) FROM question_keys WHERE question_id = ?)`,
						open.ID); txErr != nil {
						return txErr
					}
				case keys >= QuestionKeyCap:
					return &QuestionKeysFullError{ID: open.ID}
				}
				if _, txErr = tx.ExecContext(ctx, `INSERT INTO question_keys (run_id, idempotency_key, question_id, version) VALUES (?, ?, ?, ?)`,
					q.RunID, q.IdempotencyKey, open.ID, open.Version); txErr != nil {
					return txErr
				}
				*q = *open
				return nil
			}
		}
		if txErr = tx.QueryRowContext(ctx, `SELECT workspace_id, member_id FROM visible_runs WHERE id = ?`, q.RunID).
			Scan(&q.WorkspaceID, &q.OwnerMemberID); txErr != nil {
			return mapNoRows(txErr)
		}
		if maxOpen > 0 {
			var open int
			if txErr = tx.QueryRowContext(ctx, `
				WITH lead(id) AS (SELECT COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1))
				SELECT COUNT(*) FROM questions q JOIN visible_runs r ON r.id = q.run_id
				WHERE q.state = 'open' AND r.`+liveRunStatus+`
				  AND (q.run_id = (SELECT id FROM lead)
				       OR q.run_id IN (SELECT run_id FROM run_children WHERE detached = 0 AND root_run_id = (SELECT id FROM lead)))`,
				q.RunID).Scan(&open); txErr != nil {
				return txErr
			}
			if open >= maxOpen {
				return ErrQuestionCap
			}
		}
		_, txErr = tx.ExecContext(ctx, `INSERT INTO questions (id, run_id, workspace_id, owner_member_id, source, idempotency_key, text, options,
			asker_pick, asker_reason, default_option, deadline, urgency, in_person, state, group_id, group_name, created_at, deadline_minutes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?, ?, ?)`,
			id, q.RunID, q.WorkspaceID, q.OwnerMemberID, q.Source, q.IdempotencyKey, q.Text, string(options),
			q.Pick, q.Reason, q.Default, deadline, q.Urgency, boolToInt(q.InPerson), q.GroupID, q.GroupName, createdAt, q.DeadlineMinutes)
		if txErr != nil {
			return mapConstraint(txErr, ErrNotFound)
		}
		q.ID, q.CreatedAt, q.State, q.Version = id, ts, "open", 1
		if txErr = insertQuestionVersion(ctx, tx, q, string(options), createdAt); txErr != nil {
			return txErr
		}
		created = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: create question for %s: %w", q.RunID, err)
	}
	return created, nil
}

func mapNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// QuestionByID returns a question.
func (d *DB) QuestionByID(ctx context.Context, id string) (*Question, error) {
	q, err := scanQuestion(d.db.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, id))
	if err != nil {
		return nil, fmt.Errorf("store: question %s: %w", id, mapNoRows(err))
	}
	return q, nil
}

// QuestionClose is one state change of a question: to answered from
// open, to defaulted from open while its run is live, or to answered_late
// from defaulted while its run is live. Reply, when set, is the mail the
// change writes in its transaction to the asking run while it is live;
// ParentReply, once it ended, the mail to its live parent, if it is still
// that parent's attached subsession. CloseQuestion sets the recipient.
// Delegate, when set, is the delegate's intended call the change is, which
// turns done in the same transaction.
//
// Kind is the answer's kind: option with OptionID, words with Words, or
// default, which names no member. Version, when not zero, is the version
// the answer chose from; Key the answer's idempotency key.
// ReadBy, when set, is the session the change must write its mail to.
type QuestionClose struct {
	ID              string
	To              string
	Answer          string
	Kind            string
	OptionID        string
	Words           string
	Version         int
	Key             string
	AnsweredBy      domain.MemberID
	AnsweredThrough string
	AnsweredDevice  domain.DeviceID
	At              time.Time
	Reply           *RunMessage
	ParentReply     *RunMessage
	Delegate        *DelegateAction
	Checkout        string
	CheckoutDirty   bool
	// CheckoutObservedAt is when the server saw Checkout; zero with none.
	CheckoutObservedAt time.Time
	OutOfDate          bool
	ReadBy             domain.RunID
}

const questionRunLive = `EXISTS (SELECT 1 FROM visible_runs WHERE id = questions.run_id AND ` + liveRunStatus + `)`

const questionsOn = `workspace_id IN (SELECT id FROM workspaces WHERE questions = 1)`

// ErrQuestionChanged refuses an answer to a version the question no
// longer has.
var ErrQuestionChanged = errors.New("store: the question changed since that version")

// ErrAnswerReplayed is a retry of the answer the question already
// records under the same idempotency key.
var ErrAnswerReplayed = errors.New("store: the answer was already recorded under this idempotency key")

// ErrAnswerKeyConflict refuses an answer whose idempotency key recorded
// another answer.
var ErrAnswerKeyConflict = errors.New("store: the answer idempotency key recorded another answer")

// CloseQuestion applies c and returns the question as it stands after it,
// and the reply it wrote, if any. Only one change from a state wins; a
// losing one returns the question as the winner left it and
// ErrQuestionClosed, or ErrQuestionsOff while its workspace has the
// questions setting off. It fails ErrQuestionChanged when the question is
// in the state c changes from at another version than c.Version, and for
// c's key ErrAnswerReplayed when the question records c already, or
// ErrAnswerKeyConflict when it records another answer under it.
func (d *DB) CloseQuestion(ctx context.Context, c QuestionClose) (*Question, *RunMessage, error) {
	personal := c.AnsweredBy != "" || c.AnsweredThrough != "" || c.AnsweredDevice != ""
	switch {
	case c.Kind == "default" && (personal || c.To != "defaulted"):
		return nil, nil, fmt.Errorf("store: close question %s: a default names no person", c.ID)
	case (c.Kind == "option" || c.Kind == "words") && (c.AnsweredBy == "" || c.To == "defaulted"):
		return nil, nil, fmt.Errorf("store: close question %s: a person's answer names the person", c.ID)
	case c.Kind != "default" && c.Kind != "option" && c.Kind != "words":
		return nil, nil, fmt.Errorf("store: close question %s: unknown answer kind %q", c.ID, c.Kind)
	}
	var from string
	switch c.To {
	case "answered":
		from = "'open'"
	case "defaulted":
		from = "'open' AND " + questionRunLive
	case "answered_late":
		from = "'defaulted' AND " + questionRunLive
	default:
		return nil, nil, fmt.Errorf("store: close question %s: cannot close to %q", c.ID, c.To)
	}
	at, err := encodeTime(c.At)
	if err != nil {
		return nil, nil, fmt.Errorf("store: close question %s: %w", c.ID, err)
	}
	var observedAt *int64
	if c.Checkout != "" {
		if observedAt, err = encodeTimePtr(&c.CheckoutObservedAt); err != nil {
			return nil, nil, fmt.Errorf("store: close question %s: %w", c.ID, err)
		}
	}
	var (
		q     *Question
		wrote *RunMessage
		lost  error
	)
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, txErr := tx.ExecContext(ctx, `UPDATE questions SET state = ?, answer = ?, answered_by = ?, answered_through = ?, answered_device = ?, closed_at = ?,
			answer_kind = ?, answer_option = ?, answer_words = ?, answer_version = version, answer_key = ?,
			answer_checkout = ?, answer_checkout_dirty = ?, answer_out_of_date = ?, answer_checkout_observed_at = ?
			WHERE id = ? AND (? = 0 OR version = ?) AND `+questionsOn+` AND state = `+from,
			c.To, c.Answer, c.AnsweredBy, c.AnsweredThrough, c.AnsweredDevice, at, c.Kind, c.OptionID, c.Words, c.Key,
			c.Checkout, c.CheckoutDirty, c.OutOfDate, observedAt, c.ID, c.Version, c.Version)
		if txErr != nil {
			return txErr
		}
		n, txErr := res.RowsAffected()
		if txErr != nil {
			return txErr
		}
		if q, txErr = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, c.ID)); txErr != nil {
			return mapNoRows(txErr)
		}
		if n == 0 {
			lost = ErrQuestionClosed
			if on, onErr := workspaceQuestionsOn(ctx, tx, q.WorkspaceID); onErr != nil || !on {
				lost = ErrQuestionsOff
				return onErr
			}
			switch {
			case c.Key != "" && q.AnswerKey == c.Key && q.AnswerKind == c.Kind && q.AnswerOption == c.OptionID && q.AnswerWords == c.Words &&
				q.AnsweredBy == c.AnsweredBy && (c.Version == 0 || q.AnswerVersion == c.Version):
				lost = ErrAnswerReplayed
			case c.Key != "" && q.AnswerKey == c.Key:
				lost = ErrAnswerKeyConflict
			case c.Version != 0 && q.Version != c.Version && (q.State == "open" || q.State == "defaulted" && c.To == "answered_late"):
				lost = ErrQuestionChanged
			}
			return nil
		}
		if txErr = revealQuestions(ctx, tx, c.Delegate != nil, `q.id = ?`, c.ID); txErr != nil {
			return txErr
		}
		if wrote, txErr = questionReply(ctx, tx, q.RunID, c.ReadBy, c.Reply, c.ParentReply); txErr != nil {
			return txErr
		}
		if wrote != nil && c.AnsweredBy != "" {
			if txErr = markMessage(ctx, tx, wrote.ToRun, c.AnsweredBy, false, c.At); txErr != nil {
				return txErr
			}
		}
		if c.Delegate == nil {
			return nil
		}
		return doneDelegateAction(ctx, tx, c.Delegate.Member, c.Delegate.NeedKey, at)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("store: close question %s: %w", c.ID, err)
	}
	if lost != nil {
		return q, nil, lost
	}
	return q, wrote, nil
}

func workspaceQuestionsOn(ctx context.Context, tx *sql.Tx, ws domain.WorkspaceID) (bool, error) {
	var on bool
	if err := tx.QueryRowContext(ctx, `SELECT questions FROM workspaces WHERE id = ?`, ws).Scan(&on); err != nil {
		return false, mapNoRows(err)
	}
	return on, nil
}

// questionReply writes reply to run while it is live, else parentReply to
// its live parent while run is that parent's attached subsession, as its
// reports go, else refuses with ErrQuestionNoReader.
func questionReply(ctx context.Context, tx *sql.Tx, run, readBy domain.RunID, reply, parentReply *RunMessage) (*RunMessage, error) {
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND `+liveRunStatus+`)`, run).Scan(&live); err != nil {
		return nil, err
	}
	m := reply
	if live {
		if readBy != "" && readBy != run {
			return nil, ErrQuestionReaderChanged
		}
		if m == nil {
			return nil, nil
		}
		m.ToRun = run
	} else {
		if m = parentReply; m == nil {
			return nil, ErrQuestionNoReader
		}
		err := tx.QueryRowContext(ctx, `SELECT parent_run_id FROM run_children WHERE run_id = ? AND detached = 0
			AND parent_run_id IN (SELECT id FROM visible_runs WHERE `+liveRunStatus+`)`, run).Scan(&m.ToRun)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrQuestionNoReader
		}
		if err != nil {
			return nil, err
		}
		if readBy != "" && readBy != m.ToRun {
			return nil, ErrQuestionReaderChanged
		}
	}
	if err := insertQuestionMail(ctx, tx, m, RunMessageKindReply); err != nil {
		return nil, err
	}
	return m, nil
}

// insertQuestionMail writes mail of kind a question's change writes. It
// skips the unread cap: a question writes at most two replies and one
// request for pictures per version, and the cap would refuse a change that
// already won. Mail whose key is taken fails the change, so no change is
// recorded without its mail.
func insertQuestionMail(ctx context.Context, tx *sql.Tx, m *RunMessage, kind RunMessageKind) error {
	id, ts, err := prepareCreate("msg", m.CreatedAt)
	if err != nil {
		return err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO run_messages (`+runMessageCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, NULL, NULL, NULL, NULL)
		ON CONFLICT (from_run, idempotency_key) WHERE idempotency_key <> '' DO NOTHING`,
		id, m.WorkspaceID, m.FromRun, m.ToRun, m.Body, kind, m.CorrelationID, m.IdempotencyKey, createdAt)
	if err != nil {
		return fmt.Errorf("question mail: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("question mail: key %q of session %s is taken", m.IdempotencyKey, m.FromRun)
	}
	if err := enqueueCoordAudit(ctx, tx, CoordAuditMessage, `m.id = ?`, id); err != nil {
		return err
	}
	m.ID, m.CreatedAt, m.Kind = id, ts, kind
	return nil
}

// ReopenQuestion undoes by's answer whose delivery failed, against what
// happened meanwhile: superseded once its run filed a newer needs-input
// question, dismissed once the run was archived, else open. It returns
// the state the question is in afterwards.
func (d *DB) ReopenQuestion(ctx context.Context, id string, by domain.MemberID, at time.Time) (string, error) {
	ts, err := encodeTime(at)
	if err != nil {
		return "", fmt.Errorf("store: reopen question %s: %w", id, err)
	}
	const (
		newer    = `EXISTS (SELECT 1 FROM questions n WHERE n.run_id = questions.run_id AND n.source = 'needs-input' AND n.rowid > questions.rowid)`
		archived = `EXISTS (SELECT 1 FROM visible_runs WHERE id = questions.run_id AND archived_at IS NOT NULL)`
	)
	var state string
	err = d.db.QueryRowContext(ctx, `UPDATE questions SET
		state = CASE WHEN `+newer+` THEN 'superseded' WHEN `+archived+` THEN 'dismissed' ELSE 'open' END,
		closed_at = CASE WHEN `+newer+` OR `+archived+` THEN ?1 ELSE NULL END,
		answer = '', answered_by = '', answered_through = '', answered_device = '',
		answer_kind = '', answer_option = '', answer_words = '', answer_version = 0, answer_key = '',
		answer_checkout = '', answer_checkout_dirty = 0, answer_out_of_date = 0, answer_checkout_observed_at = NULL
		WHERE id = ?2 AND state = 'answered' AND answered_by = ?3 RETURNING state`, ts, id, by).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		var q *Question
		if q, err = d.QuestionByID(ctx, id); err == nil {
			return q.State, nil
		}
	}
	if err != nil {
		return "", fmt.Errorf("store: reopen question %s: %w", id, err)
	}
	return state, nil
}

// ErrQuestionRunLive refuses to dismiss a question whose run is live: the
// run may still act on its answer.
var ErrQuestionRunLive = errors.New("store: the question's session is live")

// DismissQuestion closes by's open question of a run that ended as
// dismissed. It fails ErrQuestionsOff while the workspace has the
// questions setting off, ErrQuestionRunLive while the run is live and
// ErrQuestionClosed once the question left open, returning it as it
// stands.
func (d *DB) DismissQuestion(ctx context.Context, id string, by domain.MemberID, device domain.DeviceID, at time.Time) (*Question, error) {
	ts, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: dismiss question %s: %w", id, err)
	}
	var q *Question
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, txErr := tx.ExecContext(ctx, `UPDATE questions SET state = 'dismissed', answered_by = ?, answered_device = ?, closed_at = ?
			WHERE id = ? AND `+questionsOn+` AND state = 'open' AND run_id IN (SELECT id FROM visible_runs WHERE status IN (`+terminalStatuses+`))`, by, device, ts, id)
		if txErr != nil {
			return txErr
		}
		n, txErr := res.RowsAffected()
		if txErr != nil {
			return txErr
		}
		if q, txErr = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, id)); txErr != nil {
			return mapNoRows(txErr)
		}
		if n > 0 {
			return revealQuestions(ctx, tx, false, `q.id = ?`, id)
		}
		on, txErr := workspaceQuestionsOn(ctx, tx, q.WorkspaceID)
		switch {
		case txErr != nil:
			return txErr
		case !on:
			return ErrQuestionsOff
		case q.State != "open":
			return ErrQuestionClosed
		}
		return ErrQuestionRunLive
	})
	if err != nil {
		return q, fmt.Errorf("store: dismiss question %s: %w", id, err)
	}
	return q, nil
}

// ErrQuestionNeedsInput refuses to withdraw a needs-input question: the
// run's report still shows it, and only the run's next report or prompt
// closes both.
var ErrQuestionNeedsInput = errors.New("store: a needs-input question closes with the session's next report")

// WithdrawQuestion closes run's own open question as withdrawn. It fails
// ErrNotFound when run did not ask it, ErrQuestionNeedsInput for a
// needs-input question, ErrQuestionsOff while the workspace has the
// questions setting off and ErrQuestionClosed once the question left
// open, returning it as it stands.
func (d *DB) WithdrawQuestion(ctx context.Context, id string, run domain.RunID, at time.Time) (*Question, error) {
	ts, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: withdraw question %s: %w", id, err)
	}
	var q *Question
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, txErr := tx.ExecContext(ctx, `UPDATE questions SET state = 'withdrawn', closed_at = ?
			WHERE id = ? AND run_id = ? AND source <> 'needs-input' AND `+questionsOn+` AND state = 'open'`, ts, id, run)
		if txErr != nil {
			return txErr
		}
		n, txErr := res.RowsAffected()
		if txErr != nil {
			return txErr
		}
		if q, txErr = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ? AND run_id = ?`, id, run)); txErr != nil {
			return mapNoRows(txErr)
		}
		if n > 0 {
			return revealQuestions(ctx, tx, false, `q.id = ?`, id)
		}
		on, txErr := workspaceQuestionsOn(ctx, tx, q.WorkspaceID)
		switch {
		case txErr != nil:
			return txErr
		case !on:
			return ErrQuestionsOff
		case q.State != "open":
			return ErrQuestionClosed
		}
		return ErrQuestionNeedsInput
	})
	if err != nil {
		return q, fmt.Errorf("store: withdraw question %s: %w", id, err)
	}
	return q, nil
}

// DueQuestions lists up to limit open questions of live runs, in
// workspaces with questions on, whose deadline is at or before now,
// earliest first.
func (d *DB) DueQuestions(ctx context.Context, now time.Time, limit int) ([]*Question, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: due questions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+questionCols+` FROM questions
		WHERE state = 'open' AND deadline IS NOT NULL AND deadline <= ?
		  AND run_id IN (SELECT id FROM visible_runs WHERE `+liveRunStatus+`)
		  AND workspace_id IN (SELECT id FROM workspaces WHERE questions = 1)
		ORDER BY deadline LIMIT ?`, at, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due questions: %w", err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: due questions: %w", err)
	}
	return out, nil
}

// OpenQuestionsOwnedBy lists the open questions of member's sessions in
// workspace ws, oldest first, from idx_questions_open.
func (d *DB) OpenQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID) ([]*Question, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+questionCols+` FROM questions
		WHERE workspace_id = ? AND owner_member_id = ? AND state = 'open' ORDER BY created_at, id`, ws, member)
	if err != nil {
		return nil, fmt.Errorf("store: open questions of %s: %w", member, err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: open questions of %s: %w", member, err)
	}
	return out, nil
}

// MemberOpenQuestions lists the open questions of member's sessions in
// every workspace, oldest first.
func (d *DB) MemberOpenQuestions(ctx context.Context, member domain.MemberID) ([]*Question, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+questionCols+` FROM questions
		WHERE owner_member_id = ? AND state = 'open' ORDER BY created_at, id`, member)
	if err != nil {
		return nil, fmt.Errorf("store: open questions of %s: %w", member, err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: open questions of %s: %w", member, err)
	}
	return out, nil
}

// DefaultedQuestionsOwnedBy lists the questions of member's sessions in
// workspace ws that took their default after since, live or ended, in the
// order they did, from idx_questions_defaulted.
func (d *DB) DefaultedQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID, since time.Time) ([]*Question, error) {
	after, err := encodeTime(since)
	if err != nil {
		return nil, fmt.Errorf("store: defaulted questions of %s: %w", member, err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+questionCols+` FROM questions
		WHERE workspace_id = ? AND owner_member_id = ? AND state = 'defaulted' AND closed_at > ? ORDER BY closed_at, id`, ws, member, after)
	if err != nil {
		return nil, fmt.Errorf("store: defaulted questions of %s: %w", member, err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: defaulted questions of %s: %w", member, err)
	}
	return out, nil
}

// WithdrawnQuestions counts the questions of run its session withdrew
// since since.
func (d *DB) WithdrawnQuestions(ctx context.Context, run domain.RunID, since time.Time) (int, error) {
	ts, err := encodeTime(since)
	if err != nil {
		return 0, fmt.Errorf("store: withdrawn questions of session %s: %w", run, err)
	}
	var n int
	if err = d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM questions WHERE run_id = ? AND state = 'withdrawn' AND closed_at >= ?`, run, ts).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: withdrawn questions of session %s: %w", run, err)
	}
	return n, nil
}

// RunQuestions lists the open questions of runs, and those that took
// their default at or after defaultedSince, oldest first, from
// idx_questions_run.
func (d *DB) RunQuestions(ctx context.Context, runs []domain.RunID, defaultedSince time.Time) ([]*Question, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	ids, err := json.Marshal(runs)
	if err != nil {
		return nil, fmt.Errorf("store: questions of sessions: %w", err)
	}
	since, err := encodeTime(defaultedSince)
	if err != nil {
		return nil, fmt.Errorf("store: questions of sessions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+questionCols+` FROM questions
		WHERE run_id IN (SELECT value FROM json_each(?)) AND state IN ('open', 'defaulted')
		  AND (state = 'open' OR closed_at >= ?)
		ORDER BY created_at, id`, string(ids), since)
	if err != nil {
		return nil, fmt.Errorf("store: questions of sessions: %w", err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: questions of sessions: %w", err)
	}
	return out, nil
}

// QuestionCursor is the last question of a page of closed questions.
type QuestionCursor struct {
	ClosedAt time.Time
	ID       string
}

// ClosedQuestionsOwnedBy lists up to limit closed questions of member's
// sessions in workspaces, the last closed first, after before unless it is
// nil.
func (d *DB) ClosedQuestionsOwnedBy(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID, before *QuestionCursor, limit int) ([]*Question, error) {
	if len(workspaces) == 0 {
		return nil, nil
	}
	query, args, err := closedQuestionsQuery(member, workspaces, before, limit)
	if err != nil {
		return nil, fmt.Errorf("store: closed questions of %s: %w", member, err)
	}
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: closed questions of %s: %w", member, err)
	}
	out, err := scanQuestions(rows)
	if err != nil {
		return nil, fmt.Errorf("store: closed questions of %s: %w", member, err)
	}
	return out, nil
}

// closedQuestionsQuery names its index for the reason endedUnopenedQuery
// does.
func closedQuestionsQuery(member domain.MemberID, workspaces []domain.WorkspaceID, before *QuestionCursor, limit int) (string, []any, error) {
	ids, err := json.Marshal(workspaces)
	if err != nil {
		return "", nil, err
	}
	query := `SELECT ` + questionCols + ` FROM questions INDEXED BY idx_questions_closed
		WHERE owner_member_id = ? AND state <> 'open' AND workspace_id IN (SELECT value FROM json_each(?))`
	args := []any{member, string(ids)}
	if before != nil {
		var at int64
		if at, err = encodeTime(before.ClosedAt); err != nil {
			return "", nil, err
		}
		query += ` AND (closed_at, id) < (?, ?)`
		args = append(args, at, before.ID)
	}
	return query + ` ORDER BY closed_at DESC, id DESC LIMIT ?`, append(args, limit), nil
}

func scanQuestions(rows *sql.Rows) ([]*Question, error) {
	defer rows.Close() //nolint:errcheck // read-only
	var out []*Question
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// SupersedeNeedsInputQuestions closes the run's open needs-input questions
// but the one with id keep, and returns those it closed: the run reported
// again.
func (d *DB) SupersedeNeedsInputQuestions(ctx context.Context, run domain.RunID, keep string) ([]*Question, error) {
	return d.supersedeNeedsInput(ctx, run, `id <> ?`, keep)
}

// SupersedeNeedsInputPostedBy closes the run's open needs-input questions
// created by posted, and returns those it closed: a prompt posted then
// answered them.
func (d *DB) SupersedeNeedsInputPostedBy(ctx context.Context, run domain.RunID, posted time.Time) ([]*Question, error) {
	cutoff, err := encodeTime(posted)
	if err != nil {
		return nil, err
	}
	return d.supersedeNeedsInput(ctx, run, `created_at <= ?`, cutoff)
}

func (d *DB) supersedeNeedsInput(ctx context.Context, run domain.RunID, cond string, arg any) ([]*Question, error) {
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	var closed []*Question
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		rows, txErr := tx.QueryContext(ctx, `UPDATE questions SET state = 'superseded', closed_at = ?
			WHERE run_id = ? AND state = 'open' AND source = 'needs-input' AND `+cond+` RETURNING `+questionCols, at, run, arg)
		if txErr != nil {
			return txErr
		}
		if closed, txErr = scanQuestions(rows); txErr != nil {
			return txErr
		}
		return revealQuestions(ctx, tx, false, `q.run_id = ? AND q.state = 'superseded' AND q.closed_at = ?`, run, at)
	})
	if err != nil {
		return nil, fmt.Errorf("store: supersede needs-input questions of %s: %w", run, err)
	}
	return closed, nil
}

// dismissQuestions closes an archived run's open questions.
const dismissQuestions = `UPDATE questions SET state = 'dismissed', closed_at = ? WHERE run_id = ? AND state = 'open'`
