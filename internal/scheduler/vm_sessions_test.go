package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

type vmRuntime struct{ runtime.Runtime }

func (vmRuntime) SessionVMs() {}

func TestASessionVMGetsItsOwnAgentDatabases(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	profile := harness.Profile{Name: "agent", VMState: []harness.VMState{{Dir: ".agent/db", Env: "AGENT_DB_HOME"}, {Dir: ".agent/index", Seed: []string{"login.json"}}},
		VMCacheEnv: map[string]string{"AGENT_MODULES": "agent/modules"}}
	run := &domain.Run{ID: "run-1"}
	member := &domain.Member{ID: "member"}
	for _, vm := range []bool{false, true} {
		s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
		if vm {
			s.cfg.Runtime = vmRuntime{}
		}
		plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, profile, EnvironmentPurposeRun)
		if err != nil {
			t.Fatal(err)
		}
		var state []runtime.Mount
		seeded := false
		for _, m := range plan.Mounts {
			if m.ContainerPath == "/root/.agent/db" || m.ContainerPath == "/root/.agent/index" {
				state = append(state, m)
			}
			seeded = seeded || m == runtime.Mount{HostPath: filepath.Join(s.vmDatabasesRoot(), "run-1"), ContainerPath: "/root/.agent/index/login.json", Kind: runtime.MountSeed}
		}
		if seeded != vm {
			t.Errorf("VM %v: the index's login is seeded: %v", vm, seeded)
		}
		if !vm {
			if len(state) != 0 || plan.Env["AGENT_DB_HOME"] != "" || plan.Env["AGENT_MODULES"] != "" {
				t.Errorf("a Docker session got VM state: %+v, %q, %q", state, plan.Env["AGENT_DB_HOME"], plan.Env["AGENT_MODULES"])
			}
			continue
		}
		if got := plan.Env["AGENT_MODULES"]; got != "/aether-cache/agent/modules" {
			t.Errorf("AGENT_MODULES %q, want a directory of the member's caches", got)
		}
		disk := filepath.Join(s.vmDatabasesRoot(), "run-1")
		if len(state) != 2 || state[0].HostPath != disk || state[1].HostPath != disk || state[0].Subpath != "0" || state[1].Subpath != "1" ||
			state[0].Kind != runtime.MountState || plan.Env["AGENT_DB_HOME"] != "/root/.agent/db" {
			t.Fatalf("VM state mounts %+v, AGENT_DB_HOME %q", state, plan.Env["AGENT_DB_HOME"])
		}
		home, _ := homes.Path(member.ID)
		if info, err := os.Stat(filepath.Join(home, ".agent/db")); err != nil || !info.IsDir() {
			t.Errorf("the mount point in the home: %v, %v", info, err)
		}
	}
}

type vmFakeRuntime struct{ *fakeRuntime }

func (vmFakeRuntime) SessionVMs() {}

// A login mounted on its own, as an isolated session or a shared account
// mounts it, sits inside the session's own copy of the directory, which the
// VM seeds from it before covering it.
func TestAVMSessionSeedsALoginMountedInsideItsState(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir(), Runtime: vmRuntime{}}}
	member := &domain.Member{ID: "member"}
	homePath, err := homes.Path(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(homePath, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(homePath, ".copilot", "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	copilot, _ := harness.Lookup("copilot")
	run := &domain.Run{ID: "run-iso", Permission: domain.PermissionIsolated}
	plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, copilot, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	login := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool {
		return m.ContainerPath == "/root/.copilot/config.json" && m.Kind == runtime.MountPinned
	})
	state := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == "/root/.copilot" && m.Kind == runtime.MountState })
	seed := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool {
		return m.ContainerPath == "/root/.copilot/config.json" && m.Kind == runtime.MountSeed
	})
	if login < 0 || state < login || seed < state {
		t.Fatalf("login %d, state %d, seed %d in %+v", login, state, seed, plan.Mounts)
	}
}

// A login pinned over its own path is marked for whole rewrites only where
// every container is a VM: a Docker bind would keep the replaced file.
func TestPinnedLoginsAreMarkedOnlyOnVMServers(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	homePath, err := homes.Path("member")
	if err != nil {
		t.Fatal(err)
	}
	pinned := []string{".claude/.credentials.json", ".claude/.claude.json", ".claude/.config.json", ".gemini/oauth_creds.json"}
	for _, rel := range pinned {
		if err = os.MkdirAll(filepath.Join(homePath, filepath.Dir(rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(homePath, rel), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, vm := range []bool{false, true} {
		s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, StateDir: t.TempDir()}}
		want := runtime.MountKind("")
		if vm {
			s.cfg.Runtime, want = vmRuntime{}, runtime.MountPinned
		}
		pins, err := s.pinnedLogins(t.Context(), "member", homePath, "/root", nil, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range pinned {
			i := slices.IndexFunc(pins, func(m runtime.Mount) bool { return m.Subpath == rel })
			if i < 0 || pins[i].Kind != want {
				t.Errorf("VM %v: pin of %s at %d in %+v, want kind %q", vm, rel, i, pins, want)
			}
		}
	}
}

// A terminal VM's /tmp is on its own disk, not the file service, which shows
// every file as the terminal user's; a Docker terminal's mounts, and so its
// fingerprint, stay as they were.
func TestATerminalVMKeepsTmpOnItsDisk(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, vm := range []bool{false, true} {
		s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
		want := runtime.MountKind("")
		if vm {
			s.cfg.Runtime, want = vmRuntime{}, runtime.MountScratch
		}
		plan, err := s.BuildEnvironmentPlan(t.Context(), nil, nil, &domain.Member{ID: "member"}, harness.Profile{}, EnvironmentPurposeTerminal)
		if err != nil {
			t.Fatal(err)
		}
		tmp := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == "/tmp" })
		if tmp < 0 || plan.Mounts[tmp].Kind != want {
			t.Errorf("VM %v: /tmp mount %d in %+v, want kind %q", vm, tmp, plan.Mounts, want)
		}
	}
}
