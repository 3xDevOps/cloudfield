package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/profile"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// spareRuntime is the session VM runtime as the spares need it: its VMs
// save, freeze and report the host's memory, and a VM's cache disk stays
// unpublished until PublishCache.
type spareRuntime struct {
	*freezeRuntime
	halts      *haltRuntime
	cacheMu    sync.Mutex
	published  []runtime.ID
	publishErr error
	// order is what the runtime was asked to do to a VM, in order.
	order []string
	// startHeld is closed when the next spare's Start begins, which then
	// waits for its launch to be cancelled; heldVM is that spare's VM,
	// whose Destroy closes destroyHeld and waits for destroyGate.
	startHeld   chan struct{}
	heldVM      runtime.ID
	destroyGate chan struct{}
	destroyHeld chan struct{}
	// coldHeld is closed when the next Start of a session that is no spare
	// begins, which then waits for coldGate.
	coldHeld chan struct{}
	coldGate chan struct{}
}

func (r *spareRuntime) PublishCache(_ context.Context, id runtime.ID) error {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if r.publishErr != nil {
		return r.publishErr
	}
	r.published = append(r.published, id)
	return nil
}

func (r *spareRuntime) SetCacheMount(_ context.Context, _ runtime.ID, _ runtime.Mount) error {
	return nil
}

func (r *spareRuntime) note(what string, id runtime.ID) {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	r.order = append(r.order, what+" "+string(id))
}

func (r *spareRuntime) did() []string {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	return slices.Clone(r.order)
}

func (r *spareRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	r.cacheMu.Lock()
	gate, held := r.destroyGate, r.destroyHeld
	if id != r.heldVM {
		gate, held = nil, nil
	} else {
		r.destroyHeld = nil
	}
	r.cacheMu.Unlock()
	if held != nil {
		close(held)
	}
	if gate != nil {
		<-gate
	}
	r.note("destroy", id)
	// A VM that is gone gives its memory back.
	r.memMu.Lock()
	r.available += r.vm[id]
	delete(r.vm, id)
	r.memMu.Unlock()
	return r.freezeRuntime.Destroy(ctx, id)
}

func (r *spareRuntime) Save(ctx context.Context, id runtime.ID) error {
	r.note("save", id)
	return r.freezeRuntime.Save(ctx, id)
}

func (r *spareRuntime) Freeze(id runtime.ID) (bool, error) {
	r.note("freeze", id)
	return r.freezeRuntime.Freeze(id)
}

// newSpareEnv's scheduler reads spare sessions, as the server's does, while
// e.db is the handle every other service holds. Its host has 32 GiB, 24 GiB
// of it available. It keeps one spare of a kind, so a test follows that
// one; withSparePool keeps as many as a server does.
func newSpareEnv(t *testing.T, opts ...func(*Config)) (*testEnv, *spareRuntime) {
	t.Helper()
	var sr *spareRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		sr = &spareRuntime{freezeRuntime: &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}, halts: &haltRuntime{memoryRuntime: mr}}
		return sr
	}, append([]func(*Config){withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), func(cfg *Config) {
		cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
		cfg.spareDepth = 1
	}}, opts...)...)
	withCoordination(t, e)
	return e, sr
}

// launchClaude launches an Enhanced Claude Code session, the launch a spare
// can stand in for.
func (e *testEnv) launchClaude(t *testing.T, task string, opts domain.LaunchOptions) *domain.Run {
	t.Helper()
	run, err := e.sched.LaunchWithOptions(domain.WithInPerson(t.Context()), e.ws.ID, e.member.ID, e.member.ID, task, "claude", domain.LaunchACP, opts)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	return run
}

// spare is the run of the member's spare a launch takes first, or "" while
// they have none or one is still to be made or being made.
func (e *testEnv) spare() domain.RunID {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	m := e.sched.members[e.member.ID]
	if m == nil {
		return ""
	}
	var first domain.RunID
	for _, slot := range m.slots {
		if !slot.failed && len(slot.spares) < e.sched.spareDepthOf(slot) || slices.ContainsFunc(slot.spares, func(sp *spare) bool { return !sp.ready }) {
			return ""
		}
		if len(slot.spares) > 0 {
			first = slot.spares[0].run
		}
	}
	return first
}

func (e *testEnv) waitSpare(t *testing.T) domain.RunID {
	t.Helper()
	waitFor(t, "the spare session", func() bool { return e.spare() != "" })
	return e.spare()
}

// waitNoSpares waits until no spare is kept, made or being removed, and
// nothing of one is left.
func (e *testEnv) waitNoSpares(t *testing.T) {
	t.Helper()
	waitFor(t, "the spare sessions to go", func() bool {
		if e.spareStarted() {
			return false
		}
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		return err == nil && len(spares) == 0
	})
}

