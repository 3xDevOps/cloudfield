package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// factReader reads the facts the card of a call with params is made on, the
// same way each time it is asked.
type factReader func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error)

// dailyFacts is the fact reader of each method of dailyMethods.
var dailyFacts = map[string]factReader{}

// Rechecks reports whether the facts of method's card are read again
// before its call runs.
func Rechecks(method string) bool {
	_, ok := dailyFacts[method]
	return ok
}

// dailyCard sets c's card to card, with the facts the method's reader
// reads now, and its summary to the card's title and target. A card over a
// limit is refused whole.
func (s *Server) dailyCard(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation, card protocol.DailyCard) *protocol.Error {
	read, ok := dailyFacts[req.Method]
	if !ok {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": no facts are declared for its card"}
	}
	facts, rpcErr := read(s, ctx, req.Params)
	if rpcErr != nil {
		return rpcErr
	}
	card.Facts = facts
	if rpcErr = protocol.ValidateDailyCard(req.Method, &card); rpcErr != nil {
		return rpcErr
	}
	c.Daily, c.Summary = &card, card.Title
	if card.Target.Label != "" {
		c.Summary += ": " + card.Target.Label
	}
	return nil
}

// Recheck reads the facts of approved card c again and refuses its call,
// naming the first fact that changed since the card was made.
func (s *Server) Recheck(ctx context.Context, c protocol.AssistantConfirmation) *protocol.Error {
	read, ok := dailyFacts[c.Method]
	if !ok {
		return nil
	}
	var was []protocol.DailyFact
	if c.Daily != nil {
		was = c.Daily.Facts
	}
	now, rpcErr := read(s, ctx, c.Params)
	if rpcErr != nil {
		labels := make([]string, len(was))
		for i, f := range was {
			labels[i] = f.Label
		}
		return &protocol.Error{Code: rpcErr.Code, Message: fmt.Sprintf("Nothing was run: %s could not be read again: %s", cmp.Or(strings.Join(labels, ", "), "the card's facts"), rpcErr.Message)}
	}
	changed := func(label, old, current string) *protocol.Error {
		return &protocol.Error{Code: protocol.CodeConflict, Data: factChanged, Message: fmt.Sprintf(
			"Nothing was run: %s changed after the card was made. It was %s; it is now %s.", label, old, current)}
	}
	for _, f := range was {
		current := factValue(now, f.Name)
		if current == nil {
			return changed(f.Label, f.Value, "not set")
		}
		if *current != f.Value {
			return changed(f.Label, f.Value, *current)
		}
	}
	for _, f := range now {
		if factValue(was, f.Name) == nil {
			return changed(f.Label, "not set", f.Value)
		}
	}
	return nil
}

func factValue(facts []protocol.DailyFact, name string) *string {
	for i := range facts {
		if facts[i].Name == name {
			return &facts[i].Value
		}
	}
	return nil
}

var factChanged = json.RawMessage(`{"reason":"fact_changed"}`)

// FactChanged reports whether err is Recheck's refusal of a card whose fact
// changed, which a new card made now could run.
func FactChanged(err *protocol.Error) bool {
	return err != nil && string(err.Data) == string(factChanged)
}
