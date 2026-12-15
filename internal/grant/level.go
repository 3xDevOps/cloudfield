package grant

import (
	"slices"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// LevelPaused is the effective level while a Pause holds.
const LevelPaused store.Level = "paused"

// LevelByCapabilities is the effective level of a grant that is not the
// preset of the level that holds it: one set by capabilities.
const LevelByCapabilities store.Level = "capabilities"

// EffectiveLevel is what m's Assistant may do in a's workspace with the
// steps on switched on: LevelPaused while the member's, the workspace's or
// the server's Pause holds; LevelByCapabilities when the grant there is not
// its level's preset; else the highest level up to the grant's (m's while
// no grant is written there), and up to the level the workspace's ceiling
// was written from, whose capabilities the ceiling holds. It is empty for
// a member with no level.
func EffectiveLevel(m *store.MemberLevel, a *store.Authority, on []int) store.Level {
	if m == nil {
		return ""
	}
	if a.Pause != nil || a.WorkspacePause != nil || a.ServerPause != nil {
		return LevelPaused
	}
	top := m.Level
	if g := a.Grant; g != nil {
		if g.Level == "" || !slices.Equal(g.Capabilities, store.LevelCapabilities(g.Level, on, m.Accept)) {
			return LevelByCapabilities
		}
		top = g.Level
	}
	for rank := top.Rank(); rank > 0; rank-- {
		l := store.Levels[rank]
		if a.Ceiling == nil {
			return l
		}
		if a.Ceiling.Level != "" && rank > a.Ceiling.Level.Rank() {
			continue
		}
		caps := store.LevelCapabilities(l, on, m.Accept)
		if !slices.ContainsFunc(caps, func(c store.GrantCapability) bool { return !slices.Contains(a.Ceiling.Capabilities, c) }) {
			return l
		}
	}
	return store.LevelAskEverything
}
