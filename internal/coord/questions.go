package coord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// questionSweepInterval is how often open questions past their deadline
// take their default.
const questionSweepInterval = time.Minute

// questionSweepBatch bounds the due questions one pass reads at a time.
const questionSweepBatch = 100

// askOwner is coord.ask to the session's owner: it stores the question and
// returns at once, and the answer, or the default at the deadline, arrives
// as mail.
func (s *Service) askOwner(ctx context.Context, from domain.RunID, p protocol.CoordAskParams) (protocol.CoordAskResult, *protocol.Error) {
	const method = protocol.MethodCoordAsk
	self, rpcErr := s.resolveRun(ctx, method, from)
	if rpcErr != nil {
		return protocol.CoordAskResult{}, rpcErr
	}
	on, err := s.questionsOn(ctx, self)
	if err != nil {
		return protocol.CoordAskResult{}, internalError(method, err)
	}
	if !on {
		return protocol.CoordAskResult{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: to owner is off: workspace %s has the questions setting off (a workspace admin turns it on with `cloudfield workspace settings --questions on`); report needs-input instead",
			method, self.WorkspaceID)}
	}
	switch {
	case p.ToRunID != "":
		return protocol.CoordAskResult{}, invalidParams(method, "to owner takes no to_run_id")
	case p.IdempotencyKey == "":
		return protocol.CoordAskResult{}, invalidParams(method, "idempotency_key is required")
	case len(p.IdempotencyKey) > protocol.CoordMaxIdempotencyKeyBytes || strings.ContainsAny(p.IdempotencyKey, "\x00\r\n"):
		return protocol.CoordAskResult{}, invalidParams(method, "idempotency_key is invalid")
	case p.Default == "" && p.Replaces == "":
		return protocol.CoordAskResult{}, invalidParams(method,
			"to owner needs options and a default, the option taken at the deadline while you keep working; if nothing can proceed without an answer, report needs-input")
	}
	if err = protocol.ValidateQuestion(p.Body, p.CoordQuestionChoice); err != nil {
		return protocol.CoordAskResult{}, invalidParams(method, err.Error())
	}
	if !s.cfg.PictureQuestions && (p.Replaces != "" || p.HasPictures() || p.Group != nil) {
		return protocol.CoordAskResult{}, invalidParams(method, picturesNotYet)
	}
	var problem string
	if p.CoordQuestionChoice, problem, err = s.resolvePictures(ctx, self, p.CoordQuestionChoice); err != nil {
		return protocol.CoordAskResult{}, internalError(method, err)
	} else if problem != "" {
		return protocol.CoordAskResult{}, invalidParams(method, problem)
	}
	if !s.mailWakes(self) {
		return protocol.CoordAskResult{}, invalidParams(method, fmt.Sprintf(
			"mail does not wake session %s, so an answer would wait unread; report needs-input, whose answer comes as your next prompt", from))
	}
	q := newQuestion(from, store.QuestionFromAsk, p.IdempotencyKey, p.Body, p.CoordQuestionChoice, s.now())
	var created bool
	if p.Replaces != "" {
		q.DeadlineMinutes = p.DeadlineMinutes
		created, err = s.cfg.Questions.ReplaceQuestion(ctx, p.Replaces, q)
	} else {
		created, err = s.cfg.Questions.CreateQuestion(ctx, q, protocol.CoordMaxOpenQuestions)
	}
	if err != nil {
		return protocol.CoordAskResult{}, questionError(method, from, err)
	}
	if created {
		s.questionChanged(ctx, q)
	}
	return protocol.CoordAskResult{QuestionID: q.ID, Version: q.Version}, nil
}