// launchTrail collects what sub receives about run, but for its agent's cost
// and title and what history leaves out, until its first turn has ended and
// the run is parked for its member.
func launchTrail(t *testing.T, sub events.Subscription, run domain.RunID) []string {
	t.Helper()
	var got []string
	defer func() {
		if t.Failed() {
			t.Logf("events of %s so far: %q", run, got)
		}
	}()
	waitFor(t, "the events of a launch", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if ev.RunID != run {
					continue
				}
				switch p := ev.Payload.(type) {
				case events.RunStatusPayload:
					got = append(got, string(p.From)+" -> "+string(p.To)+" "+p.Reason)
				case events.TimelinePayload:
					got = append(got, "note: "+p.Message)
				case events.RunCostPayload, events.RunTitlePayload:
					// The agent's, whenever it sends them.
				case events.RunSleepPayload:
					// A claim has none of the steps a cold launch tells live.
					if !p.Reread {
						got = append(got, string(ev.Type))
					}
				default:
					got = append(got, string(ev.Type))
				}
			default:
				return slices.Contains(got, "running -> needs-attention "+turnEndedReason)
			}
		}
	})
	return got
}

func TestALaunchClaimsTheSpareWithoutStartingItsAgentAgain(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	all, spares := e.subscribe(t), e.subscribe(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	cold := launchTrail(t, all, first.ID)

	spare := e.waitSpare(t)
	if spare == first.ID {
		t.Fatal("the spare is the launched session")
	}
	// Before the claim nothing of the spare shows anywhere a member looks.
	for len(spares.Events()) > 0 {
		if ev := <-spares.Events(); ev.RunID == spare {
			t.Fatalf("an event of an unclaimed spare: %+v", ev)
		}
	}
	if _, err := e.db.GetRun(t.Context(), spare); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRun of a spare on a member's handle = %v, want not found", err)
	}
	active, err := e.db.ListActiveRuns(t.Context())
	if err != nil || len(active) != 1 || active[0].ID != first.ID {
		t.Fatalf("active sessions = %v, %v; want only the launched one", runIDsOf(active), err)
	}
	if busy := e.sched.Busy(t.Context()); busy.Runs != 1 {
		t.Fatalf("server busy = %+v, want the one launched session", busy)
	}
	e.sched.mu.Lock()
	held := heldAwakeLocked(e.sched.runs[spare])
	e.sched.mu.Unlock()
	if held == "" {
		t.Fatal("a spare session may be put to sleep")
	}
	if len(rt.published) != 0 {
		t.Fatalf("published the cache of %v before any claim", rt.published)
	}
	if spec := e.container(t, spare).spec; !spec.CacheUnpublished {
		t.Fatal("the spare's sandbox may publish its cache")
	}

	var created []domain.RunID
	agents := len(rt.all())
	claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{Model: "opus", Effort: "high", Created: func(id domain.RunID) { created = append(created, id) }})
	if claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	// The claim returns the row as it reads then, and the fake agent's turn
	// can have ended by then.
	turnOver := claimed.Status == domain.RunNeedsAttention && claimed.Reason == turnEndedReason
	if claimed.Task != "say pong again" || claimed.Status != domain.RunRunning && !turnOver || claimed.Spare || !slices.Equal(created, []domain.RunID{spare}) {
		t.Fatalf("claimed session = %+v, created %v", claimed, created)
	}
	if got := len(rt.all()); got != agents {
		t.Fatalf("the claim started %d more agents", got-agents)
	}
	// The branch reads as a cold launch's does: named after the task, in
	// the row and in the VM's checkout.
	made, named := "aether/run-"+string(spare), "aether/run-say-pong-again-"+string(spare)
	renames := slices.DeleteFunc(rt.execRuns(), func(c fakeExecCall) bool { return len(c.argv) < 2 || c.argv[0] != "git" || c.argv[1] != "branch" })
	if claimed.Branch != named || len(renames) != 1 || renames[0].id != e.cid(t, spare) || renames[0].workDir != e.sched.cfg.WorktreeMount ||
		!slices.Equal(renames[0].argv, []string{"git", "branch", "-m", made, named}) {
		t.Fatalf("claimed session's branch = %q, renamed in its VM by %+v; want %q", claimed.Branch, renames, named)
	}
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
	e.opened(t, spare)
	wire := &rt.all()[agents-1].wire
	if prompts := wire.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"say pong again"}) {
		t.Fatalf("the spare's agent was prompted %v, want the launch's task alone", prompts)
	}
	row, err := e.db.GetRun(t.Context(), spare)
	if err != nil || row.Model != "opus" || row.Effort != "high" || row.HarnessSessionID == "" {
		t.Fatalf("claimed row = %+v, %v; want the launch's model and effort and its agent session", row, err)
	}
	if sess := e.sched.acp.session(spare); sess == nil || sess.Model() != "opus" {
		t.Fatalf("the claimed session's model = %v, want opus", sess)
	}
	if !slices.Equal(rt.published, []runtime.ID{e.cid(t, spare)}) {
		t.Fatalf("published caches = %v, want the claimed session's", rt.published)
	}
	if got := launchTrail(t, all, spare); !slices.Equal(got, cold) {
		t.Fatalf("a claim published\n%q\na cold launch\n%q", got, cold)
	}
	// The claim leaves the member a new spare.
	if next := e.waitSpare(t); next == spare {
		t.Fatal("the claimed session is still the member's spare")
	}
}

