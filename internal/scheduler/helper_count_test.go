package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// worksBeside starts a subsession beside parent, with opts, whose turn runs
// until it is cancelled.
func (e *testEnv) worksBeside(t *testing.T, parent domain.RunID, opts domain.LaunchOptions) *domain.Run {
	t.Helper()
	opts.HelperHost = parent
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptWait, "fake", domain.LaunchACP, opts)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitFor(t, "the subsession's turn to run in its place beside the session", func() bool {
		sess, slot := e.sched.acp.session(child.ID), e.slot(t, child.ID)
		return sess != nil && sess.State().TurnInFlight && slot.State == store.HelperPlaced && slot.Host == parent
	})
	return child
}

// A subsession beside its session is one session to everything that counts
// sessions, though it starts no sandbox: a start for the start brakes, an
// awake session for the awake limit and for the record usage is read from,
// a busy subsession of its parent, and a live session of its owner.
func TestASubsessionBesideItsSessionCountsAsOneSession(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var changes []AwakeChange
	e, rt, _ := newHelperEnv(t, func(cfg *Config) {
		cfg.AwakeChanged = func(c AwakeChange) {
			mu.Lock()
			defer mu.Unlock()
			changes = append(changes, c)
		}
	})
	ctx := t.Context()
	parent := e.launchACP(t, "lead the work")
	waitItems(t, e.sched, parent.ID, "the session's turn", turnEnded("end_turn", 1))
	e.setAwake(t, domain.AwakeSettings{StartBrakes: true})
	began := func() int {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		return len(e.sched.awake.starts)
	}
	before := began()
	reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchACP,
		Purpose: acpmock.PromptWait, Task: acpmock.PromptWait, IdempotencyKey: "counted", RequestHash: "counted",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetChildState(ctx, reserved.RunID, domain.ChildLaunching, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	child := e.worksBeside(t, parent.ID, domain.LaunchOptions{ReservedRunID: reserved.RunID})
	if err = e.db.SetChildState(ctx, child.ID, domain.ChildStarted, "", domain.ChildLaunching); err != nil {
		t.Fatal(err)
	}
	rt.fakeRuntime.mu.Lock()
	sandboxes := rt.seq
	rt.fakeRuntime.mu.Unlock()
	if sandboxes != 1 {
		t.Fatalf("%d sandboxes were created, want the session's alone", sandboxes)
	}

	if got := began() - before; got != 1 {
		t.Errorf("the subsession's start counted as %d starts, want one", got)
	}
	awake, want := e.awakeRuns(), []domain.RunID{parent.ID, child.ID}
	slices.Sort(awake)
	slices.Sort(want)
	if !slices.Equal(awake, want) {
		t.Errorf("awake sessions = %v, want the session and the subsession, once each: %v", awake, want)
	}
	e.sched.noteAwake("observed")
	mu.Lock()
	entered := slices.DeleteFunc(slices.Clone(changes), func(c AwakeChange) bool { return c.Run != child.ID })
	mu.Unlock()
	if len(entered) != 1 || entered[0].To != "awake" || entered[0].Member != e.member.ID {
		t.Errorf("awake changes recorded for the subsession = %+v, want one, to awake, for its owner", entered)
	}
	if counts, countErr := e.db.ChildCounts(ctx, parent.ID); countErr != nil || counts.Busy != 1 {
		t.Errorf("subsessions of the session = %+v, %v; want one busy", counts, countErr)
	}

	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	var full *AwakeRefusal
	if _, err = e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID}); !errors.As(err, &full) || full.Awake != 2 || full.Limit != 2 || full.Room {
		t.Errorf("a start at an awake limit of 2 = %v; want it to wait for one of 2 awake sessions", err)
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 3})
	hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID})
	if err != nil {
		t.Errorf("a start at an awake limit of 3 = %v; want it admitted", err)
	}
	hold.release()

	if err = e.db.SetMaxLiveSessionsPerMember(ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	for name, opts := range map[string]domain.LaunchOptions{
		"a session":                       {},
		"a subsession beside the session": {HelperHost: parent.ID},
	} {
		var limit *store.LiveSessionLimitError
		if _, err = e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "one more", "fake", domain.LaunchACP, opts); !errors.As(err, &limit) || limit.Live != 2 || limit.Limit != 2 {
			t.Errorf("the start of %s at a live session limit of 2 = %v; want it refused for 2 live sessions", name, err)
		}
	}
	if helpers, held := e.holds(parent.ID); helpers != 1 || held != 0 {
		t.Errorf("the session has %d subsessions beside it and %d held places, want 1 and 0", helpers, held)
	}
}

