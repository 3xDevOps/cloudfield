package memberrule

import (
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Shown is what a rule chip's sentence is written from: the predicate,
// or for a judged rule its nearest enforced rule, and the scope.
type Shown struct {
	Enforcement string
	Predicate   *protocol.MemberRulePredicate
	Scope       Scope
}

// ShapeOf validates body's predicate or nearest, scope and end.
func ShapeOf(body protocol.PresentRuleBody) (Shown, error) {
	if body.Predicate != nil && body.Nearest != nil {
		return Shown{}, &FieldError{Field: "nearest", Reason: "is only offered when predicate is absent"}
	}
	if body.Scope.SessionTree != "" && body.Scope.Workspace == "" {
		return Shown{}, &FieldError{Field: "scope.session_tree", Reason: "needs scope.workspace"}
	}
	untilAt, untilEvent, err := ParseUntil(body.Until, time.Now().UTC())
	if err != nil {
		return Shown{}, err
	}
	scope := Scope{Workspace: body.Scope.Workspace, WorkID: body.Scope.SessionTree, UntilAt: untilAt, UntilEvent: untilEvent}
	p, field := body.Predicate, "predicate"
	if p == nil {
		p, field = body.Nearest, "nearest"
	}
	if p == nil {
		return Shown{Enforcement: protocol.MemberRuleJudged}, nil
	}
	if err = Validate(*p); err != nil {
		var fe *FieldError
		if errors.As(err, &fe) {
			return Shown{}, &FieldError{Field: field + "." + fe.Field, Reason: fe.Reason}
		}
		return Shown{}, err
	}
	if body.Predicate == nil {
		return Shown{Enforcement: protocol.MemberRuleJudged, Predicate: p, Scope: scope}, nil
	}
	return Shown{Enforcement: Enforcement(p), Predicate: p, Scope: scope}, nil
}