func runIDsOf(runs []*domain.Run) []domain.RunID {
	var ids []domain.RunID
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	return ids
}

// holdSpareStart makes the next spare's Runtime.Start wait for its launch
// to be cancelled, and its Destroy for the returned release.
func (r *spareRuntime) holdSpareStart() (started <-chan struct{}, release func()) {
	s, gate := make(chan struct{}), make(chan struct{})
	r.cacheMu.Lock()
	r.startHeld, r.destroyGate = s, gate
	r.cacheMu.Unlock()
	return s, sync.OnceFunc(func() { close(gate) })
}

// holdColdStart makes the next Runtime.Start of a session that is no spare
// wait for the returned release: its launch holds its member's cache lock
// meanwhile, as through a VM's boot.
func (r *spareRuntime) holdColdStart() (started <-chan struct{}, release func()) {
	s, gate := make(chan struct{}), make(chan struct{})
	r.cacheMu.Lock()
	r.coldHeld, r.coldGate = s, gate
	r.cacheMu.Unlock()
	return s, sync.OnceFunc(func() { close(gate) })
}

func (r *spareRuntime) Start(ctx context.Context, id runtime.ID) error {
	r.cacheMu.Lock()
	held := r.startHeld
	c, err := r.get(id)
	if err == nil && !c.spec.CacheUnpublished && r.coldHeld != nil {
		gate := r.coldGate
		close(r.coldHeld)
		r.coldHeld = nil
		r.cacheMu.Unlock()
		<-gate
		return r.freezeRuntime.Start(ctx, id)
	}
	if held == nil || err != nil || !c.spec.CacheUnpublished {
		r.cacheMu.Unlock()
		return r.freezeRuntime.Start(ctx, id)
	}
	r.startHeld, r.heldVM = nil, id
	r.cacheMu.Unlock()
	close(held)
	<-ctx.Done()
	return ctx.Err()
}

func TestOnlyALaunchASpareCanStandInForLeavesOne(t *testing.T) {
	t.Parallel()
	claude, _ := harness.Lookup("claude")
	eligible := func() *domain.Run {
		return &domain.Run{MemberID: "m", AccountMemberID: "m", Mode: domain.LaunchACP, ACP: true}
	}
	codex, _ := harness.Lookup("codex")
	openCode, _ := harness.Lookup("opencode")
	effort := claude
	effort.ACPEffortArgs = true
	for name, c := range map[string]struct {
		run       func(*domain.Run)
		opts      domain.LaunchOptions
		profile   harness.Profile
		parent    domain.RunID
		ws        domain.Workspace
		spareable bool
	}{
		"own login":                         {profile: claude, spareable: true},
		"shared account":                    {run: func(r *domain.Run) { r.AccountMemberID = "other" }, profile: claude, spareable: true},
		"connector":                         {run: func(r *domain.Run) { r.Via = "chatgpt" }, profile: claude, spareable: true},
		"instructions as the first message": {profile: codex, spareable: true},
		"subsession":                        {opts: domain.LaunchOptions{ReservedRunID: "run-child", FromCommit: testBaseCommit}, profile: claude, parent: "run-parent", spareable: true},
		"launch where a setup script runs":  {profile: claude, ws: domain.Workspace{Environment: domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: "true"}}}, spareable: true},
		"subsession where a setup script runs": {
			opts: domain.LaunchOptions{ReservedRunID: "run-child", FromCommit: testBaseCommit}, profile: claude, parent: "run-parent",
			ws: domain.Workspace{Environment: domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: "true"}}},
		},
		"Standard":                         {run: func(r *domain.Run) { r.Mode, r.ACP = domain.LaunchTUI, false }, profile: claude},
		"Background":                       {run: func(r *domain.Run) { r.Mode = domain.LaunchHeadless }, profile: claude},
		"from a session not its parent":    {opts: domain.LaunchOptions{FromCommit: testBaseCommit}, profile: claude},
		"a launch that waited for room":    {opts: domain.LaunchOptions{ReservedRunID: "run-waited", Intent: true}, profile: claude},
		"extra repository":                 {run: func(r *domain.Run) { r.Extras = []domain.RunRepo{{}} }, profile: claude},
		"added login":                      {run: func(r *domain.Run) { r.AccountLogin = "work" }, profile: claude},
		"login billed per use":             {run: func(r *domain.Run) { r.AccountLoginPerUse = true }, profile: claude},
		"requested account":                {run: func(r *domain.Run) { r.RequestedAccountMemberID = "other" }, profile: claude},
		"Linear issue":                     {run: func(r *domain.Run) { r.LinearIssueURL = "https://linear.app/acme/issue/ENG-1" }, profile: claude},
		"effort set at the agent's start":  {profile: effort},
		"model set on the agent's session": {run: func(r *domain.Run) { r.Model = "provider/model" }, profile: claude, spareable: true},
		"model in the agent's environment": {run: func(r *domain.Run) { r.Model = "provider/model" }, profile: openCode},
	} {
		run := eligible()
		if c.run != nil {
			c.run(run)
		}
		if _, spareable := spareTargetOf(run, &c.ws, c.opts, c.profile, c.parent != ""); spareable != c.spareable {
			t.Errorf("%s: a spare stands in for the launch = %v, want %v", name, spareable, c.spareable)
		}
	}
}

