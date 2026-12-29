package scheduler

import (
	"errors"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/ompbroker"
)

func TestHelperStateOfEachAgent(t *testing.T) {
	const home = "/home/cloudfield"
	at := func(rel ...string) []string {
		var out []string
		for _, r := range rel {
			out = append(out, path.Join(home, r))
		}
		return out
	}
	// What a helper beside its session gets, per agent that runs as one.
	want := map[string]helperState{
		"claude": {
			Overlay: at("."), Through: at(".claude/.credentials.json"),
			Conversations: at(".claude/projects", ".claude/file-history"),
		},
		"copilot": {
			Overlay: at("."), Private: at(".copilot"),
			Seed: at(".copilot/config.json", ".copilot/settings.json", ".copilot/mcp-config.json"),
		},
		"antigravity": {
			Overlay: at("."), Private: at(".gemini/antigravity-cli"),
			Seed: at(".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-cli/settings.json", ".gemini/antigravity-cli/cache/onboarding.json"),
		},
		"custom": {Overlay: at(".")},
		// omp looks for its plugins, session files and blobs in its data
		// directory, which is the helper's own: there the helper is shown
		// its layer's. The copy takes the session files and blobs.
		"omp": {
			Overlay: at("."), Private: at(".local/share/omp", ".local/state/omp", ".cache/omp"),
			Loopbacks:     []guest.Loopback{{Port: ompBrokerPort, Path: path.Join(ompBrokerDir, ompbroker.SocketName)}},
			Conversations: at(".omp/agent/sessions", ".omp/agent/blobs"),
			Shown: []guest.HelperShown{
				{Dir: home + "/.omp/plugins", At: home + "/.local/share/omp/plugins"},
				{Dir: home + "/.omp/agent/sessions", At: home + "/.local/share/omp/sessions"},
				{Dir: home + "/.omp/agent/blobs", At: home + "/.local/share/omp/blobs"},
			},
		},
	}
	// The agents that get a VM of their own, each with the login file the
	// profile does not say the agent rewrites in place.
	ownVM := map[string]string{
		"codex": ".codex/auth.json", "pi": ".pi/agent/auth.json", "opencode": ".local/share/opencode/auth.json",
		"gemini": ".gemini/.env", "cursor": ".config/cursor/auth.json",
	}
	for _, profile := range harness.Profiles() {
		got, err := helperStateOf(profile, home)
		if file, own := ownVM[profile.Name]; own {
			delete(ownVM, profile.Name)
			if !errors.Is(err, errHelperOwnVM) || !strings.Contains(err.Error(), file) {
				t.Errorf("%s: %+v, %v, want a VM of its own for %s", profile.Name, got, err, file)
			}
			continue
		}
		w, named := want[profile.Name]
		if !named {
			t.Errorf("%s: no case; got %+v, %v", profile.Name, got, err)
			continue
		}
		delete(want, profile.Name)
		if err != nil || !slices.Equal(got.Overlay, w.Overlay) || !slices.Equal(got.Private, w.Private) ||
			!slices.Equal(got.Seed, w.Seed) || !slices.Equal(got.Through, w.Through) || !slices.Equal(got.Loopbacks, w.Loopbacks) || !slices.Equal(got.Conversations, w.Conversations) || !slices.Equal(got.Shown, w.Shown) {
			t.Errorf("%s: got %+v, %v, want %+v", profile.Name, got, err, w)
		}
		// A helper writes through nothing but a login file the session has
		// mounted in place.
		for _, through := range got.Through {
			if !slices.Contains(profile.PinnedLogins, strings.TrimPrefix(through, home+"/")) {
				t.Errorf("%s: %s is no pinned login of the agent", profile.Name, through)
			}
		}
	}
	// A made-up agent keeps some conversations in a directory a helper gets
	// its own of: the guest copies none from there, so the list leaves them
	// out.
	madeUp := harness.Profile{
		Name: "made-up", VMState: []harness.VMState{{Dir: ".agent/state"}},
		Conversations: []string{".agent/state/talks", ".agent/talks", ".agent/state"},
	}
	if got, err := helperStateOf(madeUp, home); err != nil || !slices.Equal(got.Conversations, at(".agent/talks")) {
		t.Errorf("made-up: conversations %v, %v, want only %s", got.Conversations, err, at(".agent/talks"))
	}
	for name := range want {
		t.Errorf("no profile %s", name)
	}
	for name := range ownVM {
		t.Errorf("no profile %s", name)
	}
}