// Withdraw is coord.withdraw: it closes one of from's own open questions
// to its owner, from ask --owner or a report's questions, which the owner
// answered some other way, so Needs you drops it and its default is never
// taken.
func (s *Service) Withdraw(ctx context.Context, from domain.RunID, p protocol.CoordWithdrawParams) (protocol.CoordWithdrawResult, *protocol.Error) {
	const method = protocol.MethodCoordWithdraw
	if s.cfg.Disabled || s.cfg.Questions == nil {
		return protocol.CoordWithdrawResult{}, unavailable(method)
	}
	if !s.enterRun(from) {
		return protocol.CoordWithdrawResult{}, runClosing(method)
	}
	defer s.leaveRun(from)
	if p.QuestionID == "" {
		return protocol.CoordWithdrawResult{}, invalidParams(method, "question_id is required")
	}
	q, err := s.cfg.Questions.WithdrawQuestion(ctx, p.QuestionID, from, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return protocol.CoordWithdrawResult{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
			"%s: session %s asked no question %s", method, from, p.QuestionID)}
	case errors.Is(err, store.ErrQuestionsOff):
		return protocol.CoordWithdrawResult{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: workspace %s has the questions setting off", method, q.WorkspaceID)}
	case errors.Is(err, store.ErrQuestionNeedsInput):
		return protocol.CoordWithdrawResult{}, invalidParams(method, fmt.Sprintf(
			"question %s is your needs-input report's; your next report closes it", q.ID))
	case errors.Is(err, store.ErrQuestionClosed):
		msg := fmt.Sprintf("%s: question %s is already %s", method, q.ID, q.State)
		if q.State != protocol.QuestionWithdrawn {
			msg += "; read your inbox for what closed it"
		}
		return protocol.CoordWithdrawResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: msg}
	case err != nil:
		return protocol.CoordWithdrawResult{}, internalError(method, err)
	}
	s.questionChanged(ctx, q)
	return protocol.CoordWithdrawResult{QuestionID: q.ID, State: q.State}, nil
}

// QuestionRecord is coord.question: one version of a question from asked,
// or whose reply mail reached from as its parent, with the answer given to
// that version.
func (s *Service) QuestionRecord(ctx context.Context, from domain.RunID, p protocol.CoordQuestionParams) (protocol.QuestionAnswerRecord, *protocol.Error) {
	const method = protocol.MethodCoordQuestion
	if s.cfg.Disabled || s.cfg.Questions == nil {
		return protocol.QuestionAnswerRecord{}, unavailable(method)
	}
	if !s.enterRun(from) {
		return protocol.QuestionAnswerRecord{}, runClosing(method)
	}
	defer s.leaveRun(from)
	if p.QuestionID == "" || p.Version < 1 {
		return protocol.QuestionAnswerRecord{}, invalidParams(method, "question_id and a version from 1 are required")
	}
	q, err := s.cfg.Questions.QuestionForReader(ctx, p.QuestionID, from)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.QuestionAnswerRecord{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
			"%s: session %s did not ask question %s and no answer to it reached the session", method, from, p.QuestionID)}
	}
	if err != nil {
		return protocol.QuestionAnswerRecord{}, internalError(method, err)
	}
	self, perr := s.resolveRun(ctx, method, from)
	if perr != nil {
		return protocol.QuestionAnswerRecord{}, perr
	}
	if perr = s.ownerReaches(ctx, method, self); perr != nil {
		return protocol.QuestionAnswerRecord{}, perr
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, q.WorkspaceID)
	if err != nil {
		return protocol.QuestionAnswerRecord{}, internalError(method, err)
	}
	if !ws.Questions {
		return protocol.QuestionAnswerRecord{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: workspace %s has the questions setting off", method, q.WorkspaceID)}
	}
	versions, err := s.cfg.Questions.QuestionVersions(ctx, []string{q.ID})
	if err != nil {
		return protocol.QuestionAnswerRecord{}, internalError(method, err)
	}
	i := slices.IndexFunc(versions[q.ID], func(v store.QuestionVersion) bool { return v.Version == p.Version })
	if i < 0 {
		return protocol.QuestionAnswerRecord{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
			"%s: question %s has no version %d; it is at version %d", method, q.ID, p.Version, q.Version)}
	}
	rec := protocol.QuestionAnswerRecord{QuestionID: q.ID, Version: p.Version, Current: q.Version, State: q.State, Text: q.Text,
		Options: []protocol.CoordQuestionOption{}}
	for _, o := range versions[q.ID][i].Options {
		rec.Options = append(rec.Options, protocol.CoordQuestionOption{ID: o.ID, Label: o.Label, Pictures: o.Pictures})
	}
	if err = s.markExpiredPictures(ctx, q, rec.Options); err != nil {
		return protocol.QuestionAnswerRecord{}, internalError(method, err)
	}
	if q.AnswerKind != "" && q.AnswerVersion == p.Version && q.ClosedAt != nil {
		rec.Kind, rec.OptionID, rec.Words = q.AnswerKind, q.AnswerOption, q.AnswerWords
		rec.AnsweredAt = q.ClosedAt.UTC().Format(time.RFC3339)
		rec.Checkout, rec.CheckoutDirty, rec.PicturesOutOfDate = q.AnswerCheckout, q.AnswerCheckoutDirty, q.AnswerOutOfDate
		if q.AnswerCheckoutObservedAt != nil {
			rec.CheckoutObservedAt = q.AnswerCheckoutObservedAt.UTC().Format(time.RFC3339)
		}
	}
	readQuestion(&rec, s.cfg.CarriedReads.Reads(carry.Viewer{Member: self.MemberID, Run: from}).Line(ctx, q.RunID))
	return rec, nil
}

