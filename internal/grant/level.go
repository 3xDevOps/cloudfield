package grant

import (
	"slices"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// LevelPaused is the effective level while a Pause holds.
const LevelPaused store.Level = "paused"

// EffectiveLevel is what m's Assistant may do in a's workspace with the
// steps on switched on: LevelPaused while the member's, the workspace's or
// the server's Pause holds, else the highest level up to m's, and up to
// the level the workspace's ceiling was written from, whose capabilities
// the ceiling holds. It is empty for a member with no level.
func EffectiveLevel(m *store.MemberLevel, a *store.Authority, on []int) store.Level {
	if m == nil {
		return ""
	}
	if a.Pause != nil || a.WorkspacePause != nil || a.ServerPause != nil {
		return LevelPaused
	}
	for rank := m.Level.Rank(); rank > 0; rank-- {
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
