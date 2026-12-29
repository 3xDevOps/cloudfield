package class

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Reader reads the typed facts a classifier, the floor and the controller
// check need, at the moment of the decision.
type Reader interface {
	Run(ctx context.Context, id domain.RunID) (RunFacts, error)
	// Question returns the question's facts and the verdict stored for it.
	Question(ctx context.Context, id string) (QuestionFacts, Verdict, error)
	Permission(ctx context.Context, run domain.RunID, request string) (PermissionFacts, error)
	// CloseWarnings returns the run's close-check warning codes.
	CloseWarnings(ctx context.Context, run domain.RunID) ([]string, error)
	// Budget returns the workspace's budget state: ok, warn or exceeded.
	Budget(ctx context.Context, ws domain.WorkspaceID) (string, error)
	// RoomQuestionFrom returns who asked the room question a reply with this
	// correlation answers, "" when it answers none.
	RoomQuestionFrom(ctx context.Context, run domain.RunID, correlation string) (domain.MemberID, error)
	// WatchRelays returns the sessions a watch relays its notices to.
	WatchRelays(ctx context.Context, watch string) ([]domain.RunID, error)
}

// Budget states.
const (
	BudgetOK       = "ok"
	BudgetWarn     = "warn"
	BudgetExceeded = "exceeded"
)

// RunFacts are the facts about the session an item acts on.
type RunFacts struct {
	ID        domain.RunID
	Workspace domain.WorkspaceID
	Owner     domain.MemberID
	// Controller holds control of the session now, one in its reconnect
	// window included; "" for none.
	Controller     domain.MemberID
	AdoptionNeeded bool
	Terminal       bool
	Carry          CarryFacts
}

// target raises an action on t to Teammate when t is not member's own or
// another member controls it.
func target(t RunFacts, member domain.MemberID) Verdict {
	var v Verdict
	if t.Owner != member {
		v = v.Raise(Of(Teammate, Reason{Code: reason.TeammateSession, Detail: string(t.Owner)}))
	}
	if t.Controller != "" && t.Controller != member {
		v = v.Raise(Of(Teammate, Reason{Code: reason.TeammateControl, Detail: string(t.Controller)}))
	}
	return v
}
