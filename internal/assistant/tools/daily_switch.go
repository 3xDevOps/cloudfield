package tools

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// dailyMethods are the methods of accessTiers the socket serves only while
// the server's assistant-actions option is on as well. Each is confirmed.
var dailyMethods = map[string]bool{}

// DailyMethodForTest adds method to accessTiers as a confirmed method
// behind assistant-actions, with its shape, until restore. With facts, its
// card shows its params as one line and is made on what facts reads.
func DailyMethodForTest(method string, shape secretscreen.Shape, facts func(context.Context) ([]protocol.DailyFact, error)) (restore func()) {
	undo := AccessMethodForTest(method, true, shape)
	dailyMethods[method] = true
	if facts != nil {
		dailyFacts[method] = func(_ *Server, ctx context.Context, _ json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
			read, err := facts(ctx)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
			}
			return read, nil
		}
		actSummaries[method] = func(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
			return s.dailyCard(ctx, req, c, protocol.DailyCard{Title: "Run the test action", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"},
				Lines: []protocol.DailyLine{{Label: "Params", Value: string(req.Params)}}})
		}
	}
	return func() {
		delete(dailyMethods, method)
		delete(dailyFacts, method)
		delete(actSummaries, method)
		undo()
	}
}