func TestNoSpareIsMadeWithoutAnEligibleLaunchOrARuntimeThatKeepsItsCache(t *testing.T) {
	t.Parallel()
	// The spare's start begins, if at all, before the launch's open is over.
	settled := func(t *testing.T, e *testEnv, run domain.RunID) {
		t.Helper()
		e.opened(t, run)
		if e.spareStarted() {
			t.Fatal("the launch left a spare")
		}
	}
	t.Run("a schedule's launch", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t)
		settled(t, e, e.launchClaude(t, "say pong", domain.LaunchOptions{Scheduled: true}).ID)
	})
	t.Run("a server whose workers may take a session", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t, func(cfg *Config) { cfg.WorkerSessions = &fakeWorkerSessions{} })
		settled(t, e, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	})
	t.Run("a runtime that publishes every cache", func(t *testing.T) {
		t.Parallel()
		e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), func(cfg *Config) {
			cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
		})
		withCoordination(t, e)
		settled(t, e, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	})
	t.Run("a launch that failed", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t)
		e.rt.startErr = errors.New("no VM today")
		if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, domain.LaunchOptions{}); err == nil {
			t.Fatal("the launch succeeded")
		}
		e.rt.startErr = nil
		e.waitNoSpares(t)
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		if m := e.sched.members[e.member.ID]; m != nil && len(m.slots) != 0 {
			t.Fatalf("a failed launch is the member's target: %+v", m.slots)
		}
	})
}

// A launch the spare cannot stand in for removes it, with what it holds in
// the workspace's repository, and runs as a launch always did.
func TestALaunchTheSpareDiffersFromRemovesItAndRunsCold(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, e *testEnv) domain.WorkspaceID{
		"the base moved and something wrote to its checkout": func(_ *testing.T, e *testEnv) domain.WorkspaceID {
			e.base.mu.Lock()
			e.base.result.Commit = movedBaseCommit
			e.base.mu.Unlock()
			e.git.mu.Lock()
			defer e.git.mu.Unlock()
			e.git.switchErr = errors.New("it holds files a new checkout would not")
			return e.ws.ID
		},
		"the sandbox changed": func(t *testing.T, e *testEnv) domain.WorkspaceID {
			if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{Variables: map[string]string{"WS": "2"}}); err != nil {
				t.Fatal(err)
			}
			return e.ws.ID
		},
		"the member's profile changed": func(t *testing.T, e *testEnv) domain.WorkspaceID {
			if _, err := e.cfg.Profiles.(*profile.Service).Put(t.Context(), string(e.member.ID), "claude", []profile.File{{Path: "settings.json", Mode: 0o600, Content: []byte("{}")}}); err != nil {
				t.Fatal(err)
			}
			return e.ws.ID
		},
		"its branch cannot take the task's name": func(_ *testing.T, e *testEnv) domain.WorkspaceID {
			e.git.mu.Lock()
			defer e.git.mu.Unlock()
			e.git.nameErr = errors.New("the name is taken")
			return e.ws.ID
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newSpareEnv(t)
			e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
			spare := e.waitSpare(t)
			cid := e.cid(t, spare)
			ws := change(t, e)
			run, err := e.sched.LaunchWithOptions(t.Context(), ws, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
			if err != nil {
				t.Fatalf("the launch after a miss: %v", err)
			}
			if run.ID == spare {
				t.Fatal("the launch claimed a spare that differs")
			}
			waitItems(t, e.sched, run.ID, "the cold launch's turn", turnEnded("end_turn", 1))
			waitFor(t, "the missed spare to go", func() bool {
				_, err := e.sched.cfg.Store.GetRun(t.Context(), spare)
				return errors.Is(err, store.ErrNotFound) && slices.Contains(e.git.releasedSpares(), spare)
			})
			if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
				t.Fatalf("the missed spare's sandbox: %v, want it gone", err)
			}
			if len(rt.published) != 0 {
				t.Fatalf("published the cache of %v", rt.published)
			}
			e.git.mu.Lock()
			defer e.git.mu.Unlock()
			if len(e.git.switched) != 0 {
				t.Fatalf("switched %v, want the missed spare's checkout left as it was", e.git.switched)
			}
		})
	}
}

