package sshd

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// workspaceAsks are the questions one member answers in one workspace, by
// the session that asked them, and the sessions that ended with one open.
type workspaceAsks struct {
	byRun map[domain.RunID][]*store.Question
	ended []*domain.Run
	// listed are the sessions the list reads, for a parent's state.
	listed map[domain.RunID]*domain.Run
}

// workspaceAsks reads, with the questions setting on, the questions
// member answers in ws: in one query on idx_questions_open the open ones
// of the sessions member owns, and in one query by session the open ones
// of the listed sessions member controls and does not own, and those
// that took their default in the last AttentionDefaultedFor in the live
// sessions member owns or controls. The sessions that ended with an open
// question are read in one more query. Nothing is read per row.
func (s *Server) workspaceAsks(ctx context.Context, ws *domain.Workspace, member domain.MemberID, runs []*domain.Run) (*workspaceAsks, error) {
	svc := s.cfg.Services.Questions
	if !ws.Questions || svc == nil {
		return nil, nil
	}
	owned, err := svc.OpenQuestionsOwnedBy(ctx, ws.ID, member)
	if err != nil {
		return nil, err
	}
	a := &workspaceAsks{byRun: map[domain.RunID][]*store.Question{}, listed: map[domain.RunID]*domain.Run{}}
	var answers []domain.RunID
	for _, run := range runs {
		a.listed[run.ID] = run
		controller := s.controllerOf(run.ID)
		if !run.Status.Terminal() && (run.MemberID == member || controller == member) {
			answers = append(answers, run.ID)
		}
	}
	more, err := svc.RunQuestions(ctx, answers, time.Now().Add(-protocol.AttentionDefaultedFor))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var missing []domain.RunID
	for _, q := range slices.Concat(owned, more) {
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
	}
	return a, nil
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

// of are run's ask items for the viewer: its open questions, then in
// defaulted those that took their default while it is live. The owner
// sees them while another member controls the run, as a permission
// request, and the dashboard says the question is theirs.
func (a *workspaceAsks) of(run *domain.Run) (open, defaulted []protocol.AttentionItem) {
	if a == nil {
		return nil, nil
	}
	for _, q := range a.byRun[run.ID] {
		item := askItem(run, q, a.toParent(run))
		switch {
		case q.State == protocol.QuestionOpen:
			open = append(open, item)
		case !run.Status.Terminal():
			defaulted = append(defaulted, item)
		}
	}
	return open, defaulted
}

// replacesNeedsInput reports whether run's needs-input row is one of its
// open needs-input questions, which is listed instead.
func (a *workspaceAsks) replacesNeedsInput(run *domain.Run) bool {
	if a == nil || !strings.HasPrefix(run.Reason, needsInputPrefix) {
		return false
	}
	return slices.ContainsFunc(a.byRun[run.ID], func(q *store.Question) bool {
		return q.State == protocol.QuestionOpen && q.Source == store.QuestionFromNeedsInput
	})
}

// toParent reports whether an answer to an ended run's question reaches
// its parent: the run is an attached subsession and its parent is live.
func (a *workspaceAsks) toParent(run *domain.Run) bool {
	if !run.Status.Terminal() || !run.OutcomeHeld() {
		return false
	}
	parent, ok := a.listed[run.ParentRunID]
	return ok && !parent.Status.Terminal()
}

func askItem(run *domain.Run, q *store.Question, toParent bool) protocol.AttentionItem {
	item := protocol.AttentionItem{
		Kind: protocol.AttentionKindAsk, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
		Title: push.RunTitle(run), Harness: run.Harness, Since: since(&q.CreatedAt), Reason: askReason(run, q),
		Question: &protocol.AttentionQuestion{
			ID: q.ID, Text: q.Text, Source: q.Source, Pick: q.Pick, Reason: q.Reason, Default: q.Default,
			Urgency: q.Urgency, InPerson: q.InPerson, State: q.State, Ended: run.Status.Terminal(), ToParent: toParent,
			Deadline: since(q.Deadline),
		},
	}
	for _, o := range q.Options {
		item.Question.Options = append(item.Question.Options, protocol.AttentionOption{ID: o.ID, Label: o.Label})
	}
	if q.State == protocol.QuestionDefaulted {
		item.Since = since(q.ClosedAt)
	}
	return item
}

func askReason(run *domain.Run, q *store.Question) string {
	switch {
	case q.State == protocol.QuestionDefaulted:
		return "Went ahead on its default: " + q.Label(q.Default)
	case run.Status.Terminal():
		return "Asked you before it ended"
	case q.Source == store.QuestionFromNeedsInput:
		return "Waits on your answer"
	case q.Default != "":
		return "Asks you, and works on with its default meanwhile"
	}
	return "Asks you"
}
