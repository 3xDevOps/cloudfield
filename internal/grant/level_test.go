package grant

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestCapLowersTheEffectiveLevel(t *testing.T) {
	routine := store.Preset(store.LevelAnswerRoutine, []int{1, 2, 3})
	moving := store.Preset(store.LevelKeepMoving, []int{1, 2, 3})
	carry := store.Preset(store.LevelCarry, []int{1, 2, 3})
	ceiling := func(caps []store.GrantCapability) *store.Authority {
		return &store.Authority{Grant: &store.Grant{}, Ceiling: &store.Ceiling{Capabilities: caps}}
	}
	member := func(l store.Level, accept ...int) *store.MemberLevel {
		return &store.MemberLevel{Level: l, Accept: accept}
	}
	on := []int{1, 2, 3}
	for _, tc := range []struct {
		name   string
		member *store.MemberLevel
		a      *store.Authority
		want   store.Level
	}{
		{"no level", nil, ceiling(carry), ""},
		{"carry under the default ceiling", member(store.LevelCarry, 2, 3), ceiling(store.DefaultCeiling()), store.LevelCarry},
		{"carry capped at keep_moving", member(store.LevelCarry, 2, 3), ceiling(moving), store.LevelKeepMoving},
		{"carry capped at answer_routine", member(store.LevelCarry, 2, 3), ceiling(routine), store.LevelAnswerRoutine},
		{"carry capped below every level", member(store.LevelCarry, 2, 3), ceiling([]store.GrantCapability{store.CapObserve}), store.LevelAskEverything},
		{"keep_moving under a higher cap", member(store.LevelKeepMoving, 2, 3), ceiling(carry), store.LevelKeepMoving},
		{"ask_everything stays", member(store.LevelAskEverything), ceiling(carry), store.LevelAskEverything},
		{"carry with step 3 not accepted, capped at keep_moving", member(store.LevelCarry, 2), ceiling(moving), store.LevelCarry},
		{"carry capped by name at answer_routine with only step 1 on", member(store.LevelCarry),
			&store.Authority{Grant: &store.Grant{}, Ceiling: &store.Ceiling{Level: store.LevelAnswerRoutine, Capabilities: carry}}, store.LevelAnswerRoutine},
		{"member paused", member(store.LevelCarry, 2, 3), &store.Authority{Grant: &store.Grant{}, Ceiling: &store.Ceiling{Capabilities: carry},
			Pause: &store.Pause{}}, LevelPaused},
		{"workspace paused", member(store.LevelCarry, 2, 3), &store.Authority{Grant: &store.Grant{}, Ceiling: &store.Ceiling{Capabilities: carry},
			WorkspacePause: &store.ScopedPause{}}, LevelPaused},
		{"server paused", member(store.LevelCarry, 2, 3), &store.Authority{Grant: &store.Grant{}, Ceiling: &store.Ceiling{Capabilities: carry},
			ServerPause: &store.ScopedPause{}}, LevelPaused},
	} {
		if got := EffectiveLevel(tc.member, tc.a, on); got != tc.want {
			t.Errorf("%s: EffectiveLevel = %q, want %q", tc.name, got, tc.want)
		}
	}
}
