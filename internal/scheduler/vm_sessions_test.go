package scheduler

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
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
		if got := plan.Env["AGENT_MODULES"]; got != "/cloudfield-cache/agent/modules" {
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
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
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

// A login pinned over its own path is marked pinned only where sessions run
// in VMs, whose file helper reads the mark.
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

// A terminal VM kept from a server that did not mark pinned logins starts
// again at its next open instead of being replaced; one made now carries
// the mark.
func TestAKeptTerminalOutlivesThePinnedMark(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)} })
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".claude/.credentials.json", `{"made":"up"}`)
	first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	if err = e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatalf("StopTerminal: %v", err)
	}
	c, err := e.rt.get(runtime.ID(first.ContainerID))
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	pin := slices.IndexFunc(c.spec.Mounts, func(m runtime.Mount) bool { return m.Subpath == ".claude/.credentials.json" })
	marked := pin >= 0 && c.spec.Mounts[pin].Kind == runtime.MountPinned
	// The spec the terminal's fingerprint was taken from, before
	// createContainer added the CLOUDFIELD_ names.
	spec := c.spec
	spec.Mounts, spec.Env = slices.Clone(spec.Mounts), maps.Clone(spec.Env)
	maps.DeleteFunc(spec.Env, func(k, _ string) bool { return strings.HasPrefix(k, "CLOUDFIELD_") })
	standard := e.sched.legacyImageName(e.cfg.StandardImage)
	same := terminalFingerprint(spec, standard) == c.spec.Fingerprint
	for i := range spec.Mounts {
		if spec.Mounts[i].Kind == runtime.MountPinned {
			spec.Mounts[i].Kind = ""
		}
	}
	c.spec.Mounts, c.spec.Fingerprint = spec.Mounts, terminalFingerprint(spec, standard)
	e.rt.mu.Unlock()
	if !marked || !same {
		t.Fatalf("a terminal made now pins %+v (marked %v), its fingerprint taken again matches: %v", c.spec.Mounts, marked, same)
	}
	reopened, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil || reopened.ContainerID != first.ContainerID {
		t.Fatalf("reopen = %+v, %v, want the kept terminal %q", reopened, err, first.ContainerID)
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
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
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

// stateMountDirs maps each state directory the profile's mounts hold to the
// disk's directory it is mounted from.
func stateMountDirs(t *testing.T, e *testEnv, run domain.RunID, dirs ...string) map[string]string {
	t.Helper()
	profile := harness.Profile{Name: "agent"}
	for _, dir := range dirs {
		profile.VMState = append(profile.VMState, harness.VMState{Dir: dir})
	}
	mounts, err := e.sched.vmStateMounts(run, false, e.member.ID, profile, "/root", map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range mounts {
		got[strings.TrimPrefix(m.ContainerPath, "/root/")] = m.Subpath
	}
	return got
}

// A later server may reorder, extend or shorten an agent's state
// directories while a session's disk still holds the earlier ones' data.
func TestAStateDiskKeepsEachDirectoryInItsOwnFolder(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	const run = "run-kept"
	disk := filepath.Join(e.sched.vmDatabasesRoot(), run)
	for _, start := range []struct {
		profile []string
		want    map[string]string
		listed  []string
	}{
		{[]string{".agent/db", ".agent/index"}, map[string]string{".agent/db": "0", ".agent/index": "1"}, []string{".agent/db", ".agent/index"}},
		{[]string{".agent/new", ".agent/index", ".agent/db"}, map[string]string{".agent/new": "2", ".agent/index": "1", ".agent/db": "0"}, []string{".agent/db", ".agent/index", ".agent/new"}},
		{[]string{".agent/new"}, map[string]string{".agent/new": "2"}, []string{".agent/db", ".agent/index", ".agent/new"}},
		{[]string{".agent/late", ".agent/db"}, map[string]string{".agent/late": "3", ".agent/db": "0"}, []string{".agent/db", ".agent/index", ".agent/new", ".agent/late"}},
	} {
		if got := stateMountDirs(t, e, run, start.profile...); !maps.Equal(got, start.want) {
			t.Errorf("profile %q mounts %v, want %v", start.profile, got, start.want)
		}
		if listed, err := readStateDirs(disk); err != nil || !slices.Equal(listed, start.listed) {
			t.Errorf("after profile %q the disk lists %q, %v, want %q", start.profile, listed, err, start.listed)
		}
	}
}

func TestAnOlderStateDiskGetsItsListOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	omp, _ := harness.Lookup("omp")
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "omp", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-older"}
	if err := e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	disk, gone := e.makeStateDisk(t, r.ID), e.makeStateDisk(t, "run-gone")
	if err := e.sched.recordStateDiskDirs(t.Context()); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, state := range omp.VMState {
		want = append(want, state.Dir)
	}
	if len(want) < 2 {
		t.Fatalf("the omp profile has %d state directories, want several", len(want))
	}
	if dirs, err := readStateDirs(disk); err != nil || !slices.Equal(dirs, want) {
		t.Errorf("listed %q, %v, want %q", dirs, err, want)
	}
	if _, err := os.Stat(filepath.Join(gone, stateDirsFile)); !os.IsNotExist(err) {
		t.Errorf("the disk of a deleted session got a list: %v", err)
	}
	// A list that differs from the profile shows the next start keeps it.
	slices.Reverse(want)
	if err := writeStateDirs(disk, want); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.recordStateDiskDirs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if dirs, err := readStateDirs(disk); err != nil || !slices.Equal(dirs, want) {
		t.Errorf("the second start listed %q, %v, want %q kept", dirs, err, want)
	}
	mounts, err := e.sched.vmStateMounts(r.ID, false, e.member.ID, omp, "/root", map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mounts {
		if m.Kind == runtime.MountState && m.Subpath != strconv.Itoa(slices.Index(want, strings.TrimPrefix(m.ContainerPath, "/root/"))) {
			t.Errorf("state mount %+v, want it numbered by the disk's list %q", m, want)
		}
	}
}
