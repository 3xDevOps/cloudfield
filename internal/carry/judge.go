package carry

import (
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// stepAnswers is the step option that releases answers alone
// (assistant-carry-answers).
const stepAnswers = 1

// own is a condition's own check, run in the chain after the carried
// state: the code it gives, "" to pass, and the code's detail. BringClass
// is not final: a widening rule may lift it further down the chain.
type own func() (reason.Reason, string)

// Judge runs the chain for capability over the facts com; the first code
// that applies decides. A widening rule lifts only bring_class, and only
// after every code that it never beats.
func Judge(capability store.GrantCapability, step int, com Common, check own) Verdict {
	if !com.stepOn(step) {
		return refuse(reason.OptionOff, "")
	}
	switch com.Pause {
	case PauseMember:
		return refuse(reason.Paused, "")
	case PauseWorkspace:
		return refuse(reason.WorkspacePaused, string(com.Workspace))
	case PauseServer:
		return refuse(reason.ServerPaused, "")
	}
	if com.Held {
		return refuse(reason.Held, "")
	}
	if r, ok := firstOf(com.Class, reason.TeammateSession, reason.NotAdopted); ok {
		return refuse(reason.NotOwn, r.Detail)
	}
	if r, ok := firstOf(com.Class, reason.TeammateControl); ok {
		return refuse(reason.Controlled, r.Detail)
	}
	if f := class.Floor(class.ActorAssistantLevel, "", class.Item{Kind: com.ItemKind, Verdict: com.Class}, true); f != nil {
		if f.PersonOnly {
			return refuse(reason.PersonOnly, string(f.Reason.Code))
		}
		return refuse(reason.Floor, string(f.Reason.Code))
	}
	if com.Level != "" && !com.HasGrant {
		return refuse(reason.LevelNotApplied, com.Level)
	}
	if slices.Contains(com.Withheld, capability) {
		return refuse(reason.Withheld, string(capability))
	}
	if !slices.Contains(com.GrantCaps, capability) {
		return refuse(reason.Level, com.Level)
	}
	if !slices.Contains(com.Ceiling, capability) {
		return refuse(reason.WorkspaceCap, string(com.Workspace))
	}
	if !com.State.Carried || com.State.Mode == ModeOff {
		return refuse(cmpCode(com.State.Code, reason.NotCarried), "")
	}
	code, detail := check()
	if code != "" && code != reason.BringClass {
		return refuse(code, detail)
	}
	if com.LevelVerdict == "card" {
		return refuse(reason.ContextLevel, "")
	}
	if r, ok := firstOf(com.Class, reason.AssistantBring); ok {
		return refuse(reason.AssistantBring, r.Detail)
	}
	if com.BringNext != "" {
		return refuse(com.BringNext, "")
	}
	if com.Stuck == reason.Repeat {
		return refuse(reason.Repeat, "")
	}
	rule := ""
	if code == reason.BringClass {
		if rule = Lift(com.Widening, capability, com.Workspace, com.Class); rule == "" {
			return refuse(reason.BringClass, detail)
		}
	}
	if com.BudgetLimit > 0 && com.BudgetUsed >= com.BudgetLimit {
		return refuse(reason.OverBudget, "")
	}
	return Verdict{Kind: VerdictPass, RuleID: rule}
}

// aloneCode maps class.Alone's refusal of v onto the Judge's codes.
func aloneCode(v class.Verdict, r class.Reason) (reason.Reason, string) {
	switch {
	case r.Code == reason.NotCarried:
		return reason.NotCarried, ""
	case r.Code == reason.FallbackDefault:
		return reason.Fallback, ""
	case v.Kind() == class.Bring:
		return reason.BringClass, classNames(v)
	}
	return reason.Floor, string(r.Code)
}

func firstOf(v class.Verdict, codes ...reason.Reason) (class.Reason, bool) {
	for _, r := range v.Reasons {
		if slices.Contains(codes, r.Code) {
			return r, true
		}
	}
	return class.Reason{}, false
}

// answer is the own check of an answer a to q with the listed options:
// the carried state, then the answer, then more, then the class.
func answer(com Common, q class.QuestionFacts, a class.AnswerFacts, c Call, listed []string, more own) own {
	return func() (reason.Reason, string) {
		if ok, r := class.Alone(class.Verdict{}, com.carryFacts(), q, a); !ok {
			return aloneCode(class.Verdict{}, r)
		}
		if code := chosen(c, listed); code != "" {
			return code, c.Option
		}
		if code, detail := more(); code != "" {
			return code, detail
		}
		if ok, r := class.Alone(com.Class, com.carryFacts(), q, a); !ok {
			return aloneCode(com.Class, r)
		}
		return "", ""
	}
}

func classNames(v class.Verdict) string {
	var names []string
	for _, c := range v.Set.Classes() {
		if c != class.Plain {
			names = append(names, c.String())
		}
	}
	return strings.Join(names, ", ")
}

func refuse(code reason.Reason, detail string) Verdict {
	kind := VerdictRefuse
	if code == reason.AssistantBring {
		kind = VerdictBrought
	}
	next := reason.Infos[code].Next
	if next == "" {
		next = reason.Infos[reason.Level].Next
	}
	return Verdict{Kind: kind, Code: code, Reason: detail, Next: next}
}

func cmpCode(code, otherwise reason.Reason) reason.Reason {
	if code != "" {
		return code
	}
	return otherwise
}
