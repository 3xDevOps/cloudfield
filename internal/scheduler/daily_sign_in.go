package scheduler

import (
	"maps"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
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

// providerPrefixes, providerParts and providerSuffixes name, by pattern,
// the variables that choose a provider's credentials, profile, project,
// region, endpoint or proxy for any agent: AWS and Google Cloud, Bedrock,
// Vertex and Foundry, every base URL, API key and proxy.
var (
	providerPrefixes = []string{"AWS_", "GOOGLE_", "GCLOUD_", "GCP_", "CLOUDSDK_", "CLOUD_ML_", "CLAUDE_CODE_USE_"}
	providerParts    = []string{"BEDROCK", "VERTEX", "FOUNDRY"}
	providerSuffixes = []string{"_BASE_URL", "_API_KEY", "_PROXY"}
)

// SignInVariable reports whether name, in any case, is in SignInVariables
// or chooses a provider's identity or route by providerPrefixes,
// providerParts or providerSuffixes.
func SignInVariable(name string) bool {
	upper := strings.ToUpper(name)
	return slices.Contains(SignInVariables(), upper) ||
		slices.ContainsFunc(providerPrefixes, func(p string) bool { return strings.HasPrefix(upper, p) }) ||
		slices.ContainsFunc(providerParts, func(p string) bool { return strings.Contains(upper, p) }) ||
		slices.ContainsFunc(providerSuffixes, func(p string) bool { return strings.HasSuffix(upper, p) })
}
