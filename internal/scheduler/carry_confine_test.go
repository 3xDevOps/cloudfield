package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// fakeConfiner confines every session started while on is set.
type fakeConfiner struct {
	mu       sync.Mutex
	on       bool
	err      error
	decided  int
	recorded []carry.Confinement
	newest   map[domain.RunID]carry.Confinement
	// sandboxErr fails Sandbox.
	sandboxErr error
	// scoped holds the runs Record saw start confined.
	scoped map[domain.RunID]bool
}

func (f *fakeConfiner) set(on bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on, f.err = on, err
}

func (f *fakeConfiner) Confine(context.Context, *domain.Run, *domain.Workspace, carry.Facts) (carry.Confinement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decided++
	if f.err != nil || !f.on {
		return carry.Confinement{}, f.err
	}
	return carry.Confinement{Confined: true, Forge: []string{"github.com", "*.github.com"}}, nil
}

// Record keeps decisions as carry.Confiner does: an unmarked decision only
// over the run's marked newest one.
func (f *fakeConfiner) Record(_ context.Context, run domain.RunID, c carry.Confinement) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	marked := func(c carry.Confinement) bool { return c.Confined || c.Reason != "" }
	if newest, ok := f.newest[run]; !marked(c) && (!ok || !marked(newest)) {
		return nil
	}
	if f.newest == nil {
		f.newest = map[domain.RunID]carry.Confinement{}
	}
	if c.StartedAt.IsZero() {
		c.StartedAt = time.Now()
	}
	f.newest[run] = c
	f.recorded = append(f.recorded, c)
	if c.Confined {
		if f.scoped == nil {
			f.scoped = map[domain.RunID]bool{}
		}
		f.scoped[run] = true
	}
	return nil
}

func (f *fakeConfiner) Wanted(context.Context, *domain.Run) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on, f.err
}

func (f *fakeConfiner) EverMarked(_ context.Context, run domain.RunID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.newest[run]
	return ok, nil
}

func (f *fakeConfiner) Sandbox(_ context.Context, run domain.RunID) (carry.Confinement, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sandboxErr != nil {
		return carry.Confinement{}, false, f.sandboxErr
	}
	c := f.newest[run]
	return c, c.Confined, nil
}

func (f *fakeConfiner) InScope(run domain.RunID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scoped[run]
}

func (f *fakeConfiner) records() []carry.Confinement {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]carry.Confinement(nil), f.recorded...)
}

func (f *fakeConfiner) decisions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.decided
}

type marksOf map[domain.RunID]bool

func (m marksOf) Marked(_ context.Context, run domain.RunID) (bool, error) { return m[run], nil }

type noLFS struct{}

func (noLFS) UsesLFS(context.Context, domain.WorkspaceID, string) (bool, error) { return false, nil }

type noCI struct{}

func (noCI) CheckMode(context.Context, string, domain.WorkspaceID, string, domain.MemberID) (carry.Mode, reason.Reason, error) {
	return carry.ModeConfined, "", nil
}

type noForge struct{}

func (noForge) DefaultBranch(context.Context, domain.MemberID, string) (string, error) {
	return "", nil
}

func confinerOver(db *store.DB, marks marksOf) *carry.Confiner {
	return carry.NewConfiner(carry.NewService(db, marks, nil), db, noLFS{}, noForge{}, noCI{})
}

// carryPlanScheduler plans sessions with the real carry decision over a
// store, marking the runs in marks.
func carryPlanScheduler(t *testing.T, marks marksOf) (*Scheduler, *store.DB) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Scheduler{runs: make(map[domain.RunID]*supervised), cfg: Config{
		StandardImage: "standard:latest", Homes: homes, Store: db, StateDir: t.TempDir(),
		Egress: fakeEgress{}, Git: newFakeGit(t.TempDir()), Carry: confinerOver(db, marks),
	}}, db
}

