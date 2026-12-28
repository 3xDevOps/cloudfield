package carry

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// stepAnswers is the step option that releases answers alone
// (assistant-carry-answers).
const stepAnswers = 1

// own is a condition's own check, run in the chain after the carried
// state: the code it gives, "" to pass, and the code's detail. BringClass
// is not final: a widening rule may lift it further down the chain.
type own func() (reason.Reason, string)

// judge runs the chain for capability over the facts com; the first code
// that applies decides. A widening rule lifts only bring_class, and only
// after every code that it never beats. Only a registered condition's
// Check calls it, with its own capability, step and check.
func judge(capability store.GrantCapability, step int, com Common, check own) Verdict {
	if !com.stepOn(step) {
		return refuse(reason.OptionOff, "")
	}
	if fact := unset(com); fact != "" {
		return refuse(reason.ReadError, fact)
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
	if r, ok := firstOf(com.Class, reason.FactsUnreadable); ok {
		return refuse(reason.ReadError, r.Detail)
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
	if com.LevelVerdict == LevelCard {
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
	if com.BudgetUsed >= com.BudgetLimit {
		return refuse(reason.OverBudget, "")
	}
	return Verdict{Kind: VerdictPass, RuleID: rule}
}

// unset names the first fact com holds no known value for, "" when every
// one is read: a fact a reader left unset never lets a call through.
func unset(com Common) string {
	switch {
	case !slices.Contains([]string{PauseNone, PauseMember, PauseWorkspace, PauseServer}, com.Pause):
		return "pause " + strconv.Quote(com.Pause)
	case com.LevelVerdict != LevelNone && com.LevelVerdict != LevelCard:
		return "context level " + strconv.Quote(com.LevelVerdict)
	case !slices.Contains(levels, com.Level):
		return "level " + strconv.Quote(com.Level)
	case com.BudgetLimit <= 0:
		return "budget limit " + strconv.Itoa(com.BudgetLimit)
	case com.BudgetUsed < 0:
		return "budget used " + strconv.Itoa(com.BudgetUsed)
	case com.State.Carried && !slices.Contains([]Mode{ModeOff, ModeFallback, ModeConfined}, com.State.Mode):
		return "carry mode " + strconv.Quote(string(com.State.Mode))
	}
	return ""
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
// the carried state, then the answer, then the class.
func answer(com Common, q class.QuestionFacts, a class.AnswerFacts, c Call, listed []string) own {
	return func() (reason.Reason, string) {
		if ok, r := class.Alone(class.Verdict{}, com.carryFacts(), q, a); !ok {
			return aloneCode(class.Verdict{}, r)
		}
		if com.State.Mode == ModeFallback && com.Class.Max() != class.Plain {
			return reason.Fallback, ""
		}
		if code := chosen(c, listed); code != "" {
			return code, c.Option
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
