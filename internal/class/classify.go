package class

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Classifier returns what one call raises its method's class to, from facts
// read now. It cannot lower: OfMethod takes the union.
type Classifier func(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error)

// Row is one method's class.
type Row struct {
	Class      Class
	Restricted bool
	// Classify is nil for a method whose class never depends on its call.
	Classify Classifier
}

// OfMethod is the verdict of one call of method, whose row is nil when it
// has none. A missing row, an unset class or a classifier that cannot read
// its facts gives Authority, with the real error as the reason.
func OfMethod(ctx context.Context, r Reader, member domain.MemberID, method string, row *Row, params json.RawMessage) Verdict {
	if row == nil {
		return Of(Authority, Reason{Code: reason.NoRow, Detail: method})
	}
	v := Of(row.Class, Reason{Code: reason.Method, Detail: method})
	v.Restricted = row.Restricted
	if row.Classify == nil {
		return v
	}
	raised, err := row.Classify(ctx, r, member, params)
	if err != nil {
		return v.Raise(Of(Authority, Reason{Code: reason.FactsUnreadable, Detail: err.Error()}))
	}
	return v.Raise(raised)
}

type runParams struct {
	RunID domain.RunID `json:"run_id"`
}

func decode(params json.RawMessage, into any) error {
	if err := json.Unmarshal(params, into); err != nil {
		return fmt.Errorf("class: params: %w", err)
	}
	return nil
}

func runOf(ctx context.Context, r Reader, params json.RawMessage) (RunFacts, error) {
	var p runParams
	if err := decode(params, &p); err != nil {
		return RunFacts{}, err
	}
	return r.Run(ctx, p.RunID)
}

// OnTarget raises a call on another member's session, or one another member
// controls, to Teammate.
func OnTarget(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	t, err := runOf(ctx, r, params)
	if err != nil {
		return Verdict{}, err
	}
	return target(t, member), nil
}

func budget(ctx context.Context, r Reader, ws domain.WorkspaceID) (Verdict, error) {
	state, err := r.Budget(ctx, ws)
	if err != nil {
		return Verdict{}, err
	}
	if state == BudgetExceeded {
		return Of(Spend, Reason{Code: reason.BudgetExceeded, Detail: string(ws)}), nil
	}
	return Verdict{}, nil
}

// Launch raises a launch in a workspace over its budget to Spend.
func Launch(ctx context.Context, r Reader, _ domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		WorkspaceID domain.WorkspaceID `json:"workspace_id"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	return budget(ctx, r, p.WorkspaceID)
}

// Relaunch is Launch in the session's workspace, and OnTarget.
func Relaunch(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	t, err := runOf(ctx, r, params)
	if err != nil {
		return Verdict{}, err
	}
	v, err := budget(ctx, r, t.Workspace)
	if err != nil {
		return Verdict{}, err
	}
	return v.Raise(target(t, member)), nil
}

// RoomPost is OnTarget, and Teammate for a reply to another member's room
// question: it speaks for the person to a teammate.
func RoomPost(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		RunID         domain.RunID `json:"run_id"`
		CorrelationID string       `json:"correlation_id"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	t, err := r.Run(ctx, p.RunID)
	if err != nil {
		return Verdict{}, err
	}
	v := target(t, member)
	if p.CorrelationID == "" {
		return v, nil
	}
	from, err := r.RoomQuestionFrom(ctx, p.RunID, p.CorrelationID)
	if err != nil {
		return Verdict{}, err
	}
	if from != "" && from != member {
		v = v.Raise(Of(Teammate, Reason{Code: reason.TeammateQuestion, Detail: string(from)}))
	}
	return v, nil
}

// ModeSwitch raises every switch of a session's mode to Authority: no typed
// fact says which modes keep permission prompts.
func ModeSwitch(context.Context, Reader, domain.MemberID, json.RawMessage) (Verdict, error) {
	return Of(Authority, Reason{Code: reason.ElevatedPermission}), nil
}

// Close raises to Irreversible once per close-check warning, and OnTarget.
func Close(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	t, err := runOf(ctx, r, params)
	if err != nil {
		return Verdict{}, err
	}
	warnings, err := r.CloseWarnings(ctx, t.ID)
	if err != nil {
		return Verdict{}, err
	}
	var v Verdict
	for _, w := range warnings {
		v = v.Raise(Of(Irreversible, Reason{Code: reason.CloseWarning, Detail: w}))
	}
	return v.Raise(target(t, member)), nil
}

// Watch raises a watch that relays to another member's session, or one
// another member controls, to Teammate.
func Watch(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		RelayTo []domain.RunID `json:"relay_to"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	var v Verdict
	for _, id := range p.RelayTo {
		t, err := r.Run(ctx, id)
		if err != nil {
			return Verdict{}, err
		}
		v = v.Raise(target(t, member))
	}
	return v, nil
}

// Answer is the question's stored verdict raised by facts about its
// session read now.
func Answer(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		QuestionID string `json:"question_id"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	q, stored, err := r.Question(ctx, p.QuestionID)
	if err != nil {
		return Verdict{}, err
	}
	t, err := r.Run(ctx, q.Run)
	if err != nil {
		return Verdict{}, err
	}
	return QuestionClass(stored, t, member, Reading{}), nil
}

// Respond is PermissionClass of the chosen option; a reply that sets a
// standing policy is person-only.
func Respond(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		RunID     domain.RunID `json:"run_id"`
		RequestID string       `json:"request_id"`
		OptionID  string       `json:"option_id"`
		Always    string       `json:"always"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	pf, err := r.Permission(ctx, p.RunID, p.RequestID)
	if err != nil {
		return Verdict{}, err
	}
	v := PermissionClass(pf, member, p.OptionID, Reading{})
	if p.Always != "" {
		v = v.Raise(only(Authority, Reason{Code: reason.LastingPermission, Detail: p.Always}))
	}
	return v, nil
}