// The CPU the floor keeps for each awake session is kept for a subsession
// beside its session too: with 4 cores and a floor of 1.5, the session and
// its subsession leave no room for a third.
func TestTheCPUFloorCountsASubsessionBesideItsSession(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	e, _, _ := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	e.worksBeside(t, parent.ID, domain.LaunchOptions{})
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 1.5})
	var room *AwakeRefusal
	if _, err := e.sched.admitLaunch(t.Context(), domain.StartAsk{Member: e.member.ID}); !errors.As(err, &room) || !room.Room || room.Awake != 2 {
		t.Fatalf("a start beside the session and its subsession = %v; want it to wait for room, with 2 awake sessions", err)
	}
}

// A subsession at work keeps the VM it shares awake: the idle sleep, the
// memory guard, a start that waits at the awake limit, a person's release
// and the idle release each leave the session and the subsession alone,
// while a session with no subsession is theirs to take.
func TestAWorkingSubsessionKeepsItsSessionsVMAwake(t *testing.T) {
	t.Parallel()
	e, _, _ := newHelperVMEnv(t, func(cfg *Config) { cfg.RunReleaseAfter = time.Hour })
	ctx := t.Context()
	parent := e.launchACP(t, "lead the work")
	alone := e.launchACP(t, "work alone")
	for _, run := range []domain.RunID{parent.ID, alone.ID} {
		waitItems(t, e.sched, run, "the session's turn", turnEnded("end_turn", 1))
	}
	child := e.worksBeside(t, parent.ID, domain.LaunchOptions{})
	shared := []domain.RunID{parent.ID, child.ID}
	stayAwake := func(after string) {
		t.Helper()
		for _, run := range shared {
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			left := entry.sleeping || !entry.asleepSince.IsZero() || entry.end != nil || entry.endDone != nil || entry.gone
			e.sched.mu.Unlock()
			if left {
				t.Fatalf("after %s, %s sleeps or ends; want the session and its subsession awake", after, run)
			}
		}
	}

	// taken are the sessions the idle sleep would put to sleep now, and
	// those a start that waits at the awake limit would.
	taken := func() (sleeps, yields []domain.RunID) {
		now := time.Now().UTC()
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		for run, entry := range e.sched.runs {
			c, ok := e.sched.sleepsLocked(entry, now)
			if !ok {
				continue
			}
			if last, idle := idleSince(e.sched.liveFactsLocked(entry)); idle && now.Sub(last) >= c.after {
				sleeps = append(sleeps, run)
			}
			if _, lingers := idleSince(e.sched.factsLocked(entry, entry.awake-entry.conns)); lingers {
				yields = append(yields, run)
			}
		}
		return sleeps, yields
	}
	waitFor(t, "the session with no subsession, and no other, to be one the idle sleep and a start that waits would take", func() bool {
		sleeps, yields := taken()
		return slices.Equal(sleeps, []domain.RunID{alone.ID}) && slices.Equal(yields, []domain.RunID{alone.ID})
	})

	var guarded []domain.RunID
	for _, c := range e.sched.memoryCandidates(ctx) {
		guarded = append(guarded, c.e.runID)
	}
	if !slices.Equal(guarded, []domain.RunID{alone.ID}) {
		t.Errorf("the memory guard would save or stop %v, want only %s, which has no subsession", guarded, alone.ID)
	}

	e.sleepRun(t, alone.ID)
	stayAwake("the idle sleep")

	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: len(e.awakeRuns())})
	if _, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("a start at the awake limit = %v; want it to wait", err)
	}
	if sleeps, yields := taken(); len(sleeps)+len(yields) != 0 {
		t.Fatalf("with the other session asleep the idle sleep would take %v and a start that waits %v; want neither the session nor its subsession", sleeps, yields)
	}
	stayAwake("a start that waits at the awake limit")

	for run, want := range map[domain.RunID]string{
		parent.ID: "a subsession runs beside it, in its sandbox",
		child.ID:  "a subsession that runs beside its session, with no sandbox of its own",
	} {
		if err := e.sched.Release(ctx, run, e.member.ID); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), want) {
			t.Errorf("a person's release of %s = %v; want it refused during %s", run, err, want)
		}
	}
	stayAwake("a person's release")

	now := time.Now().UTC()
	for _, run := range shared {
		e.sched.mu.Lock()
		entry := e.sched.runs[run]
		entry.lastUsed = now.Add(-2 * time.Hour)
		due := e.sched.idleLocked(entry, now)
		e.sched.mu.Unlock()
		if !due {
			t.Fatalf("%s, unused for two hours, is not due for the idle release", run)
		}
	}
	e.sched.releaseIdle(ctx)
	stayAwake("the idle release")
}

