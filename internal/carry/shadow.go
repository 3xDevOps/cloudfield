package carry

import (
	"maps"
	"slices"
	"strconv"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Preset is the capabilities a level of rank holds with the facts' steps
// switched on.
type Preset func(rank int, stepsOn []int) []store.GrantCapability

// DryRun is cond's verdict at each of its level ranks over the stored
// facts f, as if the condition's step were on, the session carried in the
// mode its sandbox has, and the member's level that rank with its grant
// written. Facts of another condition version, with no own section, with
// a fact left unset, or whose sandbox mode is not known are unknown at
// every rank.
func DryRun(cond Condition, f CallFacts, preset Preset) map[int]Verdict {
	out := make(map[int]Verdict, len(cond.Levels()))
	state, known := carried(f.Common.State)
	for _, rank := range cond.Levels() {
		if !known || rank < 0 || rank+1 >= len(levels) || f.Version != cond.Version() ||
			len(f.Own) == 0 || string(f.Own) == "null" || unset(f.Common) != "" {
			out[rank] = Verdict{Kind: VerdictUnknown}
			continue
		}
		at := f
		at.Common.State = state
		at.Common.StepsOn = append(slices.Clone(f.Common.StepsOn), cond.Step())
		at.Common.Level = levels[rank+1]
		at.Common.HasGrant = true
		at.Common.GrantCaps = preset(rank, at.Common.StepsOn)
		out[rank] = cond.Check(at.Call, at)
	}
	return out
}

// carried is s as it would be if the tree were carried, false when the
// mode its sandbox would have is not known.
func carried(s State) (State, bool) {
	if s.Carried {
		return s, true
	}
	if s.Sandbox != ModeConfined && s.Sandbox != ModeFallback {
		return s, false
	}
	return State{Carried: true, Mode: s.Sandbox, Sandbox: s.Sandbox}, true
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

// CouldPass reports whether any answer to the item could pass alone: Check
// passes for some option it lists. When none does, the verdict is that of
// its default, else of its first option.
func CouldPass(capability store.GrantCapability, f CallFacts, a Assume) (bool, Verdict) {
	cond, ok := ConditionOf(capability)
	if !ok || (capability != store.CapAnswerQuestions && capability != store.CapAnswerPermissions) {
		return false, refuse(reason.OptionOff, string(capability))
	}
	if a.Carried {
		state, known := carried(f.Common.State)
		if !known {
			return false, refuse(reason.ReadError, "sandbox mode "+strconv.Quote(string(f.Common.State.Sandbox)))
		}
		f.Common.State = state
	}
	var item, first string
	var listed []string
	if capability == store.CapAnswerQuestions {
		var own QuestionOwn
		if bad := decode(cond, f, &own); bad != "" {
			return false, refuse(reason.ReadError, bad)
		}
		item, first, listed = own.ID, own.Question.Default, own.Options
	} else {
		var own PermissionOwn
		if bad := decode(cond, f, &own); bad != "" {
			return false, refuse(reason.ReadError, bad)
		}
		item, listed = own.Permission.RequestID, slices.Sorted(maps.Keys(own.Permission.OptionKinds))
	}
	listed = slices.DeleteFunc(listed, func(o string) bool { return o == "" })
	if len(listed) == 0 {
		return false, refuse(reason.NoListedOption, "")
	}
	if !slices.Contains(listed, first) {
		first = listed[0]
	}
	call := Call{Member: f.Common.Member, Run: f.Common.Run, Item: item}
	for _, o := range listed {
		call.Option = o
		if cond.Check(call, f).Kind == VerdictPass {
			return true, Verdict{Kind: VerdictPass}
		}
	}
	call.Option = first
	return false, cond.Check(call, f)
}
