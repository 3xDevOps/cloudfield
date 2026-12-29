package tools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// factReader reads the facts the card of a call with params is made on, the
// same way each time it is asked.
type factReader func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error)

// dailyFacts is the fact reader of each method of dailyMethods.
var dailyFacts = map[string]factReader{}

// Rechecks reports whether the facts of card c are read again before its
// call runs: c is a daily card of a method that declares its facts.
func Rechecks(c protocol.AssistantConfirmation) bool {
	_, ok := dailyFacts[c.Method]
	return ok && c.Daily != nil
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
		c.Summary += " · " + card.Target.Label
	}
	return nil
}

// Recheck reads the facts of approved card c again and refuses its call,
// naming the first fact that changed since the card was made; a read
// refused in the server's fixed words refuses it in those.
func (s *Server) Recheck(ctx context.Context, c protocol.AssistantConfirmation) *protocol.Error {
	if !Rechecks(c) {
		return nil
	}
	was := c.Daily.Facts
	now, rpcErr := dailyFacts[c.Method](s, ctx, c.Params)
	if rpcErr != nil {
		if rpcErr.Reason() == protocol.ErrorReasonDailyRefusal {
			return rpcErr
		}
		labels := make([]string, len(was))
		for i, f := range was {
			labels[i] = f.Label
		}
		return &protocol.Error{Code: rpcErr.Code, Message: fmt.Sprintf("Nothing was run: %s could not be read again: %s", cmp.Or(strings.Join(labels, ", "), "the card's facts"), rpcErr.Message)}
	}
	changed := func(label, old, current string) *protocol.Error {
		msg := FactChangedMessage(label, old, current)
		if c.Method == protocol.MethodDailyDrive {
			// A drive card's facts are read from a session's terminal or
			// browser, whose values the Assistant is not told.
			msg = fmt.Sprintf("Nothing was run: %s changed after the card was made.", label)
		}
		return &protocol.Error{Code: protocol.CodeConflict, Data: factChanged, Message: msg}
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

// FactChangedMessage refuses a call whose fact label changed from old to
// current. It names the fact and shows its values only when neither is a
// digest nor shaped like a secret.
func FactChangedMessage(label, old, current string) string {
	msg := fmt.Sprintf("Nothing was run: %s changed after the card was made.", label)
	if !hidden(old) && !hidden(current) {
		msg += fmt.Sprintf(" It was %s; it is now %s.", old, current)
	}
	return msg
}

var digestRun = regexp.MustCompile(`[0-9a-fA-F]{32,}`)

func hidden(value string) bool {
	return digestRun.MatchString(value) || secretscreen.Shaped(value)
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

// cardCannotShow is method's one answer to a daily card holding text
// shaped like a secret, whichever text it is.
func cardCannotShow(method string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: method +
		": the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself."}
}

// dailyShowable reports whether nothing c's daily card, summary, reason,
// task or owner shows is shaped like a secret.
func dailyShowable(c *protocol.AssistantConfirmation) bool {
	d := c.Daily
	texts := []string{c.Summary, c.Reason, c.Task, c.OtherOwner, d.Title, d.Target.ID, d.Target.Label, d.Confirm, d.Keep, d.Lost, d.Warning}
	for _, l := range d.Lines {
		texts = append(texts, l.Label, l.Value)
	}
	for _, f := range d.Facts {
		texts = append(texts, f.Label, f.Value)
	}
	if d.Body != nil {
		texts = append(texts, d.Body.Label, d.Body.Text)
		for _, row := range d.Body.Rows {
			texts = append(texts, row...)
		}
	}
	return !slices.ContainsFunc(texts, secretscreen.Shaped)
}

// FactChanged reports whether err is Recheck's refusal of a card whose fact
// changed, which a new card made now could run.
func FactChanged(err *protocol.Error) bool {
	return err != nil && string(err.Data) == string(factChanged)
}

// cardDigest is the SHA-256 of text as a card shows and compares it: 32
// hex digits, under the secret screen's 48-character run.
func cardDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

// cardCommit is a commit id as a card shows it: a SHA-1 id whole, a
// SHA-256 id as its first 40 hex digits, under the secret screen's
// 48-character run. What runs compares the whole id from its params.
func cardCommit(sha string) string {
	return sha[:min(len(sha), 40)]
}
