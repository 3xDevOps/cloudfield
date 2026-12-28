package scheduler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
)

// confine marks the sandbox of run now starting as confined, or not.
func (e *testEnv) confine(run domain.RunID, confined bool) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	if entry == nil {
		entry = &supervised{runID: run}
		e.sched.runs[run] = entry
	}
	entry.confined = carry.Confinement{Confined: confined}
}

func cacheMountOf(plan *EnvironmentPlan) runtime.Mount {
	for _, m := range plan.Mounts {
		if m.ContainerPath == "/cloudfield-cache" {
			return m
		}
	}
	return runtime.Mount{}
}

func TestConfinedStartEmptiesForgeTokens(t *testing.T) {
	t.Parallel()
	secrets := secretstore.New(t.TempDir())
	e := newTestEnv(t, func(cfg *Config) { cfg.Secrets = secrets })
	ctx := t.Context()
	token := "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up")))[:36]
	e.ws.Environment.Variables = map[string]string{"GITHUB_TOKEN": "made-up", "PLAIN": "kept"}
	if err := e.db.UpdateWorkspace(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Put(e.ws.ID, map[string]string{"NPM_TOKEN": token}); err != nil {
		t.Fatal(err)
	}
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, ".config", "gh", "hosts.yml"), []byte("github.com:\n    user: made-up\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, confined := range []bool{true, false} {
		run := &domain.Run{ID: domain.RunID(fmt.Sprintf("run-confined-%v", confined)), MemberID: e.member.ID, Permission: domain.PermissionDefault}
		e.confine(run.ID, confined)
		plan, err := e.sched.BuildEnvironmentPlan(ctx, run, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
		if err != nil {
			t.Fatalf("confined %v: %v", confined, err)
		}
		if plan.Confined != confined {
			t.Errorf("plan confined = %v, want %v", plan.Confined, confined)
		}
		homeMount := plan.Mounts[0]
		if !confined {
			if plan.Env["GITHUB_TOKEN"] != "made-up" || plan.Env["NPM_TOKEN"] != token || homeMount.Overlay != "" || homeMount.HostPath != home || plan.Emptied != nil {
				t.Errorf("an unconfined start changed its view: env %v, home %+v, emptied %v", plan.Env, homeMount, plan.Emptied)
			}
			continue
		}
		// Set, and empty: an image's ENV cannot supply one that is absent.
		// The signing agent and the home's own .gitconfig are set over them.
		if got := plan.Env["GIT_CONFIG_GLOBAL"]; got != path.Join(plan.Home, ".gitconfig") {
			t.Errorf("GIT_CONFIG_GLOBAL = %q, want the home's .gitconfig", got)
		}
		for _, name := range carry.ForgeTokenVariables {
			if name == "SSH_AUTH_SOCK" || name == "GIT_CONFIG_GLOBAL" {
				continue
			}
			if value, set := plan.Env[name]; !set || value != "" {
				t.Errorf("%s = %q, set %v; want set empty", name, value, set)
			}
		}
		if plan.Env["NPM_TOKEN"] != "" || plan.Env["PLAIN"] != "kept" {
			t.Errorf("NPM_TOKEN = %q, PLAIN = %q", plan.Env["NPM_TOKEN"], plan.Env["PLAIN"])
		}
		if want := []string{"GITHUB_TOKEN", "NPM_TOKEN"}; !slices.Equal(plan.Emptied, want) {
			t.Errorf("emptied = %v, want %v", plan.Emptied, want)
		}
		if homeMount.Overlay == "" || homeMount.HostPath == home {
			t.Errorf("home mount = %+v, want an overlay over an empty directory", homeMount)
		}
	}
}

// confinableEnv is releaseEnv with the egress proxy a confined start runs
// behind.
func confinableEnv(t *testing.T) *testEnv {
	t.Helper()
	return newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
	})
}

