package scheduler

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestBuildEnvironmentPlanMountsOnePersistentHomeFirst(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{
		Variables: map[string]string{"PATH": "/workspace/bin", "EXTRA": "yes"},
	}}
	member := &domain.Member{ID: "member"}
	for _, purpose := range []EnvironmentPurpose{EnvironmentPurposeRun, EnvironmentPurposeTerminal} {
		plan, planErr := s.BuildEnvironmentPlan(context.Background(), nil, ws, member, harness.Profile{}, purpose)
		if planErr != nil {
			t.Fatalf("BuildEnvironmentPlan(%q): %v", purpose, planErr)
		}
		wantMounts := 6
		if purpose == EnvironmentPurposeTerminal {
			wantMounts = 7
		}
		if len(plan.Mounts) != wantMounts {
			t.Fatalf("purpose %q mounts = %v, want home, its pinned logins and isolated cache mount", purpose, plan.Mounts)
		}
		home, homeErr := homes.Path(member.ID)
		if homeErr != nil {
			t.Fatalf("homes.Path: %v", homeErr)
		}
		want := runtime.Mount{HostPath: home, ContainerPath: "/root"}
		if plan.Mounts[0] != want {
			t.Fatalf("purpose %q home mount = %+v, want %+v", purpose, plan.Mounts[0], want)
		}
		pool := "runs"
		if purpose == EnvironmentPurposeTerminal {
			pool = "terminal"
		}
		cache := runtime.Mount{HostPath: filepath.Join(homes.CacheRoot(), string(member.ID), pool, "data"), ContainerPath: "/cloudfield-cache"}
		if purpose == EnvironmentPurposeRun {
			cache.Kind = runtime.MountCache
		}
		if plan.Mounts[4] != cache {
			t.Fatalf("purpose %q cache mount = %+v, want %+v", purpose, plan.Mounts[4], cache)
		}
		if plan.Env["GOCACHE"] != "/cloudfield-cache/go-build" || plan.Env["HOME"] != "/root" || plan.Env["PATH"] != "/root/.local/bin:/workspace/bin" {
			t.Fatalf("cache defaults changed persistent environment: %#v", plan.Env)
		}

	}
}

func TestBuildEnvironmentPlanAppliesThePermission(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
	ws := &domain.Workspace{ID: "ws"}
	member := &domain.Member{ID: "member"}
	for _, tc := range []struct {
		permission domain.Permission
		sudo       bool
	}{{domain.PermissionRoot, true}, {domain.PermissionDefault, false}, {domain.PermissionIsolated, false}} {
		run := &domain.Run{ID: domain.RunID("run-" + string(tc.permission)), Permission: tc.permission}
		plan, planErr := s.BuildEnvironmentPlan(context.Background(), run, ws, member, harness.Profile{}, EnvironmentPurposeRun)
		if planErr != nil {
			t.Fatalf("%s: %v", tc.permission, planErr)
		}
		if plan.User != unprivilegedUser || plan.Home != "/root" || plan.Sudo != tc.sudo {
			t.Fatalf("%s: user %q home %q sudo %v, want %q /root %v", tc.permission, plan.User, plan.Home, plan.Sudo, unprivilegedUser, tc.sudo)
		}
		isolated := tc.permission == domain.PermissionIsolated
		scratch := filepath.Join(s.scratchRoot(), string(run.ID))
		overlays := map[string]string{}
		var tmp string
		for _, m := range plan.Mounts {
			if m.Overlay != "" {
				overlays[m.ContainerPath] = m.Overlay
			}
			if m.ContainerPath == "/tmp" {
				tmp = m.HostPath
			}
		}
		wantTmp, wantOverlays := scratch, map[string]string{}
		if isolated {
			wantTmp = filepath.Join(scratch, "tmp")
			wantOverlays = map[string]string{"/root": filepath.Join(scratch, "home"), "/cloudfield-cache": filepath.Join(scratch, "cache")}
		}
		if plan.Egress != isolated || tmp != wantTmp || !maps.Equal(overlays, wantOverlays) {
			t.Fatalf("%s: egress %v, /tmp from %q, overlays %v; want egress %v, /tmp from %q, overlays %v", tc.permission, plan.Egress, tmp, overlays, isolated, wantTmp, wantOverlays)
		}
		// An isolated run's renames stay in its overlay, so the account
		// config path is pinned only outside one.
		if _, pinned := mountFor(runtime.Spec{Mounts: plan.Mounts}, "/root/.claude/.claude.json"); pinned == isolated {
			t.Fatalf("%s: account config path pinned = %v, want %v", tc.permission, pinned, !isolated)
		}
	}
	terminal, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if terminal.User != unprivilegedUser || !terminal.Sudo {
		t.Fatalf("terminal user %q sudo %v, want %q with sudo", terminal.User, terminal.Sudo, unprivilegedUser)
	}
}