// A session's release clock starts from the last use of a subsession that
// ran beside it, not from before the subsession worked in its VM. The
// subsession's last use is set ahead of the clock, where no reading of the
// session's own use reaches.
func TestASessionsReleaseClockStartsFromItsSubsessionsLastUse(t *testing.T) {
	t.Parallel()
	e, _, _, parent, child := withHelper(t)
	used := time.Now().UTC().Add(time.Hour)
	e.sched.mu.Lock()
	e.sched.runs[child.ID].lastUsed = used
	e.sched.mu.Unlock()
	if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession's place to be ended", func() bool { return e.slot(t, child.ID).State == store.HelperRemoved })
	// The end closes the stored place before it lets go of the session.
	waitFor(t, "the session's last use to be the subsession's", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return !e.sched.runs[parent.ID].lastUsed.Before(used)
	})
}

// At the awake limit the start of a subsession beside an idle session
// waits as any start does, and the session that lingers sleeps for it as
// for any other start. The subsession then starts in a VM of its own, and
// holds no place beside the sleeping session.
func TestASubsessionsStartAtTheAwakeLimitTakesAVMOfItsOwnOnceItsSessionSleeps(t *testing.T) {
	t.Parallel()
	e, rt, _ := newHelperEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Hour
		cfg.sleepAnyAgent = true
	})
	ctx := t.Context()
	parent := e.launchACP(t, "lead the work")
	waitItems(t, e.sched, parent.ID, "the session's turn", turnEnded("end_turn", 1))
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	beside := func() (*domain.Run, error) {
		return e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	}
	if _, err := beside(); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("the subsession's start at the limit = %v; want it to wait", err)
	}
	if helpers, held := e.holds(parent.ID); helpers != 0 || held != 0 {
		t.Fatalf("the start that waits left the session %d subsessions and %d held places, want none", helpers, held)
	}
	var child *domain.Run
	waitFor(t, "the subsession's start admitted once its session sleeps", func() bool {
		run, err := beside()
		if err != nil && !errors.Is(err, ErrAwakeLimit) {
			t.Errorf("the subsession's start that waits = %v; want it to wait or start", err)
		}
		child = run
		return err == nil || t.Failed()
	})
	if child == nil {
		t.FailNow()
	}
	e.opened(t, child.ID)
	if !e.asleep(parent.ID) {
		t.Fatal("the subsession started while its session, the one awake session of the limit, was awake")
	}
	if _, err := e.sched.cfg.HelperSlots.GetHelperSlot(ctx, child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the subsession's place = %v, want none", err)
	}
	rt.fakeRuntime.mu.Lock()
	sandboxes := rt.seq
	rt.fakeRuntime.mu.Unlock()
	if helpers, held := e.holds(parent.ID); sandboxes != 2 || helpers != 0 || held != 0 {
		t.Fatalf("%d sandboxes, %d subsessions beside the session and %d held places; want a sandbox of the subsession's own and nothing held", sandboxes, helpers, held)
	}
	if got := e.awakeRuns(); !slices.Equal(got, []domain.RunID{child.ID}) {
		t.Fatalf("awake sessions = %v; want only %s", got, child.ID)
	}
}

func TestSharedHelperAwakeChanges(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	changes := make(map[domain.RunID][]string)
	e, _, vms, parent, child := withHelper(t, func(cfg *Config) {
		cfg.AwakeChanged = func(c AwakeChange) {
			mu.Lock()
			defer mu.Unlock()
			changes[c.Run] = append(changes[c.Run], c.From+"->"+c.To)
		}
	})
	ctx := t.Context()
	sibling := e.worksBeside(t, parent.ID, domain.LaunchOptions{})
	recovered(e.sched)
	parksCommit(vms)
	if err := e.sched.Pause(ctx, child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	checkHelperAwakeRuns(t, e.sched, parent.ID, sibling.ID)
	if err := e.sched.Resume(ctx, child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.MoveHelperOut(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	checkHelperAwakeRuns(t, e.sched, parent.ID, sibling.ID)
	if err := e.sched.Kill(ctx, sibling.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for run, want := range map[domain.RunID][]string{
		parent.ID:  {"none->awake"},
		child.ID:   {"none->awake", "awake->asleep", "asleep->awake", "awake->none"},
		sibling.ID: {"none->awake", "awake->none"},
	} {
		if got := changes[run]; !slices.Equal(got, want) {
			t.Errorf("awake changes for %s = %v, want %v", run, got, want)
		}
	}
}

func checkHelperAwakeRuns(t *testing.T, s *Scheduler, want ...domain.RunID) {
	t.Helper()
	var got []domain.RunID
	for _, session := range s.AwakeSessions() {
		got = append(got, session.Run)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("awake runs = %v, want %v", got, want)
	}
}