// readQuestion puts line, when not empty, in place of what the session that
// asked rec wrote in it: its text, its options' labels and their pictures'
// captions and alt text.
func readQuestion(rec *protocol.QuestionAnswerRecord, line string) {
	if line == "" {
		return
	}
	rec.Text = line
	for i := range rec.Options {
		rec.Options[i].Label = line
		pictures := slices.Clone(rec.Options[i].Pictures)
		for j := range pictures {
			pictures[j].Caption, pictures[j].Alt = line, line
		}
		rec.Options[i].Pictures = pictures
	}
}

// mailWakes reports whether mail starts a turn in run, which coord.ask to
// owner needs.
func (s *Service) mailWakes(run *domain.Run) bool {
	return !run.Protected && (s.cfg.MailWakes == nil || s.cfg.MailWakes(run.ID))
}

// questionsOn reports whether run's workspace has questions on. With it
// off, nothing about questions reaches the run: no to owner, no report
// questions, no needs-input question, no hint, no guide text.
func (s *Service) questionsOn(ctx context.Context, run *domain.Run) (bool, error) {
	if s.cfg.Questions == nil {
		return false, nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return false, fmt.Errorf("read workspace %s: %w", run.WorkspaceID, err)
	}
	return ws.Questions, nil
}

// Events records a member's events. Satisfied by *memberevent.Recorder.
type Events interface {
	Record(ctx context.Context, e memberevent.Event) error
}

// questionChanged tells Needs you and pushes to read q's run again, and
// records q as its owner's event: open, or settled once closed. The
// question is already stored, so an event that cannot be recorded is
// logged, not returned.
func (s *Service) questionChanged(ctx context.Context, q *store.Question) {
	ctx = context.WithoutCancel(ctx)
	_, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: q.WorkspaceID, RunID: q.RunID,
		Payload: events.RunQuestionPayload{QuestionID: q.ID, State: q.State}})
	if err != nil {
		slog.Warn("coord: publish run.question", "question", q.ID, "error", err)
	}
	if s.cfg.Events == nil {
		return
	}
	if err = s.cfg.Events.Record(ctx, memberevent.QuestionEvent(q)); err != nil {
		slog.Warn("coord: record the question as its owner's event", "question", q.ID, "error", err)
	}
}

func newQuestion(run domain.RunID, source, key, text string, c protocol.CoordQuestionChoice, now time.Time) *store.Question {
	q := &store.Question{RunID: run, Source: source, IdempotencyKey: key, Text: text,
		Pick: c.Pick, Reason: c.Reason, Default: c.Default, Urgency: c.Urgency, InPerson: c.InPerson}
	if c.Group != nil {
		q.GroupID, q.GroupName = c.Group.ID, c.Group.Name
	}
	for _, o := range c.Options {
		q.Options = append(q.Options, store.QuestionOption{ID: o.ID, Label: o.Label, Pictures: o.Pictures})
	}
	if d := c.Deadline(); d > 0 {
		at := now.Add(d)
		q.Deadline, q.DeadlineMinutes = &at, int(d/time.Minute)
	}
	return q
}

const picturesNotYet = "pictures, groups and replaces are not available yet; ask without them"