// An isolated run's agent refreshes its login in the member's real home, not
// in the throwaway copy.
func TestBuildEnvironmentPlanKeepsAnIsolatedLoginReal(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
	member := &domain.Member{ID: "member"}
	homePath, err := homes.Path(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(homePath, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(homePath, ".codex", "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	codex, ok := harness.Lookup("codex")
	if !ok {
		t.Fatal("no codex profile")
	}
	run := &domain.Run{ID: "run-iso", Permission: domain.PermissionIsolated}
	plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, codex, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	want := runtime.Mount{HostPath: homePath, Subpath: ".codex/auth.json", ContainerPath: "/root/.codex/auth.json"}
	if !slices.Contains(plan.Mounts, want) {
		t.Fatalf("mounts = %+v, want the real %+v over the copy", plan.Mounts, want)
	}
}

func TestBuildEnvironmentPlanRefusesAnIsolatedRunOnASharedLoginDirectory(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}}
	ownerHome, err := homes.Path("owner")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(ownerHome, ".omp", "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	omp, ok := harness.Lookup("omp")
	if !ok {
		t.Fatal("no omp profile")
	}
	run := &domain.Run{ID: "run-iso", Permission: domain.PermissionIsolated, AccountMemberID: "owner"}
	_, err = s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, &domain.Member{ID: "member"}, omp, EnvironmentPurposeRun)
	if !errors.Is(err, errForeignAccount) {
		t.Fatalf("err = %v, want the refusal", err)
	}
}

// Runs and the environment terminal both reach the member's signing agent,// Runs and the environment terminal both reach the member's signing agent,
// over a workspace that sets SSH_AUTH_SOCK itself.
func TestBuildEnvironmentPlanMountsTheSigningAgent(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := Config{StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir()}
	withSigning(t)(&cfg)
	s := &Scheduler{cfg: cfg}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{
		Variables: map[string]string{"SSH_AUTH_SOCK": "/tmp/workspace-agent.sock"},
	}}
	member := &domain.Member{ID: "member"}
	for _, purpose := range []EnvironmentPurpose{EnvironmentPurposeRun, EnvironmentPurposeTerminal} {
		plan, planErr := s.BuildEnvironmentPlan(t.Context(), nil, ws, member, harness.Profile{}, purpose)
		if planErr != nil {
			t.Fatalf("BuildEnvironmentPlan(%q): %v", purpose, planErr)
		}
		if got := plan.Env["SSH_AUTH_SOCK"]; got != coordtransport.SigningSocketPath {
			t.Errorf("purpose %q SSH_AUTH_SOCK = %q, want %q", purpose, got, coordtransport.SigningSocketPath)
		}
		i := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.SigningMountDir })
		if i < 0 || !plan.Mounts[i].ReadOnly {
			t.Fatalf("purpose %q mounts = %+v, want the agent directory read-only at %s", purpose, plan.Mounts, coordtransport.SigningMountDir)
		}
		if _, statErr := os.Stat(filepath.Join(plan.Mounts[i].HostPath, "agent.sock")); statErr != nil {
			t.Errorf("purpose %q agent socket: %v", purpose, statErr)
		}
	}
}

func TestBuildEnvironmentPlanUsesStandardImageAndToolsFirstPath(t *testing.T) {
	t.Parallel()
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest"}}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{
		Variables: map[string]string{"PATH": "/workspace/bin", "EXTRA": "yes"},
	}}
	member := &domain.Member{ID: "member"}
	plan, err := s.BuildEnvironmentPlan(context.Background(), nil, ws, member, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Image != "standard:latest" {
		t.Fatalf("image = %q, want standard:latest", plan.Image)
	}
	if plan.Env["PATH"] != "/root/.local/bin:/workspace/bin" {
		t.Fatalf("PATH = %q, want tools first", plan.Env["PATH"])
	}
	if plan.Env["EXTRA"] != "yes" || plan.Env["HOME"] != "/root" {
		t.Fatalf("environment = %#v", plan.Env)
	}
}
func TestBuildEnvironmentPlanUsesSavedMemberImage(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.StandardImage = "standard:latest" })
	const saved = "cloudfield/member-saved:123"
	e.member.Image = saved
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, saved); err != nil {
		t.Fatalf("UpdateMemberImage: %v", err)
	}
	e.rt.images = map[string]string{saved: "saved"}
	for _, purpose := range []EnvironmentPurpose{EnvironmentPurposeRun, EnvironmentPurposeTerminal} {
		plan, err := e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member, harness.Profile{}, purpose)
		if err != nil {
			t.Fatalf("BuildEnvironmentPlan(%q): %v", purpose, err)
		}
		if plan.Image != saved {
			t.Fatalf("purpose %q image = %q, want %q", purpose, plan.Image, saved)
		}
	}
}

