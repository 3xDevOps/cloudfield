package grant

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// heldPlain is the card's line where the judge's words cannot be filled.
const heldPlain = "Your Assistant asks you about this one."

var placeholder = regexp.MustCompile(`<[a-z]+>`)

// HeldSentence is the line a card shows when the Assistant's level does
// not pass a call alone: the judge's code in the person's words, its one
// placeholder filled from detail.
func HeldSentence(code reason.Reason, detail string) string {
	text := reason.Infos[code].Person
	if text == "" {
		words, ok := reason.ClassWords(code, detail)
		if !ok {
			return heldPlain
		}
		if strings.HasSuffix(words, ".") {
			return words
		}
		return "This one is yours: " + words + "."
	}
	holes := placeholder.FindAllString(text, -1)
	if len(holes) == 0 {
		return text
	}
	if code == reason.ReadError {
		// A read's error can quote git, a page or an agent; the card says
		// only the server's own words.
		return "I couldn't check this: a fact it depends on could not be read."
	}
	if code == reason.OverBudget {
		return "I've answered as many of this session's needs today as I may, so this one is yours."
	}
	if len(holes) > 1 || detail == "" {
		return heldPlain
	}
	switch holes[0] {
	case "<level>":
		detail = levelName(store.Level(detail))
	case "<floor>":
		words, ok := reason.ClassWords(reason.Reason(detail), "")
		if !ok {
			return heldPlain
		}
		return "This one is yours: " + words + "."
	}
	text = strings.Replace(text, holes[0], detail, 1)
	return strings.ToUpper(text[:1]) + text[1:]
}

func levelName(l store.Level) string {
	if name, ok := store.LevelNames[l]; ok {
		return name
	}
	return string(l)
}

// judged keeps dec, a level grant's pass of an answer to q with option,
// only when the carry judge of dec's capability passes that answer as the
// facts are now. Anything else, a judge refusal, no judge or facts that
// cannot be read, is a card that says why: never a rule or auto-approval.
// A read's error is returned beside its card and never shown on it.
func (d *Decider) judged(ctx context.Context, c Call, q *store.Question, option string, a *store.Authority, dec Decision) (Decision, error) {
	conditionOf := d.Conditions
	if conditionOf == nil {
		conditionOf = carry.ConditionOf
	}
	cond, ok := conditionOf(dec.Capability)
	if !ok {
		return Decision{Kind: CardOnly, Reason: "no carry judge decides " + string(dec.Capability), NotAlone: HeldSentence(reason.OptionOff, "")}, nil
	}
	call := carry.Call{Member: c.Member, Run: q.RunID, Method: c.Method, Item: q.ID, Option: option}
	facts, err := cond.Facts(ctx, call)
	if err != nil {
		return held(reason.ReadError, ""), fmt.Errorf("grant: read the facts the carry judge of %s needs: %w", dec.Capability, err)
	}
	v := cond.Check(call, facts)
	switch {
	case v.Kind == carry.VerdictPass:
		return dec, nil
	case v.Code == reason.WorkspaceCap:
		capped := held(v.Code, v.Reason)
		capped.NotAlone = capSentence(underCeiling(a.Grant.Level, a.Ceiling, levelCaps(a)))
		return capped, nil
	}
	return held(v.Code, v.Reason), nil
}

func capSentence(l store.Level) string {
	return "This workspace's admin capped Assistants at " + levelName(l) + ", so this one is yours."
}

// levelCaps is what each level holds of a's grant, which a level wrote,
// with the steps on.
func levelCaps(a *store.Authority) func(store.Level) []store.GrantCapability {
	return func(l store.Level) []store.GrantCapability {
		return slices.DeleteFunc(store.Preset(l, a.StepsOn), func(c store.GrantCapability) bool { return !slices.Contains(a.Grant.Capabilities, c) })
	}
}

func held(code reason.Reason, detail string) Decision {
	return Decision{Kind: CardOnly, Reason: "the carry judge did not pass it: " + string(code), NotAlone: HeldSentence(code, detail)}
}

// levelHolds decides capability for g, a grant a level wrote, in a's
// workspace ws: the level that holds there, the highest up to g's within
// the workspace's ceiling, must hold it; How I work and cfd grant show
// name the same level. Nil when it does.
func levelHolds(a *store.Authority, ws domain.WorkspaceID, capability store.GrantCapability) *Decision {
	g := a.Grant
	capsOf := levelCaps(a)
	l := underCeiling(g.Level, a.Ceiling, capsOf)
	if slices.Contains(capsOf(l), capability) {
		return nil
	}
	dec := held(reason.Level, string(l))
	if l != g.Level {
		dec = Decision{Kind: CardOnly, NotAlone: capSentence(l)}
	}
	dec.Reason = "the level that holds in workspace " + string(ws) + ", " + string(l) + ", does not hold " + string(capability)
	return &dec
}

// underCeiling is the highest level from top down whose capabilities, as
// capsOf gives them, ceiling allows: ask_everything when none does.
func underCeiling(top store.Level, ceiling *store.Ceiling, capsOf func(store.Level) []store.GrantCapability) store.Level {
	for rank := top.Rank(); rank > 0; rank-- {
		l := store.Levels[rank]
		if ceiling == nil {
			return l
		}
		if ceiling.Level != "" && rank > ceiling.Level.Rank() {
			continue
		}
		if !slices.ContainsFunc(capsOf(l), func(c store.GrantCapability) bool { return !slices.Contains(ceiling.Capabilities, c) }) {
			return l
		}
	}
	return store.LevelAskEverything
}