func questionError(method string, run domain.RunID, err error) *protocol.Error {
	var full *store.QuestionKeysFullError
	var versions *store.QuestionVersionsFullError
	switch {
	case errors.Is(err, store.ErrQuestionCap):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: session %s and its lead's other subsessions hold %d open questions for their owner, the limit; work on, and read the answers or defaults in your inbox",
			method, run, protocol.CoordMaxOpenQuestions)}
	case errors.Is(err, store.ErrQuestionKeyConflict):
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": " + err.Error() + "; use a new key for a new question"}
	case errors.Is(err, store.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: replaces names no question session %s asked", method, run)}
	case errors.Is(err, store.ErrQuestionClosed):
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": the question replaces names is no longer open; read your inbox for what closed it"}
	case errors.Is(err, store.ErrQuestionNeedsInput):
		return invalidParams(method, "a needs-input question cannot be replaced; your next report replaces it")
	case errors.Is(err, store.ErrQuestionsOff):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": the workspace has the questions setting off"}
	case errors.As(err, &full):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: question %s already matched %d idempotency keys; retry one of those asks with its key and its payload unchanged, or, while it has fewer than %d versions, replace it with replaces", method, full.ID, store.QuestionKeyCap, store.QuestionVersionCap)}
	case errors.As(err, &versions):
		again := "ask again under a new idempotency key"
		if versions.NoDefault {
			again = "put it in your next report's questions under a new idempotency key, as it has no default"
		}
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: question %s has %d versions, the most it may have; withdraw it with ask --withdraw %s, then %s; if the withdrawal is refused because the question was answered, read that answer in your inbox instead",
			method, versions.ID, store.QuestionVersionCap, versions.ID, again)}
	case errors.Is(err, store.ErrQuestionReplaceChanges):
		return invalidParams(method, "replaces keeps the text, options, default, urgency, in_person and group of the question and changes only pictures, pick and reason; ask a new question to change more")
	}
	return internalError(method, err)
}

// reportQuestionsDone, once a report took effect in a workspace with
// questions on, files a needs-input report's question and the report's
// questions, and supersedes the run's earlier needs-input question.
// summary is the report's cleaned summary.
func (s *Service) reportQuestionsDone(ctx context.Context, run domain.RunID, p protocol.CoordReportParams, summary string, result *protocol.CoordReportResult) *protocol.Error {
	const method = protocol.MethodCoordReport
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return rpcErr
	}
	on, err := s.questionsOn(ctx, self)
	if err != nil {
		return internalError(method, err)
	}
	if !on {
		if s.cfg.Questions == nil {
			return nil
		}
		// Needs-input questions asked while it was on: superseded here so
		// turning it on again brings no stale one back.
		if _, err = s.cfg.Questions.SupersedeNeedsInputQuestions(ctx, run, ""); err != nil {
			return internalError(method, err)
		}
		return nil
	}
	keep := ""
	if p.Outcome == protocol.CoordOutcomeNeedsInput {
		inPerson := slices.ContainsFunc(p.Questions, func(q protocol.CoordQuestion) bool { return q.InPerson })
		q, askErr := s.askNeedsInput(ctx, run, "needs-input:"+p.IdempotencyKey, summary, inPerson)
		if askErr != nil {
			return internalError(method, askErr)
		}
		keep = q.ID
		result.QuestionIDs = append(result.QuestionIDs, q.ID)
	}
	superseded, err := s.cfg.Questions.SupersedeNeedsInputQuestions(ctx, run, keep)
	if err != nil {
		return internalError(method, err)
	}
	for _, q := range superseded {
		s.questionChanged(ctx, q)
	}
	var refused []string
	for i, asked := range p.Questions {
		q := newQuestion(run, store.QuestionFromReport, fmt.Sprintf("report:%s:%d", p.IdempotencyKey, i), asked.Text, asked.CoordQuestionChoice, s.now())
		created, err := s.cfg.Questions.CreateQuestion(ctx, q, protocol.CoordMaxOpenQuestions)
		if errors.Is(err, store.ErrQuestionCap) {
			refused = append(refused, fmt.Sprint(i+1))
			continue
		}
		if err != nil {
			return questionError(method, run, err)
		}
		if created {
			s.questionChanged(ctx, q)
		}
		result.QuestionIDs = append(result.QuestionIDs, q.ID)
	}
	if len(refused) > 0 {
		result.Hint = fmt.Sprintf("Question %s was not filed: this session and its lead's other subsessions hold %d open questions, the limit. File it again once one is answered.",
			strings.Join(refused, ", "), protocol.CoordMaxOpenQuestions)
	} else if len(p.Questions) == 0 && p.Outcome != protocol.CoordOutcomeNeedsInput &&
		(strings.Contains(p.Summary, "?") || strings.Contains(p.Summary, "ASK")) {
		result.Hint = "Your summary may ask something. A question written in a summary reaches nobody: if you need your owner's answer, put it in questions or ask with to owner."
	}
	return nil
}