func TestBuildEnvironmentPlanReadsRowAndSecretsAsOneChange(t *testing.T) {
	t.Parallel()
	secrets := secretstore.New(t.TempDir())
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StandardImage = "standard:latest"
		cfg.Secrets = secrets
	})
	if err := secrets.Put(e.ws.ID, map[string]string{"API_TOKEN": "as-a-secret"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// What a launch read before API_TOKEN turned plain.
	stale := *e.ws
	e.ws.Environment.Variables = map[string]string{"API_TOKEN": "now-plain"}
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	if err := secrets.Put(e.ws.ID, nil); err != nil {
		t.Fatalf("Put: %v", err)
	}
	build := func() (*EnvironmentPlan, error) {
		return e.sched.BuildEnvironmentPlan(t.Context(), nil, &stale, e.member, harness.Profile{}, EnvironmentPurposeRun)
	}
	plan, err := build()
	if err != nil || plan.Env["API_TOKEN"] != "now-plain" || len(plan.SecretEnv) != 0 {
		t.Fatalf("plan = %+v, %v, want API_TOKEN as the plain variable it became", plan, err)
	}

	// A change that has written one of the two holds the launch back.
	secrets.Lock()
	built := make(chan error, 1)
	go func() {
		_, err := build()
		built <- err
	}()
	select {
	case err := <-built:
		t.Fatalf("plan built during an environment change: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	secrets.Unlock()
	if err := <-built; err != nil {
		t.Fatalf("plan after the change: %v", err)
	}
}

func TestBuildEnvironmentPlanRejectsMissingSavedMemberImage(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.StandardImage = "standard:latest" })
	const saved = "cloudfield/member-missing:123"
	e.member.Image = saved
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, saved); err != nil {
		t.Fatalf("UpdateMemberImage: %v", err)
	}
	_, err := e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
	if err == nil || !strings.Contains(err.Error(), "cloudfield env reset") || !strings.Contains(err.Error(), saved) {
		t.Fatalf("missing image error = %v, want saved tag and reset command", err)
	}
}

// A harness's fixed launch requirement reaches the container and outranks
// a workspace variable: claude refuses --dangerously-skip-permissions as
// root unless IS_SANDBOX declares the container a sandbox, so a workspace
// that unsets it would leave the agent unable to start. Only runs carry a
// harness; the environment terminal passes an empty profile and gets none
// of this.
func TestBuildEnvironmentPlanAppliesHarnessLaunchEnv(t *testing.T) {
	t.Parallel()
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest"}}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{
		Variables: map[string]string{"IS_SANDBOX": "0"},
	}}
	claude, ok := harness.Lookup("claude")
	if !ok {
		t.Fatal("claude is not in the registry")
	}
	plan, err := s.BuildEnvironmentPlan(context.Background(), nil, ws, &domain.Member{ID: "member"}, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatalf("BuildEnvironmentPlan: %v", err)
	}
	if plan.Env["IS_SANDBOX"] != "1" {
		t.Fatalf("IS_SANDBOX = %q, want 1", plan.Env["IS_SANDBOX"])
	}
}

func TestApplyInstallEnvironmentKeepsExplicitPrefixes(t *testing.T) {
	t.Parallel()
	env := map[string]string{}
	applyInstallEnvironment(env, "/home/dev", nil)
	if env["NPM_CONFIG_PREFIX"] != "/home/dev/.local" || env["CARGO_INSTALL_ROOT"] != "/home/dev/.local" {
		t.Fatalf("defaults = %v, want both under /home/dev/.local", env)
	}
	env = map[string]string{"npm_config_prefix": "/opt/npm", "CARGO_INSTALL_ROOT": "/opt/cargo"}
	applyInstallEnvironment(env, "/home/dev", nil)
	if _, added := env["NPM_CONFIG_PREFIX"]; added || env["npm_config_prefix"] != "/opt/npm" || env["CARGO_INSTALL_ROOT"] != "/opt/cargo" {
		t.Fatalf("explicit settings = %v, want them unchanged", env)
	}
}

