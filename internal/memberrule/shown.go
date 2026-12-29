package memberrule

import (
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	if _, _, err := ParseUntil(body.Until, time.Now().UTC()); err != nil {
		return Shown{}, err
	}
	p, field := body.Predicate, "predicate"
	if p == nil {
		p, field = body.Nearest, "nearest"
	}
	if p != nil {
		if err := Validate(*p); err != nil {
			var fe *FieldError
			if errors.As(err, &fe) {
				return Shown{}, &FieldError{Field: field + "." + fe.Field, Reason: fe.Reason}
			}
			return Shown{}, err
		}
	}
	return StoredShape(body), nil
}

// StoredShape is the shape of a body ShapeOf accepted, read as stored
// without judging it again: an end that has passed since stays as written.
func StoredShape(body protocol.PresentRuleBody) Shown {
	untilAt, untilEvent, _ := parseUntil(body.Until)
	scope := Scope{Workspace: body.Scope.Workspace, WorkID: body.Scope.SessionTree, UntilAt: untilAt, UntilEvent: untilEvent}
	switch {
	case body.Predicate != nil:
		return Shown{Enforcement: Enforcement(body.Predicate), Predicate: body.Predicate, Scope: scope}
	case body.Nearest != nil:
		return Shown{Enforcement: protocol.MemberRuleJudged, Predicate: body.Nearest, Scope: scope}
	}
	return Shown{Enforcement: protocol.MemberRuleJudged}
}