// validateReportQuestions refuses a report whose questions the server
// would not store.
func validateReportQuestions(questions []protocol.CoordQuestion, pictures bool) string {
	if len(questions) > protocol.CoordMaxReportQuestions {
		return fmt.Sprintf("questions lists %d; at most %d are allowed", len(questions), protocol.CoordMaxReportQuestions)
	}
	for i, q := range questions {
		if err := protocol.ValidateQuestion(q.Text, q.CoordQuestionChoice); err != nil {
			return fmt.Sprintf("question %d: %v", i+1, err)
		}
		switch {
		case !pictures && (q.HasPictures() || q.Group != nil || q.Replaces != ""):
			return fmt.Sprintf("question %d: %s", i+1, picturesNotYet)
		case q.Replaces != "":
			return fmt.Sprintf("question %d: a report's question cannot replace one; replace it with coord.ask to owner and replaces", i+1)
		}
	}
	return ""
}

// askNeedsInput files a needs-input report's question: blocking, with no
// default, answered as the run's next prompt; in person when any question
// filed with the report is, so a connector cannot answer it either.
func (s *Service) askNeedsInput(ctx context.Context, run domain.RunID, key, summary string, inPerson bool) (*store.Question, error) {
	q := &store.Question{RunID: run, Source: store.QuestionFromNeedsInput, IdempotencyKey: key, Text: summary,
		Urgency: protocol.QuestionUrgencyBlocking, InPerson: inPerson}
	created, err := s.cfg.Questions.CreateQuestion(ctx, q, 0)
	if created {
		s.questionChanged(ctx, q)
	}
	return q, err
}

// Question returns a question.
func (s *Service) Question(ctx context.Context, id string) (*store.Question, error) {
	if s.cfg.Questions == nil {
		return nil, store.ErrNotFound
	}
	return s.cfg.Questions.QuestionByID(ctx, id)
}

// ReopenQuestion undoes by's answer to a needs-input question whose
// delivery as the next prompt failed, and returns its state afterwards.
func (s *Service) ReopenQuestion(ctx context.Context, id string, by domain.MemberID) (string, error) {
	state, err := s.cfg.Questions.ReopenQuestion(ctx, id, by, s.now())
	if err == nil {
		if q, getErr := s.cfg.Questions.QuestionByID(ctx, id); getErr == nil {
			s.questionChanged(ctx, q)
		}
	}
	return state, err
}

// DismissQuestion closes by's open question of a run that ended.
func (s *Service) DismissQuestion(ctx context.Context, id string, by domain.MemberID, device domain.DeviceID) (*store.Question, error) {
	q, err := s.cfg.Questions.DismissQuestion(ctx, id, by, device, s.now())
	if err == nil {
		s.questionChanged(ctx, q)
	}
	return q, err
}

// OpenQuestionsOwnedBy lists the open questions of member's sessions in
// workspace ws.
func (s *Service) OpenQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID) ([]*store.Question, error) {
	return s.cfg.Questions.OpenQuestionsOwnedBy(ctx, ws, member)
}

// DefaultedQuestionsOwnedBy lists the questions of member's sessions in
// workspace ws that took their default after since.
func (s *Service) DefaultedQuestionsOwnedBy(ctx context.Context, ws domain.WorkspaceID, member domain.MemberID, since time.Time) ([]*store.Question, error) {
	return s.cfg.Questions.DefaultedQuestionsOwnedBy(ctx, ws, member, since)
}

// RunQuestions lists the open questions of runs and those that took their
// default at or after defaultedSince.
func (s *Service) RunQuestions(ctx context.Context, runs []domain.RunID, defaultedSince time.Time) ([]*store.Question, error) {
	return s.cfg.Questions.RunQuestions(ctx, runs, defaultedSince)
}