// The session's config copy is written only into a regular file in its
// directory: never through a link, into a FIFO, or out of the directory.
func TestWriteFileInRefusesAnythingButARegularFile(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link", "fifo", "../victim"} {
		if err := writeFileIn(dir, name, []byte("{}")); err == nil {
			t.Errorf("writeFileIn(%q) = nil, want an error", name)
		}
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "host" {
		t.Fatalf("file outside the directory = %q, %v; want it untouched", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("a longer old state"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config", "new"} {
		if err := writeFileIn(dir, name, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != "{}" {
			t.Fatalf("%s = %q, %v; want {}", name, got, err)
		}
	}
}

func TestSessionVariablesOverrideWorkspaceAndImageDefaults(t *testing.T) {
	variables := map[string]string{}
	for _, name := range coordtransport.SessionEnv {
		variables[name] = "workspace"
	}
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Runtime: newFakeRuntime()}}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{Variables: variables}}
	plan, err := s.BuildEnvironmentPlan(t.Context(), nil, ws, &domain.Member{ID: "member"}, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := "fixed"
	env := maps.Clone(plan.Env)
	env[coordtransport.RunIDEnv], env[coordtransport.WorkspaceIDEnv], env[coordtransport.RoleCardEnv] = "run-1", "ws", "1"
	id, err := s.createContainer(t.Context(), runtime.Spec{Name: "n", Image: "standard:latest", Command: []string{"true"}, Env: env, Fingerprint: fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	created := s.cfg.Runtime.(*fakeRuntime).containers[id].spec
	if created.Fingerprint != fingerprint {
		t.Errorf("createContainer changed the fingerprint to %q", created.Fingerprint)
	}
	for _, name := range coordtransport.SessionEnv {
		if created.Env[name] != env[name] || created.Env[name] == "workspace" {
			t.Errorf("%s = %q, want %q", name, created.Env[name], env[name])
		}
	}
	checkSessionFlags(t, created.Env)
}

func checkSessionFlags(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range coordtransport.SessionEnv {
		if _, ok := env[name]; !ok {
			t.Errorf("missing %s leaves the image's value in effect", name)
		}
	}
}

func TestSessionVariablesReadWhatTheLastWriterMeant(t *testing.T) {
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest", Runtime: newFakeRuntime()}}
	create := func(env map[string]string) map[string]string {
		id, err := s.createContainer(t.Context(), runtime.Spec{Name: "n", Image: "standard:latest", Command: []string{"true"}, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		return s.cfg.Runtime.(*fakeRuntime).containers[id].spec.Env
	}
	standard := create(map[string]string{coordtransport.RunIDEnv: "run-1", coordtransport.RoleCardEnv: "1", coordtransport.WakeEnv: "1", coordtransport.ManagedHooksEnv: "1"})
	enhanced := create(map[string]string{coordtransport.RunIDEnv: "run-1", coordtransport.EnhancedEnv: "1"})
	over := func(env map[string]string, kvs ...string) map[string]string {
		env = maps.Clone(env)
		for _, kv := range kvs {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		return env
	}
	shell := func(env map[string]string, script string) map[string]string {
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("run %q: %v", script, err)
		}
		got := map[string]string{}
		for line := range strings.Lines(string(out)) {
			if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
				got[k] = v
			}
		}
		return got
	}
	toStandard := shell(enhanced, string(nextCommand("n", "", []string{"env"}, map[string]string{coordtransport.WakeEnv: "1", coordtransport.ManagedHooksEnv: "1"})))
	for _, tc := range []struct {
		what    string
		process map[string]string
		want    map[string]string
	}{
		{"the SessionStart hook in a fresh Standard session", standard, map[string]string{coordtransport.RoleCardEnv: "1", coordtransport.WakeEnv: "1", coordtransport.ManagedHooksEnv: "1", coordtransport.EnhancedEnv: ""}},
		{"this server's MCP entry without a system prompt", over(standard, coordtransport.RoleCardEnv+"="), map[string]string{coordtransport.RoleCardEnv: ""}},
		{"this server's MCP entry with a system prompt", over(enhanced, coordtransport.RoleCardEnv+"=1"), map[string]string{coordtransport.RoleCardEnv: "1"}},
		{"this server's adapter after a switch to Enhanced", over(standard, enhancedExecEnv...), map[string]string{coordtransport.EnhancedEnv: "1"}},
		{"this server's switch of an Enhanced session to Standard", toStandard, map[string]string{coordtransport.EnhancedEnv: "", coordtransport.WakeEnv: "1", coordtransport.ManagedHooksEnv: "1"}},
	} {
		for name, want := range tc.want {
			if got := tc.process[name]; got != want {
				t.Errorf("%s: %s reads %q, want %q", tc.what, name, got, want)
			}
		}
	}
}

func TestServerOnlyEnvironmentComesFromTheServer(t *testing.T) {
	t.Parallel()
	secrets := secretstore.New(t.TempDir())
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StandardImage = "standard:latest"
		cfg.Secrets = secrets
	})
	variables, saved := map[string]string{"NODE_ENV": "test"}, map[string]string{"API_TOKEN": "kept"}
	for _, name := range coordtransport.SessionEnv {
		variables[name], saved[name] = "workspace", "secret"
	}
	e.ws.Environment.Variables = variables
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Put(e.ws.ID, saved); err != nil {
		t.Fatal(err)
	}
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), nil, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Env["NODE_ENV"] != "test" || plan.Env["API_TOKEN"] != "kept" || !slices.Equal(plan.SecretEnv, []string{"API_TOKEN"}) {
		t.Errorf("plan NODE_ENV %q, API_TOKEN %q, secrets %v; want the workspace's other variable and secret", plan.Env["NODE_ENV"], plan.Env["API_TOKEN"], plan.SecretEnv)
	}
	run := &domain.Run{ID: "run-standard", WorkspaceID: e.ws.ID, Mode: domain.LaunchTUI}
	spec := e.sched.containerSpec(run, e.member, []string{"agent"}, plan, domain.RunLimits{})
	id, err := e.sched.createContainer(t.Context(), runtime.Spec{Name: "n", Image: spec.Image, Command: spec.Command, Env: spec.Env})
	if err != nil {
		t.Fatal(err)
	}
	created := e.rt.containers[id].spec.Env
	for _, name := range coordtransport.SessionEnv {
		if v := created[name]; v == "workspace" || v == "secret" {
			t.Errorf("a Standard session's %s = %q, from the workspace", name, v)
		}
	}
	if v, ok := created[coordtransport.EnhancedEnv]; !ok || v != "" {
		t.Errorf("a Standard session's %s = %q (set %v), want explicitly empty", coordtransport.EnhancedEnv, v, ok)
	}
	if created[coordtransport.RunIDEnv] != string(run.ID) {
		t.Errorf("%s = %q, want %s", coordtransport.RunIDEnv, created[coordtransport.RunIDEnv], run.ID)
	}
}

func TestTerminalPlanHasNoSessionFlags(t *testing.T) {
	s := &Scheduler{cfg: Config{StandardImage: "standard:latest"}}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{Variables: map[string]string{"EXTRA": "yes"}}}
	plan, err := s.BuildEnvironmentPlan(t.Context(), nil, ws, &domain.Member{ID: "member"}, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range coordtransport.SessionEnv {
		if _, ok := plan.Env[key]; ok {
			t.Errorf("terminal plan carries %s, which changes every kept terminal's fingerprint", key)
		}
	}
}

func TestTerminalFingerprintHasNoServerBinaryMount(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	st, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	c, err := e.rt.get(runtime.ID(st.ContainerID))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mountFor(c.spec, coordtransport.CLIPath); !ok {
		t.Fatalf("terminal mounts %+v lack the coordination CLI, so coordination is not on", c.spec.Mounts)
	}
	if _, ok := mountFor(c.spec, coordtransport.BinaryPath); ok {
		t.Errorf("terminal mounts %s, which changes every kept terminal's fingerprint", coordtransport.BinaryPath)
	}
}

// Every container the scheduler makes goes through createContainer, the
// only Create call in the package's code, whatever the runtime is named.
func TestContainersAreCreatedThroughCreateContainer(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(data), ".Create("); n > 0 && (f != "environment.go" || n != 1) {
			t.Errorf("%s calls Create %d times; create containers with s.createContainer", f, n)
		}
	}
}
