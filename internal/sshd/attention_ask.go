package sshd

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// workspaceAsks are the questions one member answers in one workspace, and
// those of their sessions that took their default, by the session that
// asked them, and the sessions not listed as current that asked them.
type workspaceAsks struct {
	byRun map[domain.RunID][]*store.Question
	ended []*domain.Run
	// listed are the sessions the list reads, for a parent's state.
	listed map[domain.RunID]*domain.Run
	// answers are the sessions whose questions are the member's to answer.
	answers map[domain.RunID]bool
}

// workspaceAsks reads, with the questions setting on, the questions
// member answers in ws, and the defaults their sessions took after since:
// in one query on idx_questions_open the open ones of the sessions member
// owns, in one query by session the open ones and the defaults of the live
// sessions member controls and does not own, and in one query on
// idx_questions_defaulted the defaulted ones of the sessions member owns. The sessions not listed
// are read in one more query. Nothing is read per row.
func (s *Server) workspaceAsks(ctx context.Context, ws *domain.Workspace, actor permissions.Actor, runs []*domain.Run, since time.Time) (*workspaceAsks, error) {
	svc := s.cfg.Services.Questions
	if !ws.Questions || svc == nil {
		return nil, nil
	}
	member := actor.ID
	owned, err := svc.OpenQuestionsOwnedBy(ctx, ws.ID, member)
	if err != nil {
		return nil, err
	}
	defaulted, err := svc.DefaultedQuestionsOwnedBy(ctx, ws.ID, member, since)
	if err != nil {
		return nil, err
	}
	a := &workspaceAsks{byRun: map[domain.RunID][]*store.Question{}, listed: map[domain.RunID]*domain.Run{}, answers: map[domain.RunID]bool{}}
	var controlled []domain.RunID
	for _, run := range runs {
		a.listed[run.ID] = run
		if a.answers[run.ID] = s.answersFor(actor, ws, run); a.answers[run.ID] && run.MemberID != member && !run.Status.Terminal() {
			controlled = append(controlled, run.ID)
		}
	}
	more, err := svc.RunQuestions(ctx, controlled, since)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var missing []domain.RunID
	for _, q := range slices.Concat(owned, more, defaulted) {
		if seen[q.ID] {
			continue
		}
		seen[q.ID] = true
		a.byRun[q.RunID] = append(a.byRun[q.RunID], q)
		if _, listed := a.listed[q.RunID]; !listed && !slices.Contains(missing, q.RunID) {
			missing = append(missing, q.RunID)
		}
	}
	if len(missing) > 0 {
		if a.ended, err = s.cfg.Store.ListRunsByID(ctx, missing); err != nil {
			return nil, err
		}
		slices.SortFunc(a.ended, func(x, y *domain.Run) int { return strings.Compare(string(x.ID), string(y.ID)) })
		for _, run := range a.ended {
			a.answers[run.ID] = s.answersFor(actor, ws, run)
		}
	}
	expired := map[string]bool{}
	for _, qs := range a.byRun {
		for _, q := range qs {
			if !slices.ContainsFunc(q.Options, func(o store.QuestionOption) bool { return len(o.Pictures) > 0 }) {
				continue
			}
			if err = s.markExpiredPictures(ctx, q, q.Options, expired); err != nil {
				return nil, err
			}
			if err = s.assistantPictures(ctx, q, q.Options); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

// answersFor reports whether actor is run's question recipient as
// question.answer admits it (admitRecipient): the member in control of run
// while one is, else its owner, with Steer on it.
func (s *Server) answersFor(actor permissions.Actor, ws *domain.Workspace, run *domain.Run) bool {
	return recipientIs(actor, ws, run, s.controllerOf(run.ID))
}

// recipientIs reports whether actor answers run's questions while
// controller, "" for none, controls it.
func recipientIs(actor permissions.Actor, ws *domain.Workspace, run *domain.Run, controller domain.MemberID) bool {
	return cmp.Or(controller, run.MemberID) == actor.ID &&
		permissions.Check(permissions.Steer, actor, runTargetOf(run, ws)) == nil
}

func (s *Server) controllerOf(run domain.RunID) domain.MemberID {
	if s.cfg.Control == nil {
		return ""
	}
	holder, ok := s.cfg.Control.Status(string(run))
	if !ok {
		return ""
	}
	return holder.MemberID
}

// of are run's ask items for a viewer who answers its questions: the open
// ones, a needs-input one while run waits on it or after it ended, and in
// defaulted those that took their default, live or ended. Each says
// whether question.answer would admit the viewer's answer now.
func (a *workspaceAsks) of(run *domain.Run) (open, defaulted []protocol.AttentionItem) {
	if a == nil {
		return nil, nil
	}
	ended := run.Status.Terminal()
	for _, q := range a.byRun[run.ID] {
		switch {
		case !a.answers[run.ID]:
		case q.State == protocol.QuestionDefaulted:
			defaulted = append(defaulted, askItem(run, q, false, !ended))
		case q.Source == store.QuestionFromNeedsInput && !ended && !waitsOnInput(run):
		default:
			toParent := a.toParent(run, q)
			open = append(open, askItem(run, q, toParent, !ended || toParent))
		}
	}
	return open, defaulted
}

func waitsOnInput(run *domain.Run) bool {
	return !run.Status.Terminal() && !run.Activity.ShowsSummary() && strings.HasPrefix(run.Reason, needsInputPrefix)
}

// replacesNeedsInput reports whether run's needs-input row is one of its
// open needs-input questions, which is listed instead to its recipient
// alone.
func (a *workspaceAsks) replacesNeedsInput(run *domain.Run) bool {
	if a == nil || !waitsOnInput(run) {
		return false
	}
	return slices.ContainsFunc(a.byRun[run.ID], func(q *store.Question) bool {
		return q.State == protocol.QuestionOpen && q.Source == store.QuestionFromNeedsInput
	})
}

// toParent reports whether an answer to q of an ended run reaches its
// parent: q's answer is mail (not a needs-input prompt), the run is an
// attached subsession and its parent is live.
func (a *workspaceAsks) toParent(run *domain.Run, q *store.Question) bool {
	if q.Source == store.QuestionFromNeedsInput || !run.Status.Terminal() || !run.OutcomeHeld() {
		return false
	}
	parent, ok := a.listed[run.ParentRunID]
	return ok && !parent.Status.Terminal()
}

func askItem(run *domain.Run, q *store.Question, toParent, answers bool) protocol.AttentionItem {
	item := protocol.AttentionItem{
		Kind: protocol.AttentionKindAsk, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
		Title: push.RunTitle(run), Harness: run.Harness, Since: since(&q.CreatedAt), Reason: askReason(run, q),
		Question: &protocol.AttentionQuestion{
			ID: q.ID, Version: q.Version, Text: q.Text, Source: q.Source, Pick: q.Pick, Reason: q.Reason, Default: q.Default,
			Urgency: q.Urgency, InPerson: q.InPerson, State: q.State, Ended: run.Status.Terminal(), ToParent: toParent, Answers: answers,
			Deadline: since(q.Deadline),
		},
	}
	if q.GroupID != "" {
		item.Question.Group = &protocol.QuestionGroup{ID: q.GroupID, Name: q.GroupName}
	}
	item.Question.Options = attentionOptions(q.Options)
	if p := q.PicturesRequested; p != nil && p.Version == q.Version {
		item.Question.PicturesRequested = &protocol.QuestionPicturesRequested{At: p.At.UTC().Format(time.RFC3339), ByName: p.ByName}
	}
	if q.State == protocol.QuestionDefaulted {
		item.Since = since(q.ClosedAt)
	}
	return item
}

// wentAhead starts the reason of a question that took its default, before
// the default's label.
const wentAhead = "Went ahead on its default: "

func askReason(run *domain.Run, q *store.Question) string {
	switch {
	case q.State == protocol.QuestionDefaulted:
		return wentAhead + q.Label(q.Default)
	case run.Status.Terminal():
		return "Asked you before it ended"
	case q.Source == store.QuestionFromNeedsInput:
		return "Waits on your answer"
	case q.Default != "":
		return "Asks you, and works on with its default meanwhile"
	}
	return "Asks you"
}

func attentionOptions(options []store.QuestionOption) []protocol.CoordQuestionOption {
	var out []protocol.CoordQuestionOption
	for _, o := range options {
		out = append(out, protocol.CoordQuestionOption{ID: o.ID, Label: o.Label, Pictures: o.Pictures})
	}
	return out
}