func TestTwoLaunchesAtOnceNeverClaimTheSpareTwice(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	var wg sync.WaitGroup
	made := make([]domain.RunID, 2)
	for i := range made {
		wg.Go(func() {
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
			if err != nil {
				t.Errorf("launch %d: %v", i, err)
				return
			}
			made[i] = run.ID
		})
	}
	wg.Wait()
	// The launch that takes the spare misses it when the other holds the
	// member's cache lock at that moment, and then both run cold.
	if made[0] == "" || made[0] == made[1] {
		t.Fatalf("two launches made %v; want two sessions, the spare %s at most once", made, spare)
	}
	for _, id := range made {
		waitItems(t, e.sched, id, "each launch's turn", turnEnded("end_turn", 1))
	}
}

// A spare that is still starting holds its member's cache lock. A launch of
// theirs cancels it and goes on as soon as the spare's start returns, not
// when its VM is gone.
func TestALaunchCancelsAStartingSpareAndDoesNotWaitForItsRemoval(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	started, release := rt.holdSpareStart()
	defer release()
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	<-started
	run := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	rt.cacheMu.Lock()
	held := rt.heldVM
	rt.cacheMu.Unlock()
	if _, err := rt.get(held); err != nil {
		t.Fatalf("the launch returned after the cancelled spare's VM was gone: %v", err)
	}
	// The launch returns the row as it reads then, and the fake agent's turn
	// can have ended by then.
	if run.Status != domain.RunRunning && (run.Status != domain.RunNeedsAttention || run.Reason != turnEndedReason) {
		t.Fatalf("the launch = %+v", run)
	}
	release()
	waitFor(t, "the cancelled spare's VM to go", func() bool {
		_, err := rt.get(held)
		return errors.Is(err, runtime.ErrNotFound)
	})
	// The launch leaves a spare of its own, and nothing of the cancelled one.
	next := e.waitSpare(t)
	waitFor(t, "the cancelled spare's session to go", func() bool {
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(spares) == 1 && spares[0].ID == next
	})
}

func (r *spareRuntime) DiskUse(context.Context) (map[runtime.ID]runtime.DiskParts, error) {
	return map[runtime.ID]runtime.DiskParts{}, nil
}

func (r *spareRuntime) HoldDisks(_ context.Context, id runtime.ID) error {
	r.note("hold", id)
	return nil
}

// spareAndSession leaves the member an idle session whose VM holds 2 GiB
// and a ready spare whose VM holds 1 GiB, and returns their VMs.
func spareAndSession(t *testing.T, e *testEnv, rt *spareRuntime) (session, spare runtime.ID) {
	t.Helper()
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitItems(t, e.sched, first.ID, "the first task's turn", turnEnded("end_turn", 1))
	waitFor(t, "the agent idle", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.liveFactsLocked(e.sched.runs[first.ID]).busy == ""
	})
	session, spare = e.cid(t, first.ID), e.cid(t, e.waitSpare(t))
	rt.memMu.Lock()
	rt.vm[session], rt.vm[spare] = 2<<30, 1<<30
	rt.memMu.Unlock()
	return session, spare
}

const testFloor = 32 << 30 / 10

