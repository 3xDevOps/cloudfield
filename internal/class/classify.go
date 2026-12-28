package class

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Classifier returns what one call raises its method's class to, from facts
// read now. It cannot lower: OfMethod takes the union. On a read error it
// returns, with the error, every raise it knew before the failed read.
type Classifier func(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error)

// Row is one method's class.
type Row struct {
	Class      Class
	Restricted bool
	// Classify is nil for a method whose class never depends on its call.
	Classify Classifier
}

// OfMethod is the verdict of one call of method, whose row is nil when it
// has none, raised by the Assistant's reading. A missing row, an unset class
// or a classifier that cannot read its facts gives Authority, with the real
// error as the reason.
func OfMethod(ctx context.Context, r Reader, member domain.MemberID, method string, row *Row, params json.RawMessage, reading Reading) Verdict {
	v := bring(reading)
	if row == nil {
		return Of(Authority, Reason{Code: reason.NoRow, Detail: method}).Raise(v)
	}
	v = Of(row.Class, Reason{Code: reason.Method, Detail: method}).Raise(v)
	v.Restricted = row.Restricted
	if row.Classify == nil {
		return v
	}
	raised, err := row.Classify(ctx, r, member, params)
	v = v.Raise(raised)
	if err != nil {
		v = v.Raise(Of(Authority, Reason{Code: reason.FactsUnreadable, Detail: err.Error()}))
	}
	return v
}

func decode(params json.RawMessage, into any) error {
	if err := json.Unmarshal(params, into); err != nil {
		return fmt.Errorf("class: params: %w", err)
	}
	return nil
}

func runOf(ctx context.Context, r Reader, params json.RawMessage) (RunFacts, error) {
	var p struct {
		RunID domain.RunID `json:"run_id"`
	}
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

// budget raises a launch in a workspace over its budget to Spend. Only ok
// and warn leave it as it is.
func budget(ctx context.Context, r Reader, ws domain.WorkspaceID) (Verdict, error) {
	state, err := r.Budget(ctx, ws)
	if err != nil {
		return Verdict{}, err
	}
	switch state {
	case BudgetOK, BudgetWarn:
		return Verdict{}, nil
	case BudgetExceeded:
		return Of(Spend, Reason{Code: reason.BudgetExceeded, Detail: string(ws)}), nil
	}
	return Verdict{}, fmt.Errorf("workspace %s has budget state %q", ws, state)
}

// Launch raises a launch in any workspace over its budget to Spend, and a
// launch that allows its agent everything without asking is person-only.
func Launch(ctx context.Context, r Reader, _ domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		WorkspaceID       domain.WorkspaceID   `json:"workspace_id"`
		ExtraWorkspaceIDs []domain.WorkspaceID `json:"extra_workspace_ids"`
		PermissionPrompts string               `json:"permission_prompts"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	var v Verdict
	if p.PermissionPrompts == string(domain.PermissionPromptsAllow) {
		v = only(Authority, Reason{Code: reason.LastingPermission, Detail: p.PermissionPrompts})
	}
	for _, ws := range append([]domain.WorkspaceID{p.WorkspaceID}, p.ExtraWorkspaceIDs...) {
		raised, err := budget(ctx, r, ws)
		v = v.Raise(raised)
		if err != nil {
			return v, err
		}
	}
	return v, nil
}

// Relaunch is the budget check in the session's workspace, and OnTarget.
func Relaunch(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	t, err := runOf(ctx, r, params)
	if err != nil {
		return Verdict{}, err
	}
	v := target(t, member)
	raised, err := budget(ctx, r, t.Workspace)
	return v.Raise(raised), err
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
		return v, err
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
	v := target(t, member)
	warnings, err := r.CloseWarnings(ctx, t.ID)
	if err != nil {
		return v, err
	}
	for _, w := range warnings {
		v = v.Raise(Of(Irreversible, Reason{Code: reason.CloseWarning, Detail: w}))
	}
	return v, nil
}

func relays(ctx context.Context, r Reader, member domain.MemberID, runs []domain.RunID) (Verdict, error) {
	var v Verdict
	for _, id := range runs {
		t, err := r.Run(ctx, id)
		if err != nil {
			return v, err
		}
		v = v.Raise(target(t, member))
	}
	return v, nil
}

// WatchCreate raises a watch that relays to another member's session, or one
// another member controls, to Teammate.
func WatchCreate(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		RelayTo []domain.RunID `json:"relay_to"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	return relays(ctx, r, member, p.RelayTo)
}

// WatchUpdate is WatchCreate over the relays the watch has after the update:
// those named, or, when relay_to is left out, those it keeps. Only pausing
// it relays to nobody.
func WatchUpdate(ctx context.Context, r Reader, member domain.MemberID, params json.RawMessage) (Verdict, error) {
	var p struct {
		WatchID string          `json:"watch_id"`
		Paused  *bool           `json:"paused"`
		RelayTo *[]domain.RunID `json:"relay_to"`
	}
	if err := decode(params, &p); err != nil {
		return Verdict{}, err
	}
	if p.Paused != nil && *p.Paused {
		return Verdict{}, nil
	}
	if p.RelayTo != nil {
		return relays(ctx, r, member, *p.RelayTo)
	}
	kept, err := r.WatchRelays(ctx, p.WatchID)
	if err != nil {
		return Verdict{}, err
	}
	return relays(ctx, r, member, kept)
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
		return stored, err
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
	var standing Verdict
	if p.Always != "" {
		standing = only(Authority, Reason{Code: reason.LastingPermission, Detail: p.Always})
	}
	pf, err := r.Permission(ctx, p.RunID, p.RequestID)
	if err != nil {
		return requestMarks(p.RequestID).Raise(standing), err
	}
	return PermissionClass(pf, member, p.OptionID, Reading{}).Raise(standing), nil
}