func TestConfinedCheckoutOriginIsTheEndpoint(t *testing.T) {
	t.Parallel()
	e := confinableEnv(t)
	ctx := t.Context()
	e.ws.Origin = "https://github.com/example/project.git"
	if err := e.db.UpdateWorkspace(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	extra := &domain.Workspace{Name: "extra", BaseBranch: "main", Origin: "https://github.com/example/extra.git"}
	if err := e.db.CreateWorkspace(ctx, extra); err != nil {
		t.Fatal(err)
	}

	t.Run("create", func(t *testing.T) {
		run := &domain.Run{ID: "run-create", BaseCommit: testBaseCommit, BaseBranch: "main",
			Extras: []domain.RunRepo{{WorkspaceID: extra.ID, Name: "extra", Key: "run-create-extra", BaseCommit: testBaseCommit, BaseBranch: "main"}}}
		e.confine(run.ID, true)
		if _, _, err := e.sched.createCheckouts(ctx, run, e.ws, ""); err != nil {
			t.Fatal(err)
		}
		if got := e.git.originFor(run.ID); got != carry.OriginURL(e.ws.ID) {
			t.Errorf("primary origin = %q, want the endpoint", got)
		}
		if got := e.git.originFor("run-create-extra"); got != carry.OriginURL(extra.ID) {
			t.Errorf("extra origin = %q, want the endpoint", got)
		}
	})

	t.Run("reopen", func(t *testing.T) {
		sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeTimeline}}})
		if err != nil {
			t.Fatal(err)
		}
		run := e.idleSession(t)
		if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		e.waitReleased(t, run.ID)
		e.confine(run.ID, true)
		if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitAwake(t, e.sched, run.ID)
		e.git.mu.Lock()
		origins := e.git.reopenOrigins
		e.git.mu.Unlock()
		if origins[e.ws.ID] != carry.OriginURL(e.ws.ID) {
			t.Errorf("reopen origins = %v, want the endpoint", origins)
		}
		for {
			ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote)
			if msg := ev.Payload.(events.TimelinePayload).Message; strings.HasPrefix(msg, "Carried: this session started without your GitHub login.") {
				break
			}
		}
		spec := e.container(t, run.ID).spec
		if spec.Mounts[0].Overlay == "" || filepath.Base(spec.Mounts[0].HostPath) != carriedEmptyDirName {
			t.Errorf("the confined sandbox's home = %+v, want an overlay over an empty directory", spec.Mounts[0])
		}
	})
}

