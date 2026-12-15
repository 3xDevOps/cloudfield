package scheduler

import (
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// SignInVariables are the variables that choose or make the sign-in of a
// session of any shipped agent, and so what it bills: those that sign an
// agent in whatever its login, those that would sign Codex in apart from
// its named login, and the keys and base URLs each agent passes through.
func SignInVariables() []string {
	keys := append(signInKeys("claude", domain.LaunchTUI), signInKeys("codex", domain.LaunchHeadless)...)
	keys = append(keys, codexLoginKeys...)
	for _, p := range harness.Profiles() {
		keys = append(keys, p.EnvPassthrough...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}
