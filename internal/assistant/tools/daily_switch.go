package tools

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// dailyMethods are the methods of accessTiers the socket serves only while
// the server's assistant-actions option is on as well. Each is confirmed.
var dailyMethods = map[string]bool{}

// dailyAddition is an addition behind assistant-actions to a method of
// tiers: used names the field a call of it uses, empty for none, and shape
// screens such a call as a method of accessTiers is screened. An addition
// that is a way of running the method rather than a field has always set:
// every call is screened while both options are on, and none is refused
// while they are not. With grantable, a call by a member who uses grants,
// which a grant may pass as it does without the option, has its params
// screened but its turn left to that grant.
type dailyAddition struct {
	used      func(params json.RawMessage) string
	shape     secretscreen.Shape
	always    bool
	grantable bool
}

// dailyAdditions are the additions to methods of tiers, filled from init in
// each daily file.
var dailyAdditions = map[string]dailyAddition{}

func (s *Server) dailyAdditionUsed(method string, params json.RawMessage) (dailyAddition, bool) {
	a, ok := dailyAdditions[method]
	return a, ok && (a.always && s.Access && s.Actions || a.used(params) != "")
}

// admits reports whether a call using addition a needs a turn that admits
// reads.
func (s *Server) admits(ctx context.Context, a dailyAddition) (bool, *protocol.Error) {
	if !a.grantable || s.Delegates == nil {
		return true, nil
	}
	engaged, err := s.Delegates(ctx)
	if err != nil {
		return false, &protocol.Error{Code: protocol.CodeInternal, Message: "read whether you use grants: " + err.Error()}
	}
	return !engaged, nil
}

// dailyAdditionOff refuses a call that uses an addition behind
// assistant-actions unless both options are on.
func (s *Server) dailyAdditionOff(method string, params json.RawMessage) *protocol.Error {
	a, ok := dailyAdditions[method]
	if !ok || s.Access && s.Actions {
		return nil
	}
	if field := a.used(params); field != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + field + " needs the server option assistant-actions, which is off"}
	}
	return nil
}

// dailyDraws change the card of a method DailyMethodForTest registers.
var dailyDraws = map[string]func(*protocol.DailyCard){}

// DailyDrawForTest has draw change each card of method, which
// DailyMethodForTest registers with its facts, until restore. Call it
// before the method's first call.
func DailyDrawForTest(method string, draw func(*protocol.DailyCard)) (restore func()) {
	dailyDraws[method] = draw
	return func() { delete(dailyDraws, method) }
}

// DailyMethodForTest adds method to accessTiers as a confirmed method
// behind assistant-actions, with its shape, until restore. With facts, its
// card acts on session run-1, shows its params as one line and is made on
// what facts reads.
func DailyMethodForTest(method string, shape secretscreen.Shape, facts func(context.Context) ([]protocol.DailyFact, error)) (restore func()) {
	undo := AccessMethodForTest(method, true, shape)
	dailyMethods[method] = true
	if facts != nil {
		dailyFacts[method] = func(_ *Server, ctx context.Context, _ json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
			read, err := facts(ctx)
			if rpcErr := (*protocol.Error)(nil); errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
			}
			return read, nil
		}
		actSummaries[method] = func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
			run, rpcErr := s.ownedRun(ctx, "run-1", c)
			if rpcErr != nil {
				return rpcErr
			}
			card := protocol.DailyCard{Title: "Run the test action", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: runLabel(run)},
				Lines: []protocol.DailyLine{{Label: "Params", Value: string(req.Params)}}}
			if draw := dailyDraws[method]; draw != nil {
				draw(&card)
			}
			return s.dailyCard(ctx, req, c, card)
		}
	}
	return func() {
		delete(dailyMethods, method)
		delete(dailyFacts, method)
		delete(actSummaries, method)
		undo()
	}
}