// AnswerQuestion records a's answer: from open as answered, or after the
// default was taken, while the run is live, as answered_late. It writes
// the reply mail in the same transaction and wakes its reader. A
// needs-input question gets no mail: its answer is the run's next prompt,
// which the caller delivers. A losing answer returns the question as it
// stands and store.ErrQuestionClosed; an answer whose mail would pass
// protocol.CoordMaxBodyBytes fails store.ErrAnswerTooLong before anything
// changes. The mail of an answer a grant passed names the member's
// Assistant and the grant, which a.Through holds, and says it is not the
// member's consent for restricted actions (the liaison plan's reply rule).
// The answer binds to a.Version, or to version 1 of a question without
// pictures when a.Version is 0; store.ErrQuestionChanged refuses another.
// An answer with a.OpenOnly closes only an open question.
func (s *Service) AnswerQuestion(ctx context.Context, a store.QuestionAnswer) (*store.Question, error) {
	q, err := s.Question(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	version := a.Version
	if version == 0 {
		if q.Version > 1 || hasPictures(q) {
			return q, fmt.Errorf("question %s is at version %d: %w", q.ID, q.Version, store.ErrQuestionVersionRequired)
		}
		version = 1
	}
	answer := a.Text
	shown := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return ' '
	}, a.Text)
	who := a.ByName
	switch {
	case a.Delegate != nil && a.Delegate.GrantID != "":
		who += "'s " + a.Through
	case a.Through != "":
		who += " through " + a.Through
	}
	kind, pictures := protocol.AnswerKindWords, ""
	if a.OptionID != "" {
		label := q.Label(a.OptionID)
		if label == "" {
			return q, fmt.Errorf("option %q: %w", a.OptionID, store.ErrUnknownOption)
		}
		// The session wrote the label: quoted on one line, it cannot pass for
		// more of the person's answer or for another mail.
		answer, kind, pictures = a.OptionID, protocol.AnswerKindOption, pictureLines(q, a.OptionID)
		shown = fmt.Sprintf("%s chose option %s: %q", cleanCoordText(who, protocol.CoordMaxBodyBytes), a.OptionID, cleanCoordText(label, protocol.CoordMaxBodyBytes))
	}
	to := protocol.QuestionAnswered
	if q.State == protocol.QuestionDefaulted {
		to = protocol.QuestionAnsweredLate
	}
	if to == protocol.QuestionAnsweredLate && a.OpenOnly {
		return q, fmt.Errorf("question %s took its default; an answer a level's grant passed closes only an open question: %w", q.ID, store.ErrQuestionClosed)
	}
	c := store.QuestionClose{ID: q.ID, To: to, Answer: answer, Kind: kind, OptionID: a.OptionID, Version: version, Key: a.Key,
		AnsweredBy: a.By, AnsweredThrough: a.Through, AnsweredDevice: a.Device, At: s.now(), Delegate: a.Delegate, ReadBy: a.ReadBy}
	outOfDate, parentOutOfDate := "", ""
	if kind == protocol.AnswerKindWords {
		c.Words = a.Text
	} else if age := c.At.Sub(a.CheckoutObservedAt); a.Checkout != "" && age >= 0 && age <= store.AnswerCheckoutMaxAge {
		c.Checkout, c.CheckoutDirty, c.CheckoutObservedAt = a.Checkout, a.CheckoutDirty, a.CheckoutObservedAt
		var taken []string
		for _, revision := range a.PictureRevisions {
			if a.CheckoutDirty || revision != a.Checkout {
				taken = append(taken, revision)
			}
		}
		if len(taken) > 0 {
			c.OutOfDate = true
			now := a.Checkout
			if a.CheckoutDirty {
				now += " with uncommitted changes"
			}
			line := "\nThe pictures were out of date: taken at " + strings.Join(taken, " and ") + ", %s checkout was at " + now +
				fmt.Sprintf(" when the server read it, %d s before the answer.", age/time.Second)
			outOfDate, parentOutOfDate = fmt.Sprintf(line, "your"), fmt.Sprintf(line, "subsession "+string(q.RunID)+"'s")
		}
	}
	// A retry of an answer, or one to a question no longer open to it, is
	// the store's to replay or refuse, before any new mail is sized.
	settled := a.Key != "" && a.Key == q.AnswerKey || q.State != protocol.QuestionOpen && q.State != protocol.QuestionDefaulted
	if !settled && version != q.Version {
		ws, wsErr := s.cfg.Store.GetWorkspace(ctx, q.WorkspaceID)
		if wsErr != nil {
			return nil, wsErr
		}
		if !ws.Questions {
			return nil, store.ErrQuestionsOff
		}
		return q, fmt.Errorf("question %s is at version %d: %w", q.ID, q.Version, store.ErrQuestionChanged)
	}
	if !settled && q.Source != store.QuestionFromNeedsInput {
		asked, inWords := askedPhrase(q), ""
		if versioned(q) {
			inWords = " in words"
		}
		mails := func(tail string) {
			c.Reply, c.ParentReply = nil, nil
			switch {
			case kind == protocol.AnswerKindOption && to == protocol.QuestionAnsweredLate:
				c.Reply = questionMail(q, to, fmt.Sprintf("Your %s was answered after your default was taken:", asked), shown, outOfDate+tail)
			case kind == protocol.AnswerKindOption:
				c.Reply = questionMail(q, to, fmt.Sprintf("Your %s was answered:", asked), shown, outOfDate+tail)
				c.ParentReply = questionMail(q, to, fmt.Sprintf("Your subsession %s ended before its %s was answered. Its answer:", q.RunID, asked), shown, parentOutOfDate+tail)
			case to == protocol.QuestionAnsweredLate:
				c.Reply = questionMail(q, to, fmt.Sprintf("%s answered your %s%s after your default was taken:", who, asked, inWords), shown, tail)
			default:
				c.Reply = questionMail(q, to, fmt.Sprintf("Your %s was answered by %s%s:", asked, who, inWords), shown, tail)
				c.ParentReply = questionMail(q, to, fmt.Sprintf("Your subsession %s ended before its %s was answered. %s answered%s:", q.RunID, asked, who, inWords), shown, tail)
			}
			if a.Delegate != nil && a.Delegate.GrantID != "" {
				consent := fmt.Sprintf("\nThis is not %s's consent for releases, credentials, repository settings or other restricted actions.", cleanCoordText(a.ByName, protocol.CoordMaxBodyBytes))
				for _, m := range []*store.RunMessage{c.Reply, c.ParentReply} {
					if m != nil {
						m.Body += consent
					}
				}
			}
		}
		mails(pictures)
		if pictures != "" && longestMail(c.Reply, c.ParentReply) > protocol.CoordMaxBodyBytes {
			mails(pictureReference(s.cli(ctx, q.RunID), q.ID, version))
		}
		most := protocol.CoordMaxBodyBytes
		for _, m := range []*store.RunMessage{c.Reply, c.ParentReply} {
			if m != nil {
				most = min(most, protocol.CoordMaxBodyBytes-(len(m.Body)-len(shown)))
			}
		}
		if len(shown) > most {
			return q, fmt.Errorf("%w: question %s takes an answer of at most %d bytes, so its mail fits %d bytes",
				store.ErrAnswerTooLong, q.ID, most, protocol.CoordMaxBodyBytes)
		}
	}
	q, wrote, err := s.cfg.Questions.CloseQuestion(ctx, c)
	if err != nil {
		return q, err
	}
	// A needs-input answer is told once its delivery settles
	// (QuestionSettled), so the card that sent it is still shown to say
	// how delivery went.
	if q.Source != store.QuestionFromNeedsInput {
		s.questionChanged(ctx, q)
	}
	if wrote != nil {
		s.wakeInbox(wrote.ToRun)
	}
	return q, nil
}