// Whatever runs short, the spares go before anything is taken from a
// member's session.
func TestSparesGoFirstUnderPressure(t *testing.T) {
	t.Parallel()
	t.Run("a launch short of memory", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		_, spare := spareAndSession(t, e, rt)
		// The spare's 1 GiB is enough: nothing is saved.
		rt.setAvailable(testFloor + 256<<20)
		e.launchACP(t, "say pong")
		if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare)}) {
			t.Fatalf("a launch short of memory did %q, want only the spare removed", got)
		}
	})
	t.Run("a launch still short without the spare", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		session, spare := spareAndSession(t, e, rt)
		rt.setAvailable(testFloor - 700<<20)
		e.launchACP(t, "say pong")
		if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare), "save " + string(session)}) {
			t.Fatalf("a launch short of memory did %q, want the spare removed, then the idle session saved", got)
		}
	})
	t.Run("the memory guard", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		session, spare := spareAndSession(t, e, rt)
		rt.setAvailable(testFloor - 2<<30)
		e.sched.guardVMMemory(t.Context())
		e.waitNoSpares(t)
		if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare)}) {
			t.Fatalf("the guard's first check did %q, want only the spare removed", got)
		}
		e.sched.guardVMMemory(t.Context())
		if got := rt.did(); got[0] != "destroy "+string(spare) || !slices.Contains(got, "save "+string(session)) {
			t.Fatalf("the guard's next check did %q, want the idle session saved after the spare went", got)
		}
	})
	t.Run("the memory brake", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		session, spare := spareAndSession(t, e, rt)
		// A check above the floor lists what the next may freeze.
		e.brake(rt.freezeRuntime, testFloor+1<<30)
		rt.setAvailable(testFloor - 2<<30)
		e.sched.brakeVMMemory(t.Context(), rt)
		// A freeze takes nothing from a session and cannot wait: the check
		// that starts the spare's removal freezes too.
		if frozen := rt.Frozen(); !slices.Equal(frozen, []runtime.ID{session}) {
			t.Fatalf("the brake's check froze %v, want the session %s", frozen, session)
		}
		e.waitNoSpares(t)
		if got := rt.did(); !slices.Equal(got, []string{"freeze " + string(session), "destroy " + string(spare)}) {
			t.Fatalf("the brake's check did %q, want the session frozen and the spare removed", got)
		}
	})
	t.Run("disk reclaim", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		_, spare := spareAndSession(t, e, rt)
		e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			if _, err := rt.get(spare); err != nil {
				return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 80 << 30}, nil
			}
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1 << 30}, nil
		}
		e.sched.reclaimDisk(t.Context(), "")
		if _, err := rt.get(spare); !errors.Is(err, runtime.ErrNotFound) {
			t.Fatalf("the spare's VM after a reclaim below the floor: %v, want it gone", err)
		}
	})
	t.Run("the disk guard", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t, func(cfg *Config) {
			cfg.MinFreeBytes = 10 << 30
		})
		session, spare := spareAndSession(t, e, rt)
		e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1 << 30}, nil
		}
		e.sched.guardVMDisks(t.Context())
		e.waitNoSpares(t)
		// Its reclaim pass may go on to sweep images and caches, which no
		// session holds.
		got := rt.did()
		if len(got) == 0 || got[0] != "destroy "+string(spare) || slices.ContainsFunc(got, func(did string) bool { return strings.HasSuffix(did, " "+string(session)) }) {
			t.Fatalf("the disk guard's first check did %q, want the spare removed first and nothing done to the session %s", got, session)
		}
	})
}

// With a spare to remove too, the brake freezes before it takes the
// scheduler's lock, which a slow status write may hold while the VMs take
// the host's last memory.
func TestTheBrakeFreezesBeforeAnyLock(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, _ := spareAndSession(t, e, rt)
	e.brake(rt.freezeRuntime, testFloor+1<<30)
	rt.setAvailable(testFloor - 2<<30)
	e.sched.mu.Lock()
	braked := make(chan struct{})
	go func() {
		defer close(braked)
		e.sched.brakeVMMemory(t.Context(), rt)
	}()
	frozen := false
	for deadline := time.Now().Add(5 * time.Second); !frozen && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		frozen = slices.Equal(rt.Frozen(), []runtime.ID{session})
	}
	e.sched.mu.Unlock()
	<-braked
	if !frozen {
		t.Fatal("the brake waited for the scheduler's lock before it froze the session's VM")
	}
}

// A stall that lasts with twice the floor free has the guard save an idle
// session, and the spare goes before that too. Not parallel: it points
// procRoot at a fake procfs.
func TestTheGuardRemovesTheSpareBeforeItSavesForALastingStall(t *testing.T) {
	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	e, rt := newSpareEnv(t)
	_, spare := spareAndSession(t, e, rt)
	rt.setAvailable(20 << 30)
	writeMemoryStall(t, proc, "80.00")
	e.sched.vmMemoryMu.Lock()
	e.sched.vmMemoryStallSince = time.Now().Add(-memoryStallFor)
	e.sched.vmMemoryMu.Unlock()

	e.sched.guardVMMemory(t.Context())
	e.waitNoSpares(t)
	if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare)}) {
		t.Fatalf("the guard's check of a lasting stall did %q, want only the spare removed", got)
	}
}

// A spare is made only from room nobody needs, and frees nothing to get it.
func TestNoSpareIsMadeIntoRoomASessionNeeds(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	// Above the floor a launch needs, below the guard's calm line plus a spare.
	rt.setAvailable(2*testFloor + spareMemoryBytes - 1)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	e.waitNoSpares(t)
	if got := rt.did(); len(got) != 0 {
		t.Fatalf("making a spare did %q, want nothing freed", got)
	}
	e.sched.mu.Lock()
	sessions := len(e.sched.runs)
	e.sched.mu.Unlock()
	if sessions != 1 {
		t.Fatalf("%d sessions run, want the launched one alone", sessions)
	}
	// With the room, the next launch leaves one.
	rt.setAvailable(2*testFloor + spareMemoryBytes)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitSpare(t)
}