func TestUnconfinedStartAfterConfinedRestoresOrigin(t *testing.T) {
	t.Parallel()
	e := confinableEnv(t)
	ctx := t.Context()
	e.ws.Origin = "https://github.com/example/project.git"
	if err := e.db.UpdateWorkspace(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	run := e.idleSession(t)
	for _, confined := range []bool{true, false} {
		if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		e.waitReleased(t, run.ID)
		e.confine(run.ID, confined)
		if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitAwake(t, e.sched, run.ID)
		e.git.mu.Lock()
		got := e.git.reopenOrigins[e.ws.ID]
		e.git.mu.Unlock()
		want := carry.Origin(e.ws, confined)
		if got != want {
			t.Errorf("confined %v: origin = %q, want %q", confined, got, want)
		}
		if home := e.container(t, run.ID).spec.Mounts[0]; (filepath.Base(home.HostPath) == carriedEmptyDirName) != confined {
			t.Errorf("confined %v: home mount = %+v", confined, home)
		}
		if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	}
}

// TestUnconfinedReopenAfterConfinedRestoresKeptOrigin holds that a reopen
// that starts unconfined after a confined sandbox of the same session asks
// for its kept checkout's origin back, and a session never carried asks
// for nothing.
func TestUnconfinedReopenAfterConfinedRestoresKeptOrigin(t *testing.T) {
	t.Parallel()
	confiner := &fakeConfiner{}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
		cfg.Carry = confiner
	})
	ctx := t.Context()
	e.ws.Origin = "https://github.com/example/project.git"
	if err := e.db.UpdateWorkspace(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	run := e.idleSession(t)
	reopen := func(confined bool) (string, bool) {
		t.Helper()
		if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		e.waitReleased(t, run.ID)
		confiner.set(confined, nil)
		if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitAwake(t, e.sched, run.ID)
		e.git.mu.Lock()
		origin, carried := e.git.reopenOrigins[e.ws.ID], e.git.reopenCarried
		e.git.mu.Unlock()
		if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		return origin, carried
	}
	if origin, carried := reopen(false); carried || origin != e.ws.Origin {
		t.Fatalf("reopen of a session never carried: origin %q, carried %v; want %q and not carried", origin, carried, e.ws.Origin)
	}
	if origin, carried := reopen(true); !carried || origin != carry.Origin(e.ws, true) {
		t.Fatalf("confined reopen: origin %q, carried %v; want the endpoint and carried", origin, carried)
	}
	e.git.mu.Lock()
	confinedAfter := e.git.resetAfter
	e.git.resetRemoved = map[domain.RunID]guest.Reset{run.ID: {Removed: []string{"core.hookspath", ".git/hooks/pre-commit"}}}
	e.git.mu.Unlock()
	if confinedAfter != "" {
		t.Fatalf("the confined reopen asked for a reset after %q", confinedAfter)
	}
	sub := e.subscribe(t)
	if origin, carried := reopen(false); !carried || origin != e.ws.Origin {
		t.Fatalf("unconfined reopen after a confined one: origin %q, carried %v; want %q and carried", origin, carried, e.ws.Origin)
	}
	e.git.mu.Lock()
	resetAfter := e.git.resetAfter
	e.git.mu.Unlock()
	if confined := confiner.records()[len(confiner.records())-2]; resetAfter != string(confined.Sandbox)+"@"+strconv.FormatInt(confined.StartedAt.UnixNano(), 10) {
		t.Errorf("the unconfined reopen asked for a reset after %q, want the confined sandbox", resetAfter)
	}
	reopen(false)
	const last = "the test's last note"
	e.sched.publishTimeline(ctx, e.ws.ID, run.ID, "", events.TimelineNote, last)
	var notes []string
	for {
		msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if msg == last {
			break
		}
		if strings.HasPrefix(msg, "Removed from this session's git settings") {
			notes = append(notes, msg)
		}
	}
	if want := []string{"Removed from this session's git settings after its carried sandbox: core.hookspath; .git/hooks/pre-commit."}; !slices.Equal(notes, want) {
		t.Errorf("notes = %q, want %q", notes, want)
	}
}