func hasPictures(q *store.Question) bool {
	return slices.ContainsFunc(q.Options, func(o store.QuestionOption) bool { return len(o.Pictures) > 0 })
}

// versioned reports whether q's mail names its version: a question with
// pictures, a group or a replacement. Any other's mail reads as before
// versions.
func versioned(q *store.Question) bool {
	return q.Version > 1 || q.GroupID != "" || hasPictures(q)
}

func askedPhrase(q *store.Question) string {
	if versioned(q) {
		return fmt.Sprintf("question %s (%s), version %d,", q.ID, quoteQuestion(q.Text), q.Version)
	}
	return fmt.Sprintf("question %s (%s)", q.ID, quoteQuestion(q.Text))
}

// pictureLines lists the pictures of q's option id, one line each, as the
// reply mail names them.
func pictureLines(q *store.Question, id string) string {
	var b strings.Builder
	for _, o := range q.Options {
		if o.ID != id {
			continue
		}
		for i, p := range o.Pictures {
			fmt.Fprintf(&b, "\nOption %s picture %d: %s, packet %s, artifact %s", o.ID, i+1, p.Viewport, p.PacketID, p.ArtifactID)
			if p.Digest != "" {
				b.WriteString(", digest " + p.Digest)
			}
			if p.Verified {
				b.WriteString(", revision " + p.Revision)
			}
			b.WriteString(".")
		}
	}
	return b.String()
}

func pictureReference(cli, id string, version int) string {
	return fmt.Sprintf("\nIts pictures do not fit this mail: read them with `%s question %s --version %d`.", cli, id, version)
}

func longestMail(ms ...*store.RunMessage) int {
	n := 0
	for _, m := range ms {
		if m != nil {
			n = max(n, len(m.Body))
		}
	}
	return n
}

