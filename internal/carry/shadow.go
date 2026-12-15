package carry

import (
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Preset is the capabilities a level of rank holds with the facts' steps
// switched on.
type Preset func(rank int, stepsOn []int) []store.GrantCapability

// DryRun is cond's verdict at each of its level ranks over the stored
// facts f, as if the member's level were that rank and its grant written.
// Facts older than the condition, or with no own section, are unknown at
// every rank.
func DryRun(cond Condition, f CallFacts, preset Preset) map[int]Verdict {
	out := make(map[int]Verdict, len(cond.Levels()))
	for _, rank := range cond.Levels() {
		if f.Version < cond.Version() || len(f.Own) == 0 {
			out[rank] = Verdict{Kind: VerdictUnknown}
			continue
		}
		at := f
		at.Common.HasGrant = true
		at.Common.GrantCaps = preset(rank, f.Common.StepsOn)
		out[rank] = cond.Check(at.Call, at)
	}
	return out
}

// ShadowVerdict is how v is written in the shadow record: a brought call
// parks in a wake and is a card in a conversation.
func ShadowVerdict(v Verdict, wake bool) VerdictKind {
	if v.Kind != VerdictBrought {
		return v.Kind
	}
	if wake {
		return VerdictPark
	}
	return VerdictCard
}

// Assume is what CouldPass takes as true of the tree.
type Assume struct{ Carried bool }

// CouldPass reports whether any answer to the item could pass alone: the
// chain with no answer chosen, class.Answerable in place of class.Alone.
func CouldPass(capability store.GrantCapability, f CallFacts, a Assume) (bool, reason.Reason) {
	cond, ok := ConditionOf(capability)
	if !ok {
		return false, reason.OptionOff
	}
	if a.Carried && (!f.Common.State.Carried || f.Common.State.Mode == ModeOff) {
		f.Common.State = State{Carried: true, Mode: ModeConfined}
	}
	var q class.QuestionFacts
	kind := class.AnswerPermission
	if capability == store.CapAnswerQuestions {
		var own QuestionOwn
		if err := json.Unmarshal(f.Own, &own); err != nil {
			return false, reason.ReadError
		}
		q, kind = own.Question, class.AnswerQuestion
	}
	v := Judge(cond.Capability(), cond.Step(), f.Common, func() (reason.Reason, string) {
		if class.Answerable(f.Common.Class, f.Common.carryFacts(), q, kind) {
			return "", ""
		}
		return answer(f.Common, q, class.AnswerFacts{Kind: kind, Option: q.Default}, Call{Option: q.Default}, []string{q.Default}, none)()
	})
	return v.Kind == VerdictPass, v.Code
}