// startPlan decides run's confinement as a sandbox start does, then plans
// its sandbox.
func startPlan(t *testing.T, s *Scheduler, run *domain.Run, ws *domain.Workspace, member *domain.Member) (*EnvironmentPlan, carry.Confinement) {
	t.Helper()
	entry := &supervised{runID: run.ID}
	s.mu.Lock()
	s.runs[run.ID] = entry
	s.mu.Unlock()
	if err := s.decideConfinement(t.Context(), entry, run, ws, member); err != nil {
		t.Fatal(err)
	}
	plan, err := s.BuildEnvironmentPlan(t.Context(), run, ws, member, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	return plan, s.confinementOf(run.ID)
}

// TestUncarriedEnvironmentPlanUnchanged holds that a session with no mark
// gets the plan it gets with no confinement wired in.
func TestUncarriedEnvironmentPlanUnchanged(t *testing.T) {
	t.Parallel()
	s, _ := carryPlanScheduler(t, nil)
	bare := &Scheduler{runs: make(map[domain.RunID]*supervised), cfg: s.cfg}
	bare.cfg.Carry = nil
	ws := &domain.Workspace{ID: "ws", Origin: "https://github.com/acme/app.git"}
	member := &domain.Member{ID: "member"}
	for _, permission := range []domain.Permission{domain.PermissionRoot, domain.PermissionDefault, domain.PermissionIsolated} {
		run := &domain.Run{ID: domain.RunID("run-" + string(permission)), WorkspaceID: ws.ID, Permission: permission, Branch: "cloudfield/fix"}
		want, _ := startPlan(t, bare, run, ws, member)
		got, _ := startPlan(t, s, run, ws, member)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: plan with confinement wired in\n%+v\nwant\n%+v", permission, got, want)
		}
	}
}

func TestHostMachineSessionIsNotConfined(t *testing.T) {
	t.Parallel()
	s, _ := carryPlanScheduler(t, marksOf{"run-1": true})
	ws := &domain.Workspace{ID: "ws"}
	run := &domain.Run{ID: "run-1", WorkspaceID: ws.ID, Machine: "box-2", Branch: "cloudfield/fix", BaseBranch: "main"}
	plan, conf := startPlan(t, s, run, ws, &domain.Member{ID: "member"})
	if plan.Egress || plan.Confined || conf.Reason != reason.Machine {
		t.Fatalf("egress %v, confinement %+v; want no egress and reason %q", plan.Egress, conf, reason.Machine)
	}
}

// treeOf answers every session's tree with root, owned by owner.
type treeOf struct {
	store.CarryStore
	root  domain.RunID
	owner domain.MemberID
}

func (t treeOf) CarryTreeOwner(context.Context, domain.RunID) (domain.RunID, domain.MemberID, error) {
	return t.root, t.owner, nil
}

// TestChildOfConfinedSessionIsConfined holds that a session another session
// created runs confined while its creator does, whoever owns it.
func TestChildOfConfinedSessionIsConfined(t *testing.T) {
	t.Parallel()
	s, db := carryPlanScheduler(t, nil)
	tree := treeOf{CarryStore: db, root: "run-parent", owner: "member"}
	s.cfg.Carry = carry.NewConfiner(carry.NewService(tree, marksOf{}, nil), db, noLFS{}, noForge{}, noCI{})
	ws := &domain.Workspace{ID: "ws"}
	if err := db.RecordCarrySandbox(t.Context(), store.CarrySandbox{RunID: "run-parent", Sandbox: "sbx-1", Confined: true}); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []domain.MemberID{"member", "other-member"} {
		child := &domain.Run{ID: domain.RunID("run-child-" + string(owner)), WorkspaceID: ws.ID, MemberID: owner, ParentRunID: "run-parent", Branch: "cloudfield/child", BaseBranch: "main", Harness: "claude"}
		plan, conf := startPlan(t, s, child, ws, &domain.Member{ID: owner})
		if !plan.Egress || !plan.Confined {
			t.Fatalf("child owned by %s: egress %v, confinement %+v; want confined behind the proxy", owner, plan.Egress, conf)
		}
	}
}

func TestConfinedStartForcesEgress(t *testing.T) {
	t.Parallel()
	const proxy = "http://172.30.0.1:3128"
	confiner := &fakeConfiner{}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Egress = fakeEgress{"HTTPS_PROXY": proxy}
		cfg.Carry = confiner
	})
	if _, open := e.launchFake(t, "open"); open.spec.Egress {
		t.Fatal("a session with no mark and egress control off went behind the proxy")
	}
	if got := confiner.records(); len(got) != 0 {
		t.Fatalf("recorded %+v for a session never marked, want nothing", got)
	}
	if n := confiner.decisions(); n != 1 {
		t.Fatalf("one start decided %d times, want once", n)
	}
	confiner.set(true, nil)
	_, c := e.launchFake(t, "carried")
	if !c.spec.Egress || c.spec.Env["HTTPS_PROXY"] != proxy {
		t.Fatalf("confined start: Egress %t, HTTPS_PROXY %q; want the egress network and %s", c.spec.Egress, c.spec.Env["HTTPS_PROXY"], proxy)
	}
	got := confiner.records()
	if last := got[len(got)-1]; !last.Confined || last.Sandbox != c.id {
		t.Fatalf("recorded %+v, want the confined decision of sandbox %s", last, c.id)
	}

	confiner.set(true, errors.New("database is locked"))
	_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "unreadable", "fake", domain.LaunchTUI)
	if err == nil || !strings.Contains(err.Error(), "scheduler: decide whether the session runs as a carried session: database is locked") {
		t.Fatalf("Launch with the mark unreadable = %v, want the store's error", err)
	}
}