func TestCarriedCachePoolOnlyInConfinedSandboxes(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	other := &domain.Workspace{Name: "other", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	pool := func(ws *domain.Workspace, run domain.RunID, confined bool, purpose EnvironmentPurpose) string {
		t.Helper()
		var r *domain.Run
		if purpose == EnvironmentPurposeRun {
			r = &domain.Run{ID: run, MemberID: e.member.ID, Permission: domain.PermissionDefault}
			e.confine(run, confined)
		}
		plan, err := e.sched.BuildEnvironmentPlan(ctx, r, ws, e.member, harness.Profile{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		m := cacheMountOf(plan)
		return filepath.Base(filepath.Dir(m.HostPath))
	}
	carried := memberhome.CarriedCachePool(e.ws.ID)
	if a, b := pool(e.ws, "run-a", true, EnvironmentPurposeRun), pool(e.ws, "run-b", true, EnvironmentPurposeRun); a != carried || b != carried {
		t.Errorf("two confined sessions mount %q and %q, want both %q", a, b, carried)
	}
	if got := pool(e.ws, "run-c", false, EnvironmentPurposeRun); got != memberhome.CachePoolRuns {
		t.Errorf("an unconfined session mounts %q, want %q", got, memberhome.CachePoolRuns)
	}
	if got := pool(nil, "", false, EnvironmentPurposeTerminal); got != memberhome.CachePoolTerminal {
		t.Errorf("a terminal mounts %q, want %q", got, memberhome.CachePoolTerminal)
	}
	if got := pool(other, "run-d", true, EnvironmentPurposeRun); got != memberhome.CarriedCachePool(other.ID) || got == carried {
		t.Errorf("a confined session in another workspace mounts %q, want its own pool", got)
	}
}

func TestCarriedPoolCountsInMemberCaches(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	homes := e.cfg.Homes
	pool := memberhome.CarriedCachePool(e.ws.ID)
	data, err := homes.CachePath(e.member.ID, pool)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(data, "built"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	infos, err := homes.ListCaches()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(infos, func(i memberhome.CacheInfo) bool { return i.Member == e.member.ID && i.Pool == pool }) {
		t.Errorf("caches = %+v, want the carried pool listed", infos)
	}
	sizes, err := disk.MeasureCachePools(homes.CacheRoot())
	if err != nil {
		t.Fatal(err)
	}
	if sizes[cacheKey(e.member.ID, pool)] == 0 {
		t.Errorf("measured pools = %v, want the carried pool counted", sizes)
	}
	retentions, err := e.sched.CacheRetentions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := retentions[cacheKey(e.member.ID, pool)]; !ok {
		t.Errorf("retentions = %v, want the carried pool", retentions)
	}
	if err = homes.RemoveCache(ctx, e.member.ID, pool); err != nil {
		t.Fatalf("the sweep's removal of the carried pool: %v", err)
	}
	for _, bad := range []string{"carried-", "carried-../runs", "carried-.x", "other"} {
		if _, err := homes.CachePath(e.member.ID, bad); err == nil {
			t.Errorf("pool %q was admitted", bad)
		}
	}
}

// A confined sandbox's /tmp holds no path to its home overlay's layers.
func TestConfinedScratchExcludesHomeLayers(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	for _, permission := range []domain.Permission{domain.PermissionDefault, domain.PermissionRoot, domain.PermissionIsolated} {
		run := &domain.Run{ID: domain.RunID("run-" + string(permission)), MemberID: e.member.ID, Permission: permission}
		e.confine(run.ID, true)
		plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
		if err != nil {
			t.Fatalf("%s: %v", permission, err)
		}
		layers := plan.Mounts[0].Overlay
		if layers == "" {
			t.Fatalf("%s: the home is not an overlay", permission)
		}
		for _, m := range plan.Mounts {
			if m.ContainerPath != "/tmp" {
				continue
			}
			if rel, err := filepath.Rel(m.HostPath, layers); err == nil && !strings.HasPrefix(rel, "..") {
				t.Errorf("%s: /tmp is %s, which holds the overlay's layers at %s", permission, m.HostPath, layers)
			}
		}
	}
}

// A confined session VM that wakes gets its workspace's carried pool as the
// cache mount a later stop promotes to, never the member's runs pool.
func TestConfinedVMWakeKeepsTheCarriedCachePool(t *testing.T) {
	t.Parallel()
	homes := newCacheHomes(t)
	rt := &cachePathRuntime{}
	s := &Scheduler{cfg: Config{Homes: homes, Runtime: rt, StateDir: t.TempDir()}, runs: map[domain.RunID]*supervised{
		"run-carried": {runID: "run-carried", confined: carry.Confinement{Confined: true}},
	}}
	member := domain.MemberID("member")
	for _, run := range []*domain.Run{
		{ID: "run-carried", MemberID: member, WorkspaceID: "ws-1"},
		{ID: "run-plain", MemberID: member, WorkspaceID: "ws-1"},
	} {
		s.resupplyCacheMount(t.Context(), run, runtime.ID("vm-"+run.ID))
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	want := map[runtime.ID]string{
		"vm-run-carried": filepath.Join(homes.CacheRoot(), string(member), memberhome.CarriedCachePool("ws-1"), "data"),
		"vm-run-plain":   filepath.Join(homes.CacheRoot(), string(member), memberhome.CachePoolRuns, "data"),
	}
	if len(rt.calls) != len(want) {
		t.Fatalf("SetCacheMount calls = %+v", rt.calls)
	}
	for _, c := range rt.calls {
		if c.mount.HostPath != want[c.id] {
			t.Errorf("%s: cache mount %s, want %s", c.id, c.mount.HostPath, want[c.id])
		}
	}
}

// A server restart rebuilds a confined session's asleep sandbox from the
// stored confinement, so its wake and cache use keep the carried pool.
func TestConfinedVMWakeAfterRestartKeepsCarriedPool(t *testing.T) {
	t.Parallel()
	for name, unread := range map[string]bool{"stored row": false, "stored row unread": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			confiner := &fakeConfiner{}
			confiner.set(true, nil)
			e, _ := newACPEnv(t, func(cfg *Config) {
				cfg.RunSleepAfter = time.Nanosecond
				cfg.sleepAnyAgent = true
				cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
				cfg.Carry = confiner
			})
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			if !e.sched.sandboxConfined(run.ID) {
				t.Fatal("the session did not start confined")
			}
			if unread {
				confiner.mu.Lock()
				confiner.sandboxErr = errors.New("made-up store failure")
				confiner.mu.Unlock()
			}
			s2 := e.restartACP(t)
			if !s2.sandboxConfined(run.ID) {
				t.Fatal("the restart rebuilt the session's sandbox unconfined")
			}
			if got, want := s2.runCachePool(run.ID, e.ws.ID), memberhome.CarriedCachePool(e.ws.ID); got != want {
				t.Errorf("cache pool after the restart = %s, want %s", got, want)
			}
		})
	}
}

// A kept checkout whose own git configuration holds a credential, or a kept
// VM disk whose VM last started unconfined, gives its next confined start
// the reason checkout_credential.
func TestCarryReopenWithLocalGitAuthorization(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	checkout := func(config string) string {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	add := func(dir string, files ...string) string {
		for i := 0; i < len(files); i += 2 {
			file := filepath.Join(dir, ".git", files[i])
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(files[i+1]), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	plain := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://github.com/example/project.git\n"
	push := "[remote \"origin\"]\n\tpushurl = https://github.com/example/project.git\n"
	for _, tc := range []struct {
		name string
		kept gitengine.KeptRunCheckout
		want reason.Reason
	}{
		{"no checkout kept", gitengine.KeptRunCheckout{}, ""},
		{"plain configuration", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain)}, ""},
		{"authorization header", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain + "[http \"https://github.com/\"]\n\textraHeader = AUTHORIZATION: basic bWFkZS11cDptYWRlLXVw\n")}, reason.CheckoutCredential},
		{"URL with a password", gitengine.KeptRunCheckout{Kept: true, Path: checkout("[remote \"origin\"]\n\turl = https://made-up:made-up@github.com/example/project.git\n")}, reason.CheckoutCredential},
		{"credential helper", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain + "[credential]\n\thelper = !made-up-helper\n")}, reason.CheckoutCredential},
		{"push URL", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain + "[remote \"origin\"]\n\tpushurl = https://github.com/example/project.git\n")}, reason.CheckoutCredential},
		{"URL rewrite", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain + "[url \"https://github.com/\"]\n\tpushInsteadOf = http://git.cloudfield.internal/\n")}, reason.CheckoutCredential},
		{"push URL in the worktree configuration", gitengine.KeptRunCheckout{Kept: true, Path: add(checkout(plain+"[extensions]\n\tworktreeConfig = true\n"), "config.worktree", push)}, reason.CheckoutCredential},
		{"push URL in a conditional include", gitengine.KeptRunCheckout{Kept: true, Path: add(checkout(plain+"[includeIf \"onbranch:main\"]\n\tpath = more\n"), "more", push)}, reason.CheckoutCredential},
		{"push URL in a submodule", gitengine.KeptRunCheckout{Kept: true, Path: add(checkout(plain), "modules/a/HEAD", "ref: refs/heads/main\n", "modules/a/config", push)}, reason.CheckoutCredential},
		{"credential helper in a submodule", gitengine.KeptRunCheckout{Kept: true, Path: add(checkout(plain), "modules/a/HEAD", "ref: refs/heads/main\n", "modules/a/config", "[credential]\n\thelper = !made-up-helper\n")}, reason.CheckoutCredential},
		{"include outside the repository", gitengine.KeptRunCheckout{Kept: true, Path: checkout(plain + "[include]\n\tpath = ~/made-up\n")}, reason.CheckoutCredential},
		{"VM disk last started confined", gitengine.KeptRunCheckout{Kept: true, VM: true, Confined: true}, ""},
		{"VM disk last started unconfined", gitengine.KeptRunCheckout{Kept: true, VM: true}, reason.CheckoutCredential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := &domain.Run{ID: domain.RunID("run-" + strings.ReplaceAll(tc.name, " ", "-")), WorkspaceID: e.ws.ID, MemberID: e.member.ID}
			e.git.mu.Lock()
			if e.git.keptCheckouts == nil {
				e.git.keptCheckouts = map[domain.RunID]gitengine.KeptRunCheckout{}
			}
			e.git.keptCheckouts[run.ID] = tc.kept
			e.git.mu.Unlock()
			got, _, err := e.sched.viewReason(t.Context(), run, harness.Profile{})
			if err != nil || got != tc.want {
				t.Errorf("reason = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A push URL or URL rewrite in a kept checkout passes when the run's newest
// sandbox was confined, as the carried start drops it, and gives
// checkout_credential otherwise; a credential gives it either way.
func TestCarriedCheckoutRedirectPassesAfterAConfinedSandbox(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	confiner := &fakeConfiner{}
	e.sched.SetConfiner(confiner)
	config := func(text string) gitengine.KeptRunCheckout {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return gitengine.KeptRunCheckout{Kept: true, Path: dir}
	}
	origin := "[remote \"origin\"]\n\turl = http://git.cloudfield.internal/ws.git\n"
	redirect := config(origin + "\tpushurl = https://github.com/example/project.git\n[url \"https://github.com/\"]\n\tinsteadOf = http://git.cloudfield.internal/\n")
	credential := config(origin + "[http \"https://github.com/\"]\n\textraHeader = AUTHORIZATION: basic bWFkZS11cDptYWRlLXVw\n")
	for _, tc := range []struct {
		name     string
		kept     gitengine.KeptRunCheckout
		confined bool
		want     reason.Reason
	}{
		{"redirect after an ordinary sandbox", redirect, false, reason.CheckoutCredential},
		{"redirect after a confined sandbox", redirect, true, ""},
		{"credential after a confined sandbox", credential, true, reason.CheckoutCredential},
	} {
		run := &domain.Run{ID: domain.RunID("run-" + strings.ReplaceAll(tc.name, " ", "-")), WorkspaceID: e.ws.ID, MemberID: e.member.ID}
		if tc.confined {
			if err := confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: "sbx-1"}); err != nil {
				t.Fatal(err)
			}
		}
		e.git.mu.Lock()
		if e.git.keptCheckouts == nil {
			e.git.keptCheckouts = map[domain.RunID]gitengine.KeptRunCheckout{}
		}
		e.git.keptCheckouts[run.ID] = tc.kept
		e.git.mu.Unlock()
		if got, _, err := e.sched.viewReason(t.Context(), run, harness.Profile{}); got != tc.want || err != nil {
			t.Errorf("%s: reason = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

// TestResetAfterTellsRebuildsApart holds that two confined sandboxes of one
// run with the same runtime ID, as a VM session's are, ask for two resets,
// and a start after the same sandbox asks for the same one.
func TestResetAfterTellsRebuildsApart(t *testing.T) {
	t.Parallel()
	confiner := &fakeConfiner{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Carry = confiner })
	ctx := t.Context()
	const run = domain.RunID("run-vm")
	var keys []string
	for i := range 2 {
		start := time.Unix(1_700_000_000+int64(i), 0)
		if err := confiner.Record(ctx, run, carry.Confinement{Confined: true, Sandbox: "vm-run", StartedAt: start}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			key, err := e.sched.checkoutResetAfter(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			keys = append(keys, key)
		}
	}
	if keys[0] == "" || keys[0] != keys[1] || keys[2] != keys[3] || keys[0] == keys[2] {
		t.Errorf("reset keys %q; want one per sandbox, the same on a retry", keys)
	}
}

// TestResetNotesGiveEveryRestoreLineByCheckout holds that the notes on a
// reset give each checkout of the session its own notes, named by its
// path when there is more than one, with at most maxNamedLeftOut keys and
// paths and then a count, and every sentence of its reset, maxNamedLeftOut
// sentences to a note at most; a session with one checkout gets notes
// without a path.
func TestResetNotesGiveEveryRestoreLineByCheckout(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	run := &domain.Run{ID: "run-reset", WorkspaceID: e.ws.ID, Extras: []domain.RunRepo{{Key: "run-reset-lib", Path: "/workspace/lib"}}}
	var names []string
	for i := range 25 {
		names = append(names, "key"+strconv.Itoa(i))
	}
	var moved []string
	for i := range 33 {
		moved = append(moved, fmt.Sprintf("'tools/%d' was moved to '.git/cloudfield-set-aside-1/%d'; mv -- '.git/cloudfield-set-aside-1/%d' 'tools/%d' puts it back.", i, i+1, i+1, i))
	}
	e.git.mu.Lock()
	e.git.resetRemoved = map[domain.RunID]guest.Reset{
		run.ID:          {Removed: names[:3], Notes: []string{gitengine.LFSConfigChanged}},
		"run-reset-lib": {Removed: names, Notes: moved},
		"run-alone":     {Notes: moved[:2]},
	}
	e.git.mu.Unlock()
	e.sched.noteCheckoutReset(t.Context(), run)
	removed := "Removed from this session's git settings after its carried sandbox: "
	want := []string{
		"In /workspace: " + removed + strings.Join(names[:3], "; ") + ". " + gitengine.LFSConfigChanged,
		"In /workspace/lib: " + removed + strings.Join(names[:20], "; ") + "; and 5 more. " + strings.Join(moved[:19], " "),
		"In /workspace/lib: " + strings.Join(moved[19:], " "),
	}
	for _, w := range want {
		if note := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload); note.Message != w || !note.AgentNamed {
			t.Errorf("note\n%q, marked as naming the agent's choice %v\nwant\n%q, marked", note.Message, note.AgentNamed, w)
		}
	}
	e.sched.noteCheckoutReset(t.Context(), run)
	const last = "the test's last note"
	e.sched.publishTimeline(t.Context(), e.ws.ID, run.ID, "", events.TimelineNote, last)
	if next := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; next != last {
		t.Errorf("a second note on the same reset: %q", next)
	}

	alone := &domain.Run{ID: "run-alone", WorkspaceID: e.ws.ID}
	e.sched.noteCheckoutReset(t.Context(), alone)
	if note := waitTimelineEvent(t, sub, alone.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; note != strings.Join(moved[:2], " ") {
		t.Errorf("the note of a session with one checkout is %q, want its sentences alone", note)
	}
}

// TestResetNotesAreReadOnlyInTheCarryScope holds that a run outside the
// carry scope takes no reset of its checkouts, and one that started a
// sandbox confined takes it.
func TestResetNotesAreReadOnlyInTheCarryScope(t *testing.T) {
	t.Parallel()
	confiner := &fakeConfiner{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Carry = confiner })
	run := &domain.Run{ID: "run-ordinary", WorkspaceID: e.ws.ID}
	e.git.mu.Lock()
	e.git.resetRemoved = map[domain.RunID]guest.Reset{run.ID: {Removed: []string{"core.fsmonitor"}}}
	e.git.mu.Unlock()
	taken := func() bool {
		e.git.mu.Lock()
		defer e.git.mu.Unlock()
		_, left := e.git.resetRemoved[run.ID]
		return !left
	}
	e.sched.noteCheckoutReset(t.Context(), run)
	if taken() {
		t.Fatal("a run outside the carry scope took the reset of its checkout")
	}
	if err := confiner.Record(t.Context(), run.ID, carry.Confinement{Confined: true, Sandbox: "sbx-1"}); err != nil {
		t.Fatal(err)
	}
	e.sched.noteCheckoutReset(t.Context(), run)
	if !taken() {
		t.Error("a run that started a sandbox confined did not take the reset of its checkout")
	}
}
