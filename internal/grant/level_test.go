package grant

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestCapLowersTheEffectiveLevel(t *testing.T) {
	on := []int{1, 2, 3}
	routine := store.Preset(store.LevelAnswerRoutine, on)
	moving := store.Preset(store.LevelKeepMoving, on)
	carry := store.Preset(store.LevelCarry, on)
	member := func(l store.Level, accept ...int) *store.MemberLevel {
		return &store.MemberLevel{Level: l, Accept: accept}
	}
	// written is the authority where m's level grant is written, under a
	// ceiling of caps.
	written := func(m *store.MemberLevel, caps []store.GrantCapability) *store.Authority {
		return &store.Authority{Grant: &store.Grant{Level: m.Level, Capabilities: store.LevelCapabilities(m.Level, on, m.Accept)},
			Ceiling: &store.Ceiling{Capabilities: caps}}
	}
	carryMember := member(store.LevelCarry, 2, 3)
	for _, tc := range []struct {
		name   string
		member *store.MemberLevel
		a      *store.Authority
		want   store.Level
	}{
		{"no level", nil, &store.Authority{Ceiling: &store.Ceiling{Capabilities: carry}}, ""},
		{"carry under the default ceiling", carryMember, written(carryMember, store.DefaultCeiling()), store.LevelCarry},
		{"carry capped at keep_moving", carryMember, written(carryMember, moving), store.LevelKeepMoving},
		{"carry capped at answer_routine", carryMember, written(carryMember, routine), store.LevelAnswerRoutine},
		{"carry capped below every level", carryMember, written(carryMember, []store.GrantCapability{store.CapObserve}), store.LevelAskEverything},
		{"keep_moving under a higher cap", member(store.LevelKeepMoving, 2, 3), written(member(store.LevelKeepMoving, 2, 3), carry), store.LevelKeepMoving},
		{"ask_everything stays", member(store.LevelAskEverything), written(member(store.LevelAskEverything), carry), store.LevelAskEverything},
		{"carry with step 3 not accepted, capped at keep_moving", member(store.LevelCarry, 2), written(member(store.LevelCarry, 2), moving), store.LevelCarry},
		{"carry capped by name at answer_routine with only step 1 on", member(store.LevelCarry),
			&store.Authority{Grant: &store.Grant{Level: store.LevelCarry, Capabilities: store.LevelCapabilities(store.LevelCarry, on, nil)},
				Ceiling: &store.Ceiling{Level: store.LevelAnswerRoutine, Capabilities: carry}}, store.LevelAnswerRoutine},
		{"level saved, no grant written here yet", carryMember, &store.Authority{Ceiling: &store.Ceiling{Capabilities: moving}}, store.LevelKeepMoving},
		{"grant set by capabilities after the level", carryMember, &store.Authority{Grant: &store.Grant{Capabilities: []store.GrantCapability{store.CapObserve}},
			Ceiling: &store.Ceiling{Capabilities: carry}}, LevelByCapabilities},
		{"grant set by capabilities after ask_everything", member(store.LevelAskEverything), &store.Authority{
			Grant:   &store.Grant{Capabilities: []store.GrantCapability{store.CapAnswerQuestions}},
			Ceiling: &store.Ceiling{Capabilities: carry}}, LevelByCapabilities},
		{"level grant whose capabilities were changed", member(store.LevelAnswerRoutine), &store.Authority{
			Grant:   &store.Grant{Level: store.LevelAnswerRoutine, Capabilities: carry},
			Ceiling: &store.Ceiling{Capabilities: carry}}, LevelByCapabilities},
		{"grant at an older level than the member's", carryMember, written(member(store.LevelKeepMoving, 2, 3), carry), store.LevelKeepMoving},
		{"member paused", carryMember, func() *store.Authority {
			a := written(carryMember, carry)
			a.Pause = &store.Pause{}
			return a
		}(), LevelPaused},
		{"workspace paused", carryMember, func() *store.Authority {
			a := written(carryMember, carry)
			a.WorkspacePause = &store.ScopedPause{}
			return a
		}(), LevelPaused},
		{"server paused", carryMember, func() *store.Authority {
			a := written(carryMember, carry)
			a.ServerPause = &store.ScopedPause{}
			return a
		}(), LevelPaused},
	} {
		if got := EffectiveLevel(tc.member, tc.a, on); got != tc.want {
			t.Errorf("%s: EffectiveLevel = %q, want %q", tc.name, got, tc.want)
		}
	}
}