func TestConfinedStartClaimsNoSpare(t *testing.T) {
	t.Parallel()
	confiner := &fakeConfiner{}
	e, _ := newSpareEnv(t, func(cfg *Config) {
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
		cfg.Carry = confiner
	})
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	confiner.set(true, nil)
	carried := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if carried.ID == spare {
		t.Fatalf("the confined launch claimed the spare %s", spare)
	}
	got := confiner.records()
	if last := got[len(got)-1]; !last.Confined {
		t.Fatalf("recorded %+v, want the confined launch's sandbox", last)
	}
}

// TestCarryWarmColdReopenAndIdle holds that a sandbox's confinement is
// decided at each sandbox the runtime creates and kept for that sandbox:
// a wake that reuses the sandbox keeps it, a new sandbox decides again.
func TestCarryWarmColdReopenAndIdle(t *testing.T) {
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
	cold := e.container(t, run.ID)
	if got := confiner.records(); len(got) != 1 || !got[0].Confined || got[0].Sandbox != cold.id || !cold.spec.Egress {
		t.Fatalf("cold start: recorded %+v, egress %v; want one confined decision for %s", got, cold.spec.Egress, cold.id)
	}

	e.sleepRun(t, run.ID)
	confiner.set(false, nil)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	woke := e.container(t, run.ID)
	got := confiner.records()
	switch {
	case woke.id == cold.id && len(got) != 1:
		t.Fatalf("a wake in the same sandbox recorded %+v; want the cold start's decision only", got)
	case woke.id != cold.id && (len(got) != 2 || got[1].Sandbox != woke.id || got[1].Confined || woke.spec.Egress):
		t.Fatalf("a wake in a new sandbox %s recorded %+v, egress %v; want its own decision", woke.id, got, woke.spec.Egress)
	}

	e.sleepRun(t, run.ID)
	e.rt.mu.Lock()
	delete(e.rt.containers, woke.id)
	e.rt.mu.Unlock()
	confiner.set(true, nil)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	rebuilt := e.container(t, run.ID)
	got = confiner.records()
	if last := got[len(got)-1]; rebuilt.id == woke.id || last.Sandbox != rebuilt.id || !last.Confined || !rebuilt.spec.Egress {
		t.Fatalf("a rebuilt sandbox %s: recorded %+v, egress %v; want it decided and confined again", rebuilt.id, got, rebuilt.spec.Egress)
	}
}

// TestAccountMoveAfterConfinedStartKeepsWorkspaceEgress holds that a
// sandbox an account move starts unconfined has the workspace's own egress
// control, not the confinement of the sandbox it replaces.
func TestAccountMoveAfterConfinedStartKeepsWorkspaceEgress(t *testing.T) {
	t.Parallel()
	confiner := &fakeConfiner{}
	confiner.set(true, nil)
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
		cfg.Carry = confiner
	})
	e.share(t)
	ctx := t.Context()
	startScheduler(t, e.sched)
	<-e.sched.RecoveryReady()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if spec := e.rt.byName(string(run.ID)).spec; !spec.Egress {
		t.Fatal("the confined start is not behind the proxy")
	}
	confiner.set(false, nil)
	if _, err = e.bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunUsageLimitPayload{
		Message: "You've hit your session limit · resets 3pm (UTC)", SessionID: "sess-1",
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the usage limit recorded", func() bool {
		sc, scErr := e.sched.readSidecar(run.ID)
		return scErr == nil && sc.UsageLimit != ""
	})
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.rt.byName(string(run.ID)).exitNow(1)
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	sched, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sched.Close() })
	sched.UseUsageFallback(UsageFallback{Usage: claudeUsage{e.owner.ID: 10}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	startScheduler(t, sched)

	if spec := e.assertMovedToOwner(t, run.ID, notes); spec.Egress {
		t.Fatal("the unconfined replacement went behind the proxy with the workspace's egress control off")
	}
}

// TestColdChildOfConfinedTakenOverParent holds that a subsession started
// cold, with no mark of its own, runs confined while its parent's newest
// sandbox is confined.
func TestColdChildOfConfinedTakenOverParent(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
		withCarriedFake(cfg)
	})
	confiner := confinerOver(e.db, marksOf{})
	e.sched.SetConfiner(confiner)
	parent := e.launchCarriedFake(t, "parent", domain.LaunchTUI)
	if err := confiner.Record(t.Context(), parent.ID, carry.Confinement{Confined: true, Sandbox: "sbx-parent"}); err != nil {
		t.Fatal(err)
	}
	child := launchChildRun(t, e, parent, carriedFake, domain.LaunchTUI)
	c := e.rt.byName(string(child.ID))
	if c == nil {
		t.Fatalf("no container for the child %s", child.ID)
	}
	if !c.spec.Egress {
		t.Fatal("the child of a confined session started outside the proxy")
	}
	if confined := e.sched.confinementOf(child.ID); !confined.Confined {
		t.Fatalf("child confinement %+v, want confined", confined)
	}
}