func TestASpareNobodyClaimsIsRemovedAfterTheWindow(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	e.sched.sweepSpares()
	if e.spare() != spare {
		t.Fatal("the sweep removed a spare inside the window")
	}
	e.sched.mu.Lock()
	for _, slot := range e.sched.members[e.member.ID].slots {
		slot.last = time.Now().Add(-spareLife)
	}
	e.sched.mu.Unlock()
	e.sched.sweepSpares()
	e.waitNoSpares(t)
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the old spare's VM: %v, want it gone", err)
	}
	if released := e.git.releasedSpares(); !slices.Equal(released, []domain.RunID{spare}) {
		t.Fatalf("released spares = %v, want %s", released, spare)
	}
	if _, err := os.Stat(e.git.checkoutPath(spare)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old spare's checkout: %v, want it gone", err)
	}
}

// A spare whose removal fails holds memory nobody sees: the sweep tries
// again until it is gone.
func TestASpareThatCouldNotBeRemovedIsRemovedByTheNextSweep(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	e.git.mu.Lock()
	e.git.historyErr = errors.New("disk I/O error")
	e.git.mu.Unlock()
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	if _, err := e.sched.cfg.Store.GetRun(t.Context(), spare); err != nil {
		t.Fatalf("the spare's row after a removal that failed: %v, want it kept for the next try", err)
	}
	e.git.mu.Lock()
	e.git.historyErr = nil
	e.git.mu.Unlock()
	e.sched.sweepSpares()
	e.waitNoSpares(t)
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's VM after the sweep: %v, want it gone", err)
	}
}

func TestASpareIsDroppedForItsMemberAndItsWorkspace(t *testing.T) {
	t.Parallel()
	t.Run("member", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		capture := newSchedulerEvidenceCapture(e.ws.ID)
		e.sched.UseEvidence(capture)
		e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
		spare := e.waitSpare(t)
		cid := e.cid(t, spare)
		e.sched.DropSpares(t.Context(), e.member.ID, true)
		if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
			t.Fatalf("the dropped spare's VM: %v, want it gone", err)
		}
		if _, err := e.sched.cfg.Store.GetRun(t.Context(), spare); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("the dropped spare's row: %v, want it gone", err)
		}
		capture.mu.Lock()
		defer capture.mu.Unlock()
		if len(capture.reqs) != 0 {
			t.Fatalf("a spare recorded evidence: %+v", capture.reqs)
		}
	})
	t.Run("workspace", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t)
		first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
		e.opened(t, first.ID)
		e.waitSpare(t)
		if err := e.sched.Kill(t.Context(), first.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		e.waitTerminal(t, first.ID)
		var seen []domain.RunID
		if err := e.sched.WithInactiveWorkspace(t.Context(), e.ws.ID, func(runs []*domain.Run) error {
			seen = runIDsOf(runs)
			return nil
		}); err != nil {
			t.Fatalf("deleting a workspace with a spare in it: %v", err)
		}
		if !slices.Equal(seen, []domain.RunID{first.ID}) {
			t.Fatalf("the workspace's sessions at its deletion = %v, want the member's alone", seen)
		}
		e.waitNoSpares(t)
	})
}

// failingStatusStore fails a run's change to running while failing is set.
type failingStatusStore struct {
	store.Store
	failing atomic.Bool
}

func (s *failingStatusStore) UpdateRunStatus(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (store.RunStatusStamp, error) {
	if s.failing.Load() && status == domain.RunRunning {
		return store.RunStatusStamp{}, errors.New("disk I/O error")
	}
	return s.Store.UpdateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt)
}

// Once the spare's row is the member's, the launch is that session: what
// fails then fails the session, and no second one is started.
func TestAClaimThatFailsAfterTheRowIsClaimedFailsTheSession(t *testing.T) {
	t.Parallel()
	var failing *failingStatusStore
	e, _ := newSpareEnv(t, func(cfg *Config) {
		failing = &failingStatusStore{Store: cfg.Store}
		cfg.Store = failing
	})
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	spare := e.waitSpare(t)
	failing.failing.Store(true)
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	failing.failing.Store(false)
	if err == nil || !strings.Contains(err.Error(), "session "+string(spare)+" failed") {
		t.Fatalf("the launch = %v, want the claimed session's failure", err)
	}
	row := e.waitTerminal(t, spare)
	if row.Task != "say pong again" || row.Spare {
		t.Fatalf("the failed session = %+v, want the launch's own", row)
	}
	runs, err := e.db.ListRunsByMember(t.Context(), e.member.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("the member's sessions = %v, %v; want the first and the failed one", runIDsOf(runs), err)
	}
}

