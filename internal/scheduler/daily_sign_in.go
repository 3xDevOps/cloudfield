package scheduler

import (
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// homeVariables move the home and XDG directories every agent finds its
// config and login under.
var homeVariables = []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}

// SignInVariables are the variables that choose or make the sign-in of a
// session of any shipped agent, and so what it bills: those that sign an
// agent in whatever its login, those that would sign Codex in apart from
// its named login, the keys and base URLs each agent passes through, and
// the variables that move where an agent finds its config, login, profile,
// state, login broker or model config.
func SignInVariables() []string {
	keys := append(SignInKeys("claude", domain.LaunchTUI), SignInKeys("codex", domain.LaunchHeadless)...)
	keys = append(keys, codexLoginKeys...)
	keys = append(keys, homeVariables...)
	for _, p := range harness.Profiles() {
		keys = append(keys, p.EnvPassthrough...)
		keys = append(keys, p.ConfigEnv...)
		keys = slices.AppendSeq(keys, maps.Keys(p.ModelEnv))
		if p.AccountConfig != nil {
			keys = append(keys, p.AccountConfig.Env)
		}
		for _, v := range p.VMState {
			if v.Env != "" {
				keys = append(keys, v.Env)
			}
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}