type allMarked struct{}

func (allMarked) Marked(context.Context, domain.RunID) (bool, error) { return true, nil }

type forgeDefault string

func (d forgeDefault) DefaultBranch(context.Context, domain.MemberID, string) (string, error) {
	return string(d), nil
}

// TestColdNamedForgeDefault holds that a launch naming the forge's default
// branch, which the workspace does not have, starts in fallback for it.
func TestColdNamedForgeDefault(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
	})
	e.sched.SetConfiner(carry.NewConfiner(carry.NewService(e.db, allMarked{}, nil), e.db, noLFS{}, forgeDefault("trunk"), noCI{}))
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "fake", domain.LaunchTUI,
		domain.LaunchOptions{Branch: "trunk"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.sched.confinementOf(run.ID); got.Confined || got.Reason != reason.DefaultBranch {
		t.Fatalf("confinement %+v, want fallback for %s", got, reason.DefaultBranch)
	}
	if c := e.rt.byName(string(run.ID)); c == nil || c.spec.Egress {
		t.Fatal("the fallback start went behind the proxy or has no container")
	}
}

// carryCalls counts the carry store calls a confinement decision can make.
type carryCalls struct {
	store.CarryStore
	mu sync.Mutex
	n  int
}

func (c *carryCalls) add() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *carryCalls) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (c *carryCalls) NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error) {
	c.add()
	return c.CarryStore.NewestCarrySandbox(ctx, run)
}

func (c *carryCalls) MarkedCarryRuns(ctx context.Context) (map[domain.RunID]bool, error) {
	c.add()
	return c.CarryStore.MarkedCarryRuns(ctx)
}

func (c *carryCalls) RecordCarrySandbox(ctx context.Context, sb store.CarrySandbox) error {
	c.add()
	return c.CarryStore.RecordCarrySandbox(ctx, sb)
}

func (c *carryCalls) CarryTreeOwner(ctx context.Context, run domain.RunID) (domain.RunID, domain.MemberID, error) {
	c.add()
	return c.CarryStore.CarryTreeOwner(ctx, run)
}

// TestUnmarkedStartMakesNoCarryStoreCall holds that with the confinement
// decision set and loaded, a start of a session no tree marks makes no
// carry store call.
func TestUnmarkedStartMakesNoCarryStoreCall(t *testing.T) {
	t.Parallel()
	egress := func(cfg *Config) { cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"} }
	counted := func(t *testing.T, e *testEnv) *carryCalls {
		t.Helper()
		calls := &carryCalls{CarryStore: e.db}
		confiner := carry.NewConfiner(carry.NewService(calls, marksOf{}, nil), e.db, noLFS{}, noForge{}, noCI{})
		if err := confiner.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.sched.SetConfiner(confiner)
		return calls
	}
	none := func(t *testing.T, calls *carryCalls, before int, what string) {
		t.Helper()
		if n := calls.count() - before; n != 0 {
			t.Fatalf("%s made %d carry store calls, want none", what, n)
		}
	}
	t.Run("start and child start", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, egress)
		calls := counted(t, e)
		before := calls.count()
		parent, c := e.launchFake(t, "plain")
		if c.spec.Egress {
			t.Fatal("an unmarked start went behind the proxy")
		}
		none(t, calls, before, "an unmarked start")
		before = calls.count()
		child := launchChildRun(t, e, parent, "fake", domain.LaunchTUI)
		if c := e.rt.byName(string(child.ID)); c == nil || c.spec.Egress {
			t.Fatalf("the unmarked child's container is %+v, want one outside the proxy", c)
		}
		none(t, calls, before, "an unmarked subsession's start")
	})
	t.Run("subsession spare claim", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t, egress)
		parent, spare := leadWithSpare(t, e)
		calls := counted(t, e)
		e.waitSpares(t)
		e.reserve(t, parent, spare)
		before := calls.count()
		second, err := e.subsession(t, parent, "second", spare, movedBaseCommit)
		if err != nil {
			t.Fatal(err)
		}
		if second.ID != spare {
			t.Fatalf("the subsession is %s, want the spare %s it was reserved under", second.ID, spare)
		}
		none(t, calls, before, "an unmarked subsession's spare claim")
	})
}