// A server that stops after the spare's row is claimed and before its agent
// has the task leaves a session that still owes it: the next server sends
// the task to a new agent session.
func TestARestartInTheMiddleOfAClaimStillDeliversTheTask(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	st := e.sched.cfg.Store
	row, err := st.GetRun(t.Context(), spare)
	if err != nil {
		t.Fatal(err)
	}
	row.Task = "say pong again"
	if err = st.ClaimSpareRun(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	for _, to := range []domain.RunStatus{domain.RunProvisioning, domain.RunRunning} {
		if _, err = st.UpdateRunStatus(t.Context(), spare, to, "", "", &started, nil); err != nil {
			t.Fatal(err)
		}
	}
	agents := len(rt.all())
	next := e.restartACP(t)
	waitItems(t, next, spare, "the task's turn after the restart", turnEnded("end_turn", 1))
	execs := rt.all()
	if len(execs) != agents+1 {
		t.Fatalf("the restart started %d agents, want one for the session that owed its task", len(execs)-agents)
	}
	if prompts := execs[len(execs)-1].wire.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"say pong again"}) {
		t.Fatalf("the new agent was prompted %v, want the launch's task", prompts)
	}
}

// A launch with no task claims the spare too, and the session reads as a
// cold launch with no task does: its agent waits for the first message.
func TestAClaimWithoutATaskReadsAsAColdLaunchWithoutOne(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	cold := e.launchClaude(t, "", domain.LaunchOptions{})
	e.opened(t, cold.ID)
	spare := e.waitSpare(t)
	agents := len(rt.all())
	claimed := e.launchClaude(t, "", domain.LaunchOptions{})
	if claimed.ID != spare || len(rt.all()) != agents {
		t.Fatalf("the launch made %s with %d more agents, want the spare %s and none", claimed.ID, len(rt.all())-agents, spare)
	}
	standing := func(id domain.RunID) string {
		row, err := e.db.GetRun(t.Context(), id)
		if err != nil {
			return err.Error()
		}
		return string(row.Status) + " " + row.Reason + " " + string(row.Activity)
	}
	waitFor(t, "the claimed session to read as the cold one", func() bool { return standing(spare) == standing(cold.ID) })
	if prompts := rt.all()[agents-1].wire.prompts(t); len(prompts) != 0 {
		t.Fatalf("a claim with no task prompted the agent: %v", prompts)
	}
}

func TestALaunchThatClaimsTheSpareRecordsItsPermissionPromptsChoice(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAllow, PermissionPromptsClient: domain.AutoAllowClientCLI})
	if claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	a, err := e.db.RunAutoAllow(t.Context(), claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !a.On || a.From != domain.AutoAllowSession || a.SetBy != e.member.ID || a.Source != domain.AutoAllowSourceLaunch || a.Client != domain.AutoAllowClientCLI {
		t.Fatalf("the claimed session's choice: %+v", a)
	}
}

// TestLaunchCarriedAtLaunchNeverClaimsSpare holds that a launch the launch
// rule carries never claims a spare, which is not carried: it goes on
// cold, and its insert marks it.
func TestLaunchCarriedAtLaunchNeverClaimsSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	e.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) { return "grant-1", 1, true, nil })
	launched := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if launched.ID == spare {
		t.Fatalf("the carried launch claimed the spare %s", spare)
	}
	tree, err := e.db.CarriedTreeOf(t.Context(), e.member.ID, launched.ID)
	if err != nil || tree.State != store.CarriedCarried || tree.Source != store.CarrySourceLaunch {
		t.Fatalf("the carried launch's tree is %+v, %v; want it carried from its launch", tree, err)
	}
	if e.spare() != spare {
		t.Fatalf("the member's spare is %q, want %s kept", e.spare(), spare)
	}
}

// TestALaunchCarriedByItsClaimGoesOnCold: a launch the launch rule first
// leaves ordinary, and carries by the time the spare is claimed, leaves
// the spare and goes on cold, where its insert marks it.
func TestALaunchCarriedByItsClaimGoesOnCold(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	var asked atomic.Int32
	e.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) {
		return "grant-1", 1, asked.Add(1) > 1, nil
	})
	launched := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if launched.ID == spare {
		t.Fatalf("the launch carried by its claim claimed the spare %s", spare)
	}
	tree, err := e.db.CarriedTreeOf(t.Context(), e.member.ID, launched.ID)
	if err != nil || tree.State != store.CarriedCarried || tree.Source != store.CarrySourceLaunch {
		t.Fatalf("the launch's tree is %+v, %v; want it carried from its launch", tree, err)
	}
	if asked.Load() < 3 {
		t.Fatalf("the launch rule was read %d times; want at the choice, the claim and the insert", asked.Load())
	}
}

// TestALaunchNotMadeInPersonIsNotCarried: a launch no person made in
// person, such as a schedule's, is not carried from its launch, and may
// claim the member's spare.
func TestALaunchNotMadeInPersonIsNotCarried(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	e.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) { return "grant-1", 1, true, nil })
	launched, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{Scheduled: true})
	if err != nil {
		t.Fatal(err)
	}
	if launched.ID != spare {
		t.Fatalf("the scheduled launch is %s; want it to claim the spare %s", launched.ID, spare)
	}
	if _, err = e.db.CarriedTreeOf(t.Context(), e.member.ID, launched.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the scheduled launch's tree: %v; want none", err)
	}
}
