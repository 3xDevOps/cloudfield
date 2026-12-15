package grant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Door is how a call reached the Assistant's tools.
type Door string

const (
	DoorPerson    Door = "person"
	DoorConnector Door = "connector"
	DoorWake      Door = "wake"
)

// Recorded: a wake turn's answer to the member's own open item is kept as
// the Assistant's pick; it answers nothing and raises no card.
const Recorded Kind = Refuse + 1

// RequestPermission is the kind of a session's permission request.
const RequestPermission = "permission"

// PendingRequest is a session's input request as the door reads it.
type PendingRequest struct {
	Open    bool
	State   string
	Kind    string
	Options []string
}

// WakeReader reads what the wake door needs beyond grants.
type WakeReader interface {
	// WakeRunning reports whether the member's wake is starting or running.
	WakeRunning(ctx context.Context, member domain.MemberID, wake string) (bool, error)
	// AssistantStopped returns why the member's Assistant does nothing
	// now, off or held, or "" when it may act.
	AssistantStopped(ctx context.Context, member domain.MemberID) (string, error)
	// PendingRequest returns run's input request; ErrNotFound when there
	// is none.
	PendingRequest(ctx context.Context, run domain.RunID, request string) (*PendingRequest, error)
}

// WakeCall is one call a wake turn made.
type WakeCall struct {
	Door   Door
	Wake   string
	Member domain.MemberID
	Method string
	Params json.RawMessage
}

// WakeDoor decides calls made in wake turns.
type WakeDoor struct {
	Store Store
	Wakes WakeReader
	// On is the server's assistant-wake option.
	On  bool
	Now func() time.Time
}

// wakeReversible are the methods that run without a card; a wake turn
// is offered none of them.
var wakeReversible = []string{protocol.MethodRunPause, protocol.MethodRunResume, protocol.MethodWatchCreate, protocol.MethodWatchUpdate,
	protocol.MethodAssistantRemember}

const wakeEnded = "the wake turn that asked for it has ended"

// Decide decides a call made in a wake turn. No grant, approval rule or
// auto-approval passes it: an answer to the member's own open item is
// Recorded, any other call a card could pass is Parked, and everything
// else is Refused. A Reason is the text after "<method> was not run: ".
func (w *WakeDoor) Decide(ctx context.Context, c WakeCall) (Decision, error) {
	m := c.Method
	if c.Door != DoorWake {
		return refuse("calls through door " + string(c.Door) + " are never decided alone"), nil
	}
	if !w.On {
		return refuse(wakeEnded), nil
	}
	running, err := w.Wakes.WakeRunning(ctx, c.Member, c.Wake)
	if err != nil {
		return readFailed(err)
	}
	if !running {
		return refuse(wakeEnded), nil
	}
	_, inTable := capabilities[m]
	switch {
	case slices.Contains(restricted, m):
		return refuse(m + " is never done from a wake turn"), nil
	case slices.Contains(ungranted, m) || !inTable:
		return refuse(m + " has no rule for wake turns"), nil
	case slices.Contains(wakeReversible, m):
		return refuse("a wake turn changes nothing without a card, and " + m + " has none"), nil
	}
	d := &Decider{Store: w.Store}
	run, _, err := d.target(ctx, c.Params)
	if errors.Is(err, store.ErrNotFound) {
		return refuse(notYours(c.Params)), nil
	}
	if err != nil {
		return readFailed(err)
	}
	if run != nil && (run.MemberID != c.Member || run.AdoptionNeeded) {
		return refuse("session " + string(run.ID) + " is not your own"), nil
	}
	stopped, err := w.Wakes.AssistantStopped(ctx, c.Member)
	if err != nil {
		return readFailed(err)
	}
	if stopped != "" {
		return refuse(stopped), nil
	}
	pause, err := w.Store.GetPause(ctx, c.Member)
	if err != nil {
		return readFailed(err)
	}
	if pause != nil {
		return refuse(paused(pause).Reason), nil
	}
	var workspaces []domain.WorkspaceID
	if run != nil {
		workspaces = append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...)
	} else if workspaces, err = d.workspaces(ctx, Call{Member: c.Member, Method: m, Params: c.Params}); err != nil {
		return readFailed(err)
	}
	for _, ws := range workspaces {
		a, err := w.Store.DelegateAuthority(ctx, c.Member, ws)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return readFailed(err)
		}
		if a.Grant != nil && a.Grant.Revoked {
			return refuse("your grant in workspace " + string(ws) + " is revoked"), nil
		}
	}
	switch m {
	case protocol.MethodQuestionAnswer:
		return w.answerQuestion(ctx, c)
	case protocol.MethodRunInputRespond:
		return w.answerRequest(ctx, c)
	}
	return Decision{Kind: Park, Reason: "a wake turn's call waits on a card"}, nil
}

func (w *WakeDoor) answerQuestion(ctx context.Context, c WakeCall) (Decision, error) {
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](c.Params)
	if err != nil || p.QuestionID == "" {
		return refuse("the call names no question"), nil
	}
	item := "question:" + p.QuestionID
	q, err := w.Store.QuestionByID(ctx, p.QuestionID)
	if errors.Is(err, store.ErrNotFound) {
		return refuse(notYours(c.Params)), nil
	}
	if err != nil {
		return readFailed(err)
	}
	switch {
	case q.OwnerMemberID != c.Member:
		return refuse("session " + string(q.RunID) + " is not your own"), nil
	case q.State != protocol.QuestionOpen:
		return refuse(item + " is " + q.State + "; nothing to prepare"), nil
	case p.OptionID == "" || !slices.ContainsFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == p.OptionID }):
		return refuse(notAnOption(p.OptionID, item)), nil
	}
	return Decision{Kind: Recorded, NeedKey: domain.QuestionNeed(q.ID)}, nil
}

func (w *WakeDoor) answerRequest(ctx context.Context, c WakeCall) (Decision, error) {
	p, err := protocol.DecodeParams[protocol.RunInputRespondParams](c.Params)
	if err != nil || p.RunID == "" || p.RequestID == "" {
		return refuse("the call names no request"), nil
	}
	item := "permission:" + p.RunID + ":" + p.RequestID
	r, err := w.Wakes.PendingRequest(ctx, domain.RunID(p.RunID), p.RequestID)
	if errors.Is(err, store.ErrNotFound) {
		return refuse(notAnOption(p.OptionID, item)), nil
	}
	if err != nil {
		return readFailed(err)
	}
	switch {
	case !r.Open:
		return refuse(item + " is " + r.State + "; nothing to prepare"), nil
	case r.Kind != RequestPermission || p.OptionID == "" || !slices.Contains(r.Options, p.OptionID):
		return refuse(notAnOption(p.OptionID, item)), nil
	}
	return Decision{Kind: Recorded, NeedKey: domain.InputNeed(domain.RunID(p.RunID), p.RequestID)}, nil
}

func notAnOption(option, item string) string {
	if option == "" {
		option = "an answer with no option"
	}
	return option + " is not an option of " + item + " now"
}

func notYours(params json.RawMessage) string {
	var p struct {
		RunID      string `json:"run_id"`
		QuestionID string `json:"question_id"`
	}
	_ = json.Unmarshal(params, &p)
	if p.RunID != "" {
		return "session " + p.RunID + " is not your own"
	}
	return "question " + p.QuestionID + " is not your own"
}

func readFailed(err error) (Decision, error) {
	return refuse(err.Error()), fmt.Errorf("grant: wake door: %w", err)
}