// QuestionSettled tells Needs you and pushes that the delivery of q's
// answer as its run's next prompt settled, delivered or uncertain.
func (s *Service) QuestionSettled(ctx context.Context, q *store.Question) {
	s.questionChanged(ctx, q)
}

// SupersedeNeedsInput marks run's open needs-input question superseded: a
// member's prompt posted at posted reached the session in its place. A
// question filed after the post is the agent's answer to it, and stays.
func (s *Service) SupersedeNeedsInput(ctx context.Context, run domain.RunID, posted time.Time) error {
	superseded, err := s.cfg.Questions.SupersedeNeedsInputPostedBy(ctx, run, posted)
	if err != nil {
		return err
	}
	for _, q := range superseded {
		s.questionChanged(ctx, q)
	}
	return nil
}

// questionMail is the reply an answer writes: the cleaned head, then the
// answer as the person wrote it, then tail, which the server wrote.
// CloseQuestion picks its recipient.
func questionMail(q *store.Question, to, head, shown, tail string) *store.RunMessage {
	return &store.RunMessage{WorkspaceID: q.WorkspaceID, FromRun: q.RunID, CorrelationID: q.ID,
		Body: cleanCoordText(head, protocol.CoordMaxBodyBytes) + " " + shown + tail, IdempotencyKey: replyKey(q, to)}
}

// questionMailPrefix starts the key of every mail a question writes, so
// no mail a session sends can take one first.
const (
	questionMailPrefix     = "question:"
	questionMailKeyRefusal = `idempotency_key may not start with "question:", which keys the server's question mail`
)

func replyKey(q *store.Question, to string) string {
	return fmt.Sprintf("%s%s:%d:%s", questionMailPrefix, q.ID, q.Version, to)
}

func quoteQuestion(text string) string {
	text = cleanCoordText(text, 200)
	return fmt.Sprintf("%q", text)
}

// sweepQuestions takes the default of every open question past its
// deadline, once at start and then every QuestionSweep, so a restart
// misses none.
func (s *Service) sweepQuestions() {
	ticker := time.NewTicker(s.cfg.QuestionSweep)
	defer ticker.Stop()
	for {
		s.defaultDueQuestions(s.serveCtx)
		select {
		case <-s.serveCtx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) defaultDueQuestions(ctx context.Context) {
	for {
		due, err := s.cfg.Questions.DueQuestions(ctx, s.now(), questionSweepBatch)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("coord: read questions past their deadline; the next sweep tries again", "error", err)
			}
			return
		}
		failed := false
		for _, q := range due {
			if err = contain.Call("take a question's default", string(q.RunID), func() error { return s.takeDefault(ctx, q) }); err != nil {
				slog.Warn("coord: take a question's default; the next sweep tries again", "question", q.ID, "error", err)
				failed = true
			}
		}
		if failed || len(due) < questionSweepBatch {
			return
		}
	}
}

func (s *Service) takeDefault(ctx context.Context, q *store.Question) error {
	head := cleanNoticeText(fmt.Sprintf("Nobody answered your %s by its deadline, so your default stands: %s (%s).",
		askedPhrase(q), q.Label(q.Default), q.Default), protocol.CoordMaxBodyBytes)
	tail := pictureLines(q, q.Default)
	if len(head)+len(tail) > protocol.CoordMaxBodyBytes {
		tail = pictureReference(s.cli(ctx, q.RunID), q.ID, q.Version)
	}
	reply := &store.RunMessage{WorkspaceID: q.WorkspaceID, FromRun: q.RunID, CorrelationID: q.ID,
		IdempotencyKey: replyKey(q, protocol.QuestionDefaulted), Body: head + tail}
	closed, wrote, err := s.cfg.Questions.CloseQuestion(ctx, store.QuestionClose{ID: q.ID, To: protocol.QuestionDefaulted,
		Answer: q.Default, Kind: protocol.AnswerKindDefault, OptionID: q.Default, Version: q.Version, At: s.now(), Reply: reply})
	switch {
	case errors.Is(err, store.ErrQuestionClosed), errors.Is(err, store.ErrQuestionsOff), errors.Is(err, store.ErrQuestionChanged):
		return nil
	case err != nil:
		return err
	}
	s.questionChanged(ctx, closed)
	if wrote != nil {
		s.wakeInbox(wrote.ToRun)
	}
	return nil
}
