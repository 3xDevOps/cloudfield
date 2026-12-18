package scheduler

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

func TestHelperStateOfEachAgent(t *testing.T) {
	const home = "/home/aether"
	at := func(rel ...string) []string {
		var out []string
		for _, r := range rel {
			out = append(out, path.Join(home, r))
		}
		return out
	}
	want := map[string]helperState{
		"claude": {Overlay: at("."), Through: at(".claude/.credentials.json", ".claude/projects", ".claude/file-history")},
		"codex": {
			Overlay: at("."), Private: at(".codex/vm-sqlite"),
			Through: at(".codex/auth.json", ".codex/sessions", ".codex/archived_sessions"),
		},
		"omp": {
			Overlay: at("."), Private: at(".local/share/omp", ".local/state/omp", ".cache/omp"),
			Through:   at(".omp/agent/sessions", ".omp/agent/blobs"),
			Loopbacks: []guest.Loopback{{Port: 47630, Path: "/run/aether-omp/broker.sock"}},
		},
		"copilot": {
			Overlay: at("."), Private: at(".copilot"),
			Seed: at(".copilot/config.json", ".copilot/settings.json", ".copilot/mcp-config.json"),
		},
	}
	for _, profile := range harness.Profiles() {
		got, err := helperStateOf(profile, home)
		if err != nil {
			t.Fatalf("%s: %v", profile.Name, err)
		}
		if w, named := want[profile.Name]; named {
			delete(want, profile.Name)
			if !slices.Equal(got.Overlay, w.Overlay) || !slices.Equal(got.Private, w.Private) ||
				!slices.Equal(got.Seed, w.Seed) || !slices.Equal(got.Through, w.Through) || !slices.Equal(got.Loopbacks, w.Loopbacks) {
				t.Errorf("%s: got %+v, want %+v", profile.Name, got, w)
			}
		}
		// What every agent's lists hold, as the guest checks them: the home
		// alone is layered, each private directory lies in it and each seed
		// in a private directory.
		if !slices.Equal(got.Overlay, []string{home}) {
			t.Errorf("%s: layered %v, want the home alone", profile.Name, got.Overlay)
		}
		if len(got.Private) != len(profile.VMState) {
			t.Errorf("%s: %d private directories for %d state directories", profile.Name, len(got.Private), len(profile.VMState))
		}
		for _, dir := range got.Private {
			if !strings.HasPrefix(dir, home+"/") {
				t.Errorf("%s: private directory %s is outside the home", profile.Name, dir)
			}
		}
		for _, file := range got.Seed {
			if !slices.ContainsFunc(got.Private, func(dir string) bool { return strings.HasPrefix(file, dir+"/") }) {
				t.Errorf("%s: seed %s is in no private directory", profile.Name, file)
			}
		}
		for i, through := range got.Through {
			in := func(dir string) bool { return through == dir || strings.HasPrefix(through, dir+"/") }
			if !strings.HasPrefix(through, home+"/") || slices.ContainsFunc(got.Private, in) || slices.ContainsFunc(got.Through[:i], in) {
				t.Errorf("%s: %s is outside the home, in a private directory or in another path", profile.Name, through)
			}
		}
		if (len(got.Loopbacks) > 0) != profile.LoginBroker {
			t.Errorf("%s: loopbacks %v with LoginBroker %v", profile.Name, got.Loopbacks, profile.LoginBroker)
		}
	}
	for name := range want {
		t.Errorf("no profile %s", name)
	}
}
