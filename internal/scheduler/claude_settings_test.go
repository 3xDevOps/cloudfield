package scheduler

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestEveryContainerThatMountsAHomeGetsTheManagedClaudeSettings starts each
// kind of container that mounts the member's home, and checks the
// assistant's settings. An agent install runs in the environment terminal.
func TestEveryContainerThatMountsAHomeGetsTheManagedClaudeSettings(t *testing.T) {
	t.Parallel()
	t.Run("enhanced", func(t *testing.T) {
		t.Parallel()
		e, _ := newACPEnv(t)
		run := e.launchACP(t, "task")
		wantClaudeSettings(t, "enhanced session", e.rt.byName(string(run.ID)).spec)
	})
	t.Run("standard, background, update, terminal and sign-in", func(t *testing.T) {
		t.Parallel()
		logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
		if err != nil {
			t.Fatal(err)
		}
		e, rt, _ := newUpdateEnv(t, func(c *Config) { c.Logins = logins })
		installInHome(t, e, "claude")
		for _, launch := range []struct {
			agent string
			mode  domain.LaunchMode
		}{{"claude", domain.LaunchTUI}, {"fake", domain.LaunchHeadless}} {
			run, launchErr := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", launch.agent, launch.mode)
			if launchErr != nil {
				t.Fatalf("Launch %s: %v", launch.mode, launchErr)
			}
			wantClaudeSettings(t, string(launch.mode)+" session", e.rt.byName(string(run.ID)).spec)
		}
		waitHarnessUpdates(t, e)
		if updates := rt.updates(); len(updates) != 1 {
			t.Errorf("%d update containers, want 1", len(updates))
		} else {
			wantClaudeSettings(t, "update container", updates[0])
		}
		terminal, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.rt.get(runtime.ID(terminal.ContainerID))
		if err != nil {
			t.Fatal(err)
		}
		wantClaudeSettings(t, "environment terminal", c.spec)
		home, err := e.cfg.Homes.Path(e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		writeHomeFile(t, home, ".claude/.credentials.json", defaultLoginFile)
		writeHomeFile(t, home, ".claude.json", cachedAccount("ada@example.test", "org-default"))
		signIn := &signInEnv{testEnv: e, logins: logins, home: home}
		_, _, _ = signIn.signIn(t, "work", func(spec runtime.Spec) { wantClaudeSettings(t, "sign-in", spec) })
	})
	var assistant struct {
		CleanupPeriodDays int `json:"cleanupPeriodDays"`
	}
	if err := json.Unmarshal(assistantClaudeSettings, &assistant); err != nil || assistant.CleanupPeriodDays != 3650 {
		t.Errorf("the assistant's managed settings %s: %v, want cleanupPeriodDays 3650", assistantClaudeSettings, err)
	}
}

// wantClaudeSettings checks spec carries the server's one settings file, and
// no mount that covers the managed settings an image ships.
func wantClaudeSettings(t *testing.T, what string, spec runtime.Spec) {
	t.Helper()
	const file = "/etc/claude-code/managed-settings.d/cloudfield.json"
	found := false
	for _, m := range spec.Mounts {
		if m.ContainerPath != file {
			if covered := "/etc/claude-code/managed-settings.json"; m.Kind != runtime.MountSeed && strings.HasPrefix(covered+"/", m.ContainerPath+"/") {
				t.Errorf("%s: the mount at %s covers the image's own %s", what, m.ContainerPath, covered)
			}
			continue
		}
		found = true
		info, err := os.Stat(m.HostPath)
		if err != nil || !info.Mode().IsRegular() || !m.ReadOnly || m.Kind != runtime.MountRootFile {
			t.Errorf("%s: %+v (%v), want a read-only root file", what, m, err)
			continue
		}
		var settings map[string]int
		b, err := os.ReadFile(m.HostPath)
		if err == nil {
			err = json.Unmarshal(b, &settings)
		}
		if err != nil || !maps.Equal(settings, map[string]int{"cleanupPeriodDays": 3650}) {
			t.Errorf("%s: managed settings %s: %v, want cleanupPeriodDays 3650 alone", what, b, err)
		}
	}
	if !found {
		t.Errorf("%s: no mount at %s in %+v", what, file, spec.Mounts)
	}
}
