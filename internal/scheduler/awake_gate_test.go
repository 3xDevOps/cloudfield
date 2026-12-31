package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (e *testEnv) setAwake(t *testing.T, settings domain.AwakeSettings) {
	t.Helper()
	if err := e.db.SetAwakeSettings(t.Context(), "", settings); err != nil {
		t.Fatal(err)
	}
}

func (e *testEnv) awakeRuns() []domain.RunID {
	var ids []domain.RunID
	for _, h := range e.sched.AwakeSessions() {
		ids = append(ids, h.Run)
	}
	return ids
}

// At a limit of 2 a third start is refused as a start that waits, with the
// count, and the two holders are listed. A pause frees an awake session,
// and the paused session's resume then waits in its turn.
func TestAtTheAwakeLimitAThirdStartWaitsAndTheHoldersAreListed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	first, _ := e.launchFake(t, "first")
	second, _ := e.launchFake(t, "second")
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})

	_, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "third", "fake", domain.LaunchTUI)
	var refusal *AwakeRefusal
	if !errors.As(err, &refusal) || err.Error() != "Waiting for a free session. 2 of 2 awake." || !IsCapacityRefusal(err) {
		t.Fatalf("third start at a limit of 2 = %v; want it to wait for a free session", err)
	}
	if got := e.awakeRuns(); len(got) != 2 || !slices.Contains(got, first.ID) || !slices.Contains(got, second.ID) {
		t.Fatalf("awake sessions = %v; want %s and %s", got, first.ID, second.ID)
	}

	if err = e.sched.Pause(ctx, first.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	third, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "third", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("third start after a pause = %v; want it started", err)
	}
	if got := e.awakeRuns(); len(got) != 2 || !slices.Contains(got, second.ID) || !slices.Contains(got, third.ID) {
		t.Fatalf("awake sessions after the pause = %v; want %s and %s", got, second.ID, third.ID)
	}
	if err = e.sched.Resume(ctx, first.ID, e.member.ID); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("resume of the paused session at the limit = %v; want it to wait for a free session", err)
	}
	if !e.sched.Paused(first.ID) {
		t.Fatal("the session whose resume was refused is no longer paused")
	}
}

// With no setting the gate admits every start and lists nothing as waiting.
func TestWithNoAwakeSettingEveryStartIsAdmitted(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	for range 3 {
		hold, err := e.sched.admitAwake(t.Context(), domain.StartAsk{Run: "run-waits", Member: e.member.ID})
		if err != nil || hold.s != nil {
			t.Fatalf("admitAwake with no setting = %+v, %v; want no hold and no refusal", hold, err)
		}
	}
	order, err := e.sched.StartOrder(t.Context(), "test", []domain.StartAsk{{Run: "b", Unattended: true}, {Run: "a"}})
	if err != nil || !slices.Equal(order, []domain.RunID{"b", "a"}) || len(e.sched.awake.waiting) != 0 {
		t.Fatalf("StartOrder with no setting = %v, %v, %d waiting; want the asks as given and none kept", order, err, len(e.sched.awake.waiting))
	}
}

// A free awake session goes to the start that waits first in the order,
// not to the one that asks first.
func TestAFreeAwakeSessionGoesToTheEarlierStart(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	earlier := domain.StartAsk{Run: "run-earlier", Member: e.member.ID, AskedAt: time.Now().Add(-time.Hour)}
	later := domain.StartAsk{Run: "run-later", Member: e.member.ID, AskedAt: time.Now()}
	helper := domain.StartAsk{Run: "run-helper", Member: e.member.ID, Unattended: true, AskedAt: time.Now().Add(-2 * time.Hour)}
	order, err := e.sched.StartOrder(ctx, "test", []domain.StartAsk{helper, later, earlier})
	if err != nil || !slices.Equal(order, []domain.RunID{earlier.Run, later.Run, helper.Run}) {
		t.Fatalf("StartOrder = %v, %v; want the people's starts, the oldest first, then the helper's", order, err)
	}

	_, err = e.sched.admitAwake(ctx, later)
	var refusal *AwakeRefusal
	if !errors.As(err, &refusal) || !refusal.Behind || err.Error() != "Waiting for a free session. 0 of 1 awake. A start asked for earlier goes first." {
		t.Fatalf("the later start with a session free = %v; want it behind the earlier one", err)
	}
	hold, err := e.sched.admitAwake(ctx, earlier)
	if err != nil {
		t.Fatalf("the earlier start = %v; want it admitted", err)
	}
	if _, err = e.sched.admitAwake(ctx, later); !errors.As(err, &refusal) || refusal.Behind || refusal.Awake != 1 {
		t.Fatalf("the later start while the earlier one starts = %v; want 1 of 1 awake", err)
	}
	hold.release()
	if hold, err = e.sched.admitAwake(ctx, later); err != nil {
		t.Fatalf("the later start once the earlier one failed = %v; want it admitted", err)
	}
	hold.release()
}

func TestOrderStarts(t *testing.T) {
	t.Parallel()
	at := func(minutes int) time.Time { return time.Unix(0, 0).Add(time.Duration(minutes) * time.Minute) }
	asks := []domain.StartAsk{
		{Run: "helper-old", Member: "ada", Unattended: true, AskedAt: at(0)},
		{Run: "busy-member", Member: "ada", AskedAt: at(1)},
		{Run: "idle-member-new", Member: "bob", AskedAt: at(3)},
		{Run: "idle-member-old", Member: "bob", AskedAt: at(2)},
	}
	ids := func(asks []domain.StartAsk) (ids []domain.RunID) {
		for _, ask := range asks {
			ids = append(ids, ask.Run)
		}
		return ids
	}
	awake := map[domain.MemberID]int{"ada": 2}
	if got, want := ids(orderStarts(slices.Clone(asks), awake, 0)), []domain.RunID{"idle-member-old", "idle-member-new", "busy-member", "helper-old"}; !slices.Equal(got, want) {
		t.Errorf("order = %v; want %v: people first, the member with the fewest awake, then the oldest", got, want)
	}
	if got, want := ids(orderStarts(slices.Clone(asks), awake, peopleBeforeUnattended)), []domain.RunID{"helper-old", "idle-member-old", "idle-member-new", "busy-member"}; !slices.Equal(got, want) {
		t.Errorf("order after %d starts for people = %v; want %v: one unattended start goes", peopleBeforeUnattended, got, want)
	}
}

// The CPU floor refuses the start that would leave the awake sessions less
// than the floor each of the physical cores the host reserve leaves.
func TestTheCPUFloorRefusesAStartForRoom(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 1.5, HostCPUReserve: 1})
	first, err := e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-a", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-b", Member: e.member.ID})
	if err != nil {
		t.Fatalf("second start at 1.5 cores each of 3 = %v; want it admitted", err)
	}
	_, err = e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-c", Member: e.member.ID})
	const want = "Waiting for room on the server. 2 awake sessions at 1.5 cores each leave no core for another: the server has 4 cores, 1 kept for the host."
	if err == nil || err.Error() != want || !IsCapacityRefusal(err) {
		t.Fatalf("third start = %v; want %q", err, want)
	}
	first.release()
	second.release()

	// Three sessions at 1.1 cores fit the 3.3 cores a reserve of 0.7 leaves.
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 1.1, HostCPUReserve: 0.7})
	var holds []awakeHold
	for _, run := range []domain.RunID{"run-a", "run-b", "run-c"} {
		hold, admitErr := e.sched.admitAwake(ctx, domain.StartAsk{Run: run, Member: e.member.ID})
		if admitErr != nil {
			t.Fatalf("start %s at 1.1 cores each of 3.3 = %v; want it admitted: three fit exactly", run, admitErr)
		}
		holds = append(holds, hold)
	}
	if _, err = e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-d", Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("fourth start at 1.1 cores each of 3.3 = %v; want it to wait for room", err)
	}
	for _, hold := range holds {
		hold.release()
	}
}

// A controller's sessions run on workers, so its own cores and host reserve
// hold up no launch, resume or wake.
func TestAControllersOwnCoresHoldUpNoStart(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 1, true }
	t.Cleanup(func() { hostCores = cores })
	e := newTestEnv(t, func(cfg *Config) { cfg.ControllerOnly = true })
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 1, HostCPUReserve: 1})
	first, _ := e.launchFake(t, "first")
	e.launchFake(t, "second")
	if err := e.sched.Pause(ctx, first.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(ctx, first.ID, e.member.ID); err != nil {
		t.Fatalf("resume on a controller of 1 core = %v; want it admitted", err)
	}
	hold, err := e.sched.admitWake(ctx, domain.StartAsk{Run: "run-wakes", Member: e.member.ID})
	if err != nil {
		t.Fatalf("wake on a controller of 1 core = %v; want it admitted", err)
	}
	if got := e.awakeRuns(); len(got) != 3 {
		t.Errorf("awake sessions = %v; want the two sessions and the wake counted", got)
	}
	hold.release()
}

// A controller keeps the limits that are not its machine's: the CPU limit a
// session needs under the floor, the start brakes and the awake limit.
func TestAControllerKeepsItsOtherStartLimits(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 1, true }
	t.Cleanup(func() { hostCores = cores })
	e := newTestEnv(t, func(cfg *Config) { cfg.ControllerOnly = true })
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2, CPUFloor: 1, HostCPUReserve: 1, StartBrakes: true})

	var floor *CPUFloorRefusal
	if err := e.sched.checkCPUFloor(ctx, domain.RunLimits{CPUs: 0.5}); !errors.As(err, &floor) {
		t.Errorf("a session limited to 0.5 cores under a floor of 1 = %v; want it refused", err)
	}

	e.sched.awake.mu.Lock()
	e.sched.awake.starts = slices.Repeat([]time.Time{time.Now().UTC()}, 6)
	e.sched.awake.mu.Unlock()
	var brake *StartBrakeRefusal
	if _, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-braked", Member: e.member.ID, Unattended: true}); !errors.As(err, &brake) || brake.Began != 6 {
		t.Errorf("unattended start with 6 begun this minute = %v; want the start limit to hold it", err)
	}

	for _, run := range []domain.RunID{"run-a", "run-b"} {
		if _, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: run, Member: e.member.ID}); err != nil {
			t.Fatalf("start %s at a limit of 2 = %v; want it admitted", run, err)
		}
	}
	for name, admit := range map[string]func(context.Context, domain.StartAsk) (awakeHold, error){
		"launch": e.sched.admitLaunch, "resume": e.sched.admitAwake, "wake": e.sched.admitWake,
	} {
		var full *AwakeRefusal
		if _, err := admit(ctx, domain.StartAsk{Run: domain.RunID("run-" + name), Member: e.member.ID}); !errors.As(err, &full) || full.Room || full.Awake != 2 || full.Limit != 2 {
			t.Errorf("a %s at the awake limit = %v; want it to wait for one of 2 awake sessions", name, err)
		}
	}
}

// A start that finds no awake session free puts to sleep at once a session
// that only lingers, long before its sleep delay, and takes the session it
// frees; the wake of the one that slept then waits in its turn and is made
// when that session ends.
func TestAStartThatWaitsPutsALingeringSessionToSleep(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Hour
		cfg.sleepAnyAgent = true
	})
	ctx := t.Context()
	lingering := e.launchACP(t, "lingers")
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})

	if _, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "waits", "fake", domain.LaunchACP); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("start at the limit = %v; want it to wait", err)
	}
	// The queues try a start that waits again, and each try yields again:
	// the first found the session still at work on its opening.
	var started *domain.Run
	waitFor(t, "the start admitted once the lingering session sleeps", func() bool {
		run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "waits", "fake", domain.LaunchACP)
		if err != nil && !errors.Is(err, ErrAwakeLimit) {
			t.Errorf("start that waits = %v; want it to wait or start", err)
		}
		started = run
		return err == nil || t.Failed()
	})
	e.opened(t, started.ID)
	if got := e.awakeRuns(); !slices.Equal(got, []domain.RunID{started.ID}) {
		t.Fatalf("awake sessions = %v; want only %s", got, started.ID)
	}
	if err := e.sched.WakeRun(ctx, lingering.ID, e.member.ID); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("wake of the session that slept, at the limit = %v; want it to wait", err)
	}
	// No queue holds a wake: the scheduler wakes the session when the
	// session ahead of it frees its awake session.
	if err := e.sched.Kill(ctx, started.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session whose wake waited wakes once a session is free", func() bool {
		return slices.Equal(e.awakeRuns(), []domain.RunID{lingering.ID}) && !e.asleep(lingering.ID)
	})
}

// With the start brakes on, the seventh unattended start of a minute waits,
// a person's start passes until twice the limit began, waits until four
// times and is refused beyond, each with the time the next may begin.
func TestStartBrakes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	brakes := startBrakes(2, 1)
	began := func(n int) *awakeGate {
		g := &awakeGate{}
		for i := range n {
			g.starts = append(g.starts, now.Add(time.Duration(i-n)*time.Second))
		}
		return g
	}
	for _, c := range []struct {
		began      int
		unattended bool
		wait, pass bool
		frees      time.Duration
	}{
		{began: 5, unattended: true, pass: true},
		{began: 6, unattended: true, wait: true, frees: 54 * time.Second},
		{began: 11, pass: true},
		{began: 12, wait: true, frees: 48 * time.Second},
		{began: 24, frees: 36 * time.Second},
	} {
		got := began(c.began).brakeLocked(brakes, domain.StartAsk{Run: "r", Unattended: c.unattended}, now)
		if c.pass {
			if got != nil {
				t.Errorf("%d began, unattended %t: %v; want the start to pass", c.began, c.unattended, got)
			}
			continue
		}
		if got == nil || got.Wait != c.wait || got.Limit != 6 || got.Window != "minute" || !got.Frees.Equal(now.Add(c.frees)) || errors.Is(got, ErrAwakeLimit) != c.wait {
			t.Errorf("%d began, unattended %t: %+v; want wait %t and the next start in %s", c.began, c.unattended, got, c.wait, c.frees)
		}
	}
	if got := began(31).brakeLocked(startBrakes(100, 1), domain.StartAsk{Unattended: true}, now); got == nil || got.Window != "hour" || got.Limit != 30 {
		t.Errorf("31 began in the hour: %+v; want the hour's limit of 30 to hold an unattended start", got)
	}

	e := newTestEnv(t, nil)
	e.setAwake(t, domain.AwakeSettings{StartBrakes: true})
	e.sched.awake.starts = began(6).starts
	for i := range e.sched.awake.starts {
		e.sched.awake.starts[i] = time.Now().UTC()
	}
	if _, err := e.sched.admitLaunch(t.Context(), domain.StartAsk{Run: "run-a", Member: e.member.ID, Unattended: true}); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("unattended start with 6 begun this minute = %v; want it to wait", err)
	}
	hold, err := e.sched.admitLaunch(t.Context(), domain.StartAsk{Run: "run-b", Member: e.member.ID})
	if err != nil || len(e.sched.awake.starts) != 7 {
		t.Fatalf("a person's start with 6 begun this minute = %v, %d counted; want it admitted and counted", err, len(e.sched.awake.starts))
	}
	hold.release()
	if _, err = e.sched.admitAwake(t.Context(), domain.StartAsk{Run: "run-c", Member: e.member.ID, Unattended: true}); err != nil {
		t.Fatalf("a resume with the brakes on = %v; want it never counted or held", err)
	}

	// Members who may start no session raise no limit.
	for range 3 {
		viewer := &domain.Member{DisplayName: "Vi", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleViewer}
		if err = e.db.CreateMember(t.Context(), viewer); err != nil {
			t.Fatal(err)
		}
		if err = e.db.GrantWorkspace(t.Context(), e.ws.ID, viewer.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := e.sched.brakes(t.Context(), domain.AwakeSettings{StartBrakes: true}); err != nil || got[1].limit != 30 || got[2].limit != 120 {
		t.Fatalf("limits with three viewers = %+v, %v; want 30 an hour and 120 a day", got, err)
	}
}

// The server keeps max_spares spares across all its members: with the one
// it may keep made for Ada, none is made for Grace until the setting allows
// a second.
func TestTheSpareLimitIsSharedByAllMembers(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	apply := func(spares int) {
		t.Helper()
		e.setAwake(t, domain.AwakeSettings{MaxSpares: spares})
		if err := e.sched.ApplyAwakeSettings(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	apply(1)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitSpare(t)

	grace := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), grace); err != nil {
		t.Fatal(err)
	}
	home, err := e.cfg.Homes.Path(grace.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFiles(t, home, ".claude/.credentials.json")
	run, err := e.sched.Launch(t.Context(), e.ws.ID, grace.ID, grace.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	e.sched.goSpares(grace.ID)
	if kept := e.sched.sparesKept.Load(); kept != 1 {
		t.Fatalf("spares kept at a limit of 1 after a second member's launch = %d; want Ada's one", kept)
	}
	apply(2)
	e.sched.goSpares(grace.ID)
	if kept := e.sched.sparesKept.Load(); kept != 2 {
		t.Fatalf("spares kept once the limit is 2 = %d; want one more, for Grace", kept)
	}
	// Lowered again, the limit takes the spare past it once it is ready.
	waitFor(t, "the spare past a limit of 1 removed", func() bool {
		apply(1)
		return e.sched.sparesKept.Load() == 1
	})
}

// A released session's new sandbox that memory refuses waits with the message sent to it, and never
// gives up: past the start wait and across a server restart it keeps the
// time it was asked for and shows no failed start, and once memory is free
// the scheduler builds the sandbox and the agent gets the message, with no
// Resume.
func TestAReturnRefusedForMemoryWaitsPastTheStartWaitAndARestart(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	e.opened(t, run.ID)
	waitFor(t, "the release of the idle session", func() bool {
		return e.sched.Release(ctx, run.ID, e.member.ID) == nil
	})
	e.waitReleased(t, run.ID)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5, StartWait: time.Second})

	mr.setAvailable(100 << 20)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("Resume with 100 MiB available started a sandbox; want the memory refusal")
	}
	since := func(s *Scheduler) time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		if entry := s.runs[run.ID]; entry != nil && entry.returnWaits != nil {
			return entry.returnWaits.Since
		}
		return time.Time{}
	}
	asked := since(e.sched)
	if err := e.sched.ReturnWaits(ctx, run.ID); err != nil || asked.IsZero() {
		t.Fatalf("after the refusal: ReturnWaits = %v, asked %s; want the session to wait for room", err, asked)
	}
	if err := e.sched.ReturnWaits(ctx, "run-none"); !errors.Is(err, ErrNoLiveEnvironment) {
		t.Fatalf("ReturnWaits of no session = %v; want ErrNoLiveEnvironment", err)
	}
	_, post := heldRoom(t, e, run.ID)
	message := post("carry on")

	// Past the start wait the return still waits and shows no failed start.
	time.Sleep(1200 * time.Millisecond)
	e.sched.noteAwake("observed")
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || !since(e.sched).Equal(asked) || strings.HasPrefix(row.Reason, domain.SandboxNotStartedReasonPrefix) {
		t.Fatalf("past the start wait: row %+v, %v, asked %s; want the wait kept from %s and no failed start", row, err, since(e.sched), asked)
	}
	e.sched.awake.mu.Lock()
	place, kept := e.sched.awake.waiting[run.ID]
	e.sched.awake.mu.Unlock()
	if !kept || !place.ask.AskedAt.Equal(asked) {
		t.Fatalf("place in the order past the start wait = %+v, %t; want it kept from %s", place, kept, asked)
	}

	e.sched = e.restartACP(t)
	if !since(e.sched).Equal(asked) {
		t.Fatalf("the next server has the return asked at %s; want %s", since(e.sched), asked)
	}
	// It has its place before the next server admits its first start.
	e.sched.awake.mu.Lock()
	place, kept = e.sched.awake.waiting[run.ID]
	e.sched.awake.mu.Unlock()
	if !kept || !place.ask.AskedAt.Equal(asked) {
		t.Fatalf("place in the order as the next server starts = %+v, %t; want it kept from %s", place, kept, asked)
	}
	// The next server's room hands the message still held to its
	// scheduler, which holds it again for the sandbox.
	codexRoom(t, e, e.sched, run.ID)
	waitFor(t, "the next server to hold the message again", func() bool {
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		return e.sched.parked[run.ID] != nil && len(e.sched.parked[run.ID].prompts) == 1
	})
	created := func() int {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.seq
	}
	built := created()
	mr.setAvailable(24 << 30)
	waitFor(t, "the scheduler to build the sandbox that waited", func() bool {
		e.sched.noteAwake("observed")
		return e.sched.Sandbox(run.ID).State == protocol.SandboxAwake && !e.sched.returnWaits(run.ID)
	})
	waitCause(t, e, message, "", store.AgentDelivered)
	if n := created() - built; n != 1 {
		t.Fatalf("%d sandboxes were built for the return; want one", n)
	}
}

// With no awake setting a new sandbox that memory refuses waits too, and
// starts with no Resume once memory is free.
func TestWithNoAwakeSettingARefusedReturnWaits(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	e.opened(t, run.ID)
	waitFor(t, "the release of the idle session", func() bool {
		return e.sched.Release(ctx, run.ID, e.member.ID) == nil
	})
	e.waitReleased(t, run.ID)
	mr.setAvailable(100 << 20)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("Resume with 100 MiB available started a sandbox; want the memory refusal")
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || !e.sched.returnWaits(run.ID) || strings.HasPrefix(row.Reason, domain.SandboxNotStartedReasonPrefix) {
		t.Fatalf("after the refusal: row %+v, %v, waits %t; want a wait and no failed start", row, err, e.sched.returnWaits(run.ID))
	}
	mr.setAvailable(24 << 30)
	e.sched.mu.Lock()
	e.sched.runs[run.ID].returnRefused = time.Now().UTC().Add(-2 * returnRetryGap)
	e.sched.mu.Unlock()
	e.sched.awake.mu.Lock()
	delete(e.sched.awake.waiting, run.ID)
	e.sched.awake.mu.Unlock()
	waitFor(t, "the scheduler to build the sandbox that waited", func() bool {
		e.sched.noteAwake("observed")
		return e.sched.Sandbox(run.ID).State == protocol.SandboxAwake && !e.sched.returnWaits(run.ID)
	})
}

// With no awake limit, a refused sandbox that is not due for its next try
// holds up no other.
func TestAWaitingReturnHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	ctx := t.Context()
	var runs []domain.RunID
	for range 2 {
		run := e.launchACP(t, "say pong")
		e.opened(t, run.ID)
		waitFor(t, "the release of the idle session", func() bool {
			return e.sched.Release(ctx, run.ID, e.member.ID) == nil
		})
		e.waitReleased(t, run.ID)
		runs = append(runs, run.ID)
	}
	mr.setAvailable(100 << 20)
	for _, run := range runs {
		if err := e.sched.Resume(ctx, run, e.member.ID); !IsCapacityRefusal(err) {
			t.Fatalf("Resume with 100 MiB available = %v; want it refused for room", err)
		}
	}
	mr.setAvailable(24 << 30)
	older, younger := runs[0], runs[1]
	e.sched.mu.Lock()
	e.sched.runs[older].returnRefused = time.Now().UTC().Add(time.Hour)
	e.sched.runs[younger].returnRefused = time.Now().UTC().Add(-2 * returnRetryGap)
	e.sched.mu.Unlock()
	e.sched.awake.mu.Lock()
	clear(e.sched.awake.waiting)
	e.sched.awake.mu.Unlock()
	waitFor(t, "the younger session's sandbox", func() bool {
		e.sched.noteAwake("observed")
		return e.sched.Sandbox(younger).State == protocol.SandboxAwake
	})
	if sandbox := e.sched.Sandbox(older); sandbox.Step != protocol.SandboxStepWaitForRoom {
		t.Fatalf("the older session's sandbox = %+v; want it still waiting", sandbox)
	}
}

// A new session a start brake holds takes no place in the order: with one
// held, whether its queue named it or it asked itself, a resume that may
// go is admitted.
func TestAStartABrakeHoldsTakesNoTurnFromOneThatMayGo(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2, StartBrakes: true})
	ctx := t.Context()
	// 12 began this minute, twice the limit of 6: a person's start waits.
	e.sched.awake.mu.Lock()
	for range 12 {
		e.sched.awake.starts = append(e.sched.awake.starts, time.Now().UTC())
	}
	e.sched.awake.mu.Unlock()
	held := domain.StartAsk{Run: "run-held", Member: e.member.ID, AskedAt: time.Now().UTC().Add(-time.Hour)}
	waits := func() bool {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		_, ok := e.sched.awake.waiting[held.Run]
		return ok
	}

	if _, err := e.sched.StartOrder(ctx, "test", []domain.StartAsk{held}); err != nil || !waits() {
		t.Fatalf("StartOrder = %v, waits %t; want the queue's start noted", err, waits())
	}
	hold, err := e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-resumes", Member: e.member.ID})
	if err != nil {
		t.Fatalf("a resume behind a start the brake holds = %v; want it admitted", err)
	}
	hold.release()

	var brake *StartBrakeRefusal
	if _, err = e.sched.admitLaunch(ctx, held); !errors.As(err, &brake) || !brake.Wait || waits() {
		t.Fatalf("the held start = %v, in the order %t; want the brake's wait and no place in the order", err, waits())
	}
	if hold, err = e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-resumes", Member: e.member.ID}); err != nil {
		t.Fatalf("a resume after the held start asked itself = %v; want it admitted", err)
	}
	hold.release()
}

// With the start brakes on, at most max(20, 10 x awake limit) new sessions
// wait in the order when an unattended one asks: one past that is held
// outside the order, behind the ranked ones in its queue, and joins on a
// later try once a ranked one has started. A person's start and a wake are
// never held by it.
func TestUnattendedStartsPastTheWaitingLimitAreHeldOutsideTheOrder(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2, StartBrakes: true})
	ctx := t.Context()
	base := time.Now().UTC().Add(-time.Hour)
	var asks []domain.StartAsk
	for i := range 22 {
		asks = append(asks, domain.StartAsk{Run: domain.RunID(fmt.Sprintf("run-%02d", i)), Member: e.member.ID, Unattended: true, AskedAt: base.Add(time.Duration(i) * time.Second)})
	}
	ranked := func() int {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		return len(e.sched.awake.waiting)
	}

	order, err := e.sched.StartOrder(ctx, "test", asks)
	if err != nil || len(order) != 22 || !slices.Equal(order[20:], []domain.RunID{"run-20", "run-21"}) || ranked() != 20 {
		t.Fatalf("StartOrder = %v, %v, %d ranked; want 20 ranked and run-20, run-21 held behind them", order, err, ranked())
	}
	var brake *StartBrakeRefusal
	if _, err = e.sched.admitLaunch(ctx, asks[20]); !errors.As(err, &brake) || brake.Waiting != 20 || !errors.Is(err, ErrAwakeLimit) || ranked() != 20 {
		t.Fatalf("the 21st unattended start = %v, %d ranked; want it held as a start that waits, outside the order", err, ranked())
	}
	person := domain.StartAsk{Run: "run-person", Member: e.member.ID, AskedAt: base.Add(time.Minute)}
	hold, err := e.sched.admitLaunch(ctx, person)
	if err != nil {
		t.Fatalf("a person's start with 20 waiting = %v; want it admitted ahead of the unattended ones", err)
	}
	hold.release()
	if _, err = e.sched.admitWake(ctx, domain.StartAsk{Run: "run-wakes", Member: e.member.ID, Unattended: true}); errors.As(err, &brake) {
		t.Fatalf("an unattended wake with 20 waiting = %v; want no start brake on a wake", err)
	}
	e.sched.awake.mu.Lock()
	delete(e.sched.awake.waiting, "run-wakes")
	e.sched.awake.mu.Unlock()

	// The oldest ranked start goes, and the held one joins on its next try.
	if hold, err = e.sched.admitLaunch(ctx, asks[0]); err != nil {
		t.Fatalf("the oldest ranked start = %v; want it admitted", err)
	}
	hold.release()
	var behind *AwakeRefusal
	if _, err = e.sched.admitLaunch(ctx, asks[20]); !errors.As(err, &behind) || !behind.Behind || ranked() != 20 {
		t.Fatalf("the held start once one started = %v, %d ranked; want it in the order behind the earlier ones", err, ranked())
	}
}

func operatorPolicy(t *testing.T, file string) *operator.Policy {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

// sliceWeightRuntime holds a slice weight as systemd does, and fails each
// set while fail is set.
type sliceWeightRuntime struct {
	runtime.Runtime
	weight int
	fail   error
}

func (r *sliceWeightRuntime) SetSessionSliceWeight(_ context.Context, weight int) error {
	if r.fail == nil {
		r.weight = weight
	}
	return r.fail
}

func (r *sliceWeightRuntime) SessionSliceWeight(context.Context) (int, error) { return r.weight, nil }

func TestTheOperatorsPolicyCapsTheAwakeLimitAndReplacesTheSettingsItSets(t *testing.T) {
	t.Parallel()
	local := domain.AwakeSettings{MaxAwakeSessions: 8, MaxWaitingStarts: 4, StartWait: time.Hour, CPUFloor: 1, HostCPUReserve: 1, SessionSliceWeight: 200, MaxSpares: 5, StartBrakes: true}
	if got := EffectiveAwake(local, operator.Status{}); got != local {
		t.Errorf("with no operator = %+v; want the stored settings", got)
	}
	set := operator.Status{Limits: operator.Limits{AwakeSessions: 2}}
	set.Settings = operator.Settings{CPUFloorMillicores: 500, HostReserveMillicores: 2000, SessionSliceWeight: 300, WaitingPerMember: 6, WaitSeconds: 60, Spares: 3}
	want := domain.AwakeSettings{MaxAwakeSessions: 2, MaxWaitingStarts: 6, StartWait: time.Minute, CPUFloor: 0.5, HostCPUReserve: 2, SessionSliceWeight: 300, MaxSpares: 3, StartBrakes: true}
	if got := EffectiveAwake(local, set); got != want {
		t.Errorf("under the operator's policy = %+v; want %+v", got, want)
	}
	for stored, limit := range map[int]int{0: 2, 1: 1, 2: 2} {
		if got := EffectiveAwake(domain.AwakeSettings{MaxAwakeSessions: stored}, set).MaxAwakeSessions; got != limit {
			t.Errorf("a stored limit of %d under the operator's 2 = %d; want %d", stored, got, limit)
		}
	}

	// The operator's limit holds a start on a server with no setting stored.
	slice := &sliceWeightRuntime{weight: 50, fail: errors.New("no systemd")}
	e := newTestEnv(t, func(c *Config) {
		c.Operator = operatorPolicy(t, `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"awake_sessions":2},"settings":{"spares":3,"session_slice_weight":300}}`)
		slice.Runtime = c.Runtime
		c.Runtime = slice
	})
	ctx := t.Context()
	e.launchFake(t, "first")
	e.launchFake(t, "second")
	if _, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "third", "fake", domain.LaunchTUI); err == nil || err.Error() != "Waiting for a free session. 2 of 2 awake." {
		t.Fatalf("third start at the operator's limit of 2 = %v; want it to wait for a free session", err)
	}

	// A new generation changes the spares and the weight in force. One the
	// runtime refuses is not marked done, and the next call tries it again.
	e.setAwake(t, domain.AwakeSettings{MaxSpares: 5})
	if changed, err := e.sched.ApplyOperator(ctx); err == nil || changed || slice.weight != 50 {
		t.Fatalf("apply the runtime refuses = %t, %v, weight %d; want the error and the weight left at 50", changed, err, slice.weight)
	}
	slice.fail = nil
	if changed, err := e.sched.ApplyOperator(ctx); err != nil || !changed {
		t.Fatalf("apply tried again = %t, %v; want it in force", changed, err)
	}
	if spares := e.sched.maxSpares.Load(); spares != 3 || slice.weight != 300 {
		t.Fatalf("under the operator's settings: %d spares, weight %d; want 3 and 300", spares, slice.weight)
	}
	if changed, err := e.sched.ApplyOperator(ctx); err != nil || changed {
		t.Fatalf("apply of the generation in force = %t, %v; want nothing done", changed, err)
	}

	// A generation that sets neither puts the stored spares back and, with
	// no weight stored, the weight the slice had before the server set one.
	e.sched.cfg.Operator = operatorPolicy(t, `{"seq":2,"team_id":"tabcdefghijkl","operator-owns":false,"compute":"active","limits":{},"settings":{}}`)
	if changed, err := e.sched.ApplyOperator(ctx); err != nil || !changed {
		t.Fatalf("apply of the next generation = %t, %v; want it in force", changed, err)
	}
	if spares := e.sched.maxSpares.Load(); spares != 5 || slice.weight != 50 {
		t.Fatalf("after the operator set neither: %d spares, weight %d; want the stored 5 and the 50 from before", spares, slice.weight)
	}

	// A stored weight is set and, once cleared, gives way to the one before.
	for _, c := range []struct{ stored, want int }{{200, 200}, {400, 400}, {0, 50}} {
		e.setAwake(t, domain.AwakeSettings{SessionSliceWeight: c.stored})
		if err := e.sched.ApplyAwakeSettings(ctx); err != nil || slice.weight != c.want {
			t.Fatalf("a stored weight of %d: %v, weight %d; want %d", c.stored, err, slice.weight, c.want)
		}
	}
	if before, err := e.db.SliceWeightBefore(ctx); err != nil || before != 0 {
		t.Fatalf("weight kept for a restore after the restore = %d, %v; want none", before, err)
	}
}

// A queue's start that it can no longer try loses its place: with room on
// the server it holds up neither a younger unattended start nor, when the
// turn is an unattended one's, a person's.
func TestAStartItsQueueNoLongerTriesHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	for _, task := range []string{"first", "second", "third"} {
		e.launchFake(t, task)
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
	old := time.Now().UTC().Add(-time.Minute)
	stuck := domain.StartAsk{Run: "run-stuck", Member: e.member.ID, Unattended: true, AskedAt: old}
	younger := domain.StartAsk{Run: "run-younger", Member: e.member.ID, Unattended: true, AskedAt: old.Add(time.Second)}

	if _, err := e.sched.StartOrder(ctx, "subsessions", []domain.StartAsk{stuck, younger}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.admitLaunch(ctx, younger); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("the younger start while the older can be tried = %v; want it to wait its turn", err)
	}
	if _, err := e.sched.StartOrder(ctx, "launches", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.admitLaunch(ctx, younger); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("the younger start after another queue's pass = %v; want the older to keep its place", err)
	}
	order, err := e.sched.StartOrder(ctx, "subsessions", []domain.StartAsk{younger})
	if err != nil || !slices.Equal(order, []domain.RunID{younger.Run}) {
		t.Fatalf("StartOrder without the older = %v, %v; want the younger alone", order, err)
	}
	hold, err := e.sched.admitLaunch(ctx, younger)
	if err != nil {
		t.Fatalf("the younger start once the older is no longer tried = %v; want it admitted with 3 of 5 awake", err)
	}
	hold.release()

	e.sched.awake.mu.Lock()
	e.sched.awake.people = peopleBeforeUnattended
	e.sched.awake.mu.Unlock()
	person := domain.StartAsk{Run: "run-person", Member: e.member.ID}
	if _, err = e.sched.StartOrder(ctx, "subsessions", []domain.StartAsk{stuck}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.admitLaunch(ctx, person); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("a person's start at an unattended one's turn = %v; want it to wait behind it", err)
	}
	if _, err = e.sched.StartOrder(ctx, "subsessions", nil); err != nil {
		t.Fatal(err)
	}
	if hold, err = e.sched.admitLaunch(ctx, person); err != nil {
		t.Fatalf("a person's start once no unattended one is tried = %v; want it admitted", err)
	}
	hold.release()
}

// A start its queue no longer tries leaves the order at once: the next in
// line, of another queue, goes at the first free awake session, with no
// pass of the first queue in between.
func TestAStartItsQueueGaveUpHoldsUpNoOtherQueue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, gone, next string }{
		{"a cancelled launch before a resume", "launches", "resumes"},
		{"a resume no longer admitted before a launch", "resumes", "launches"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			ctx := t.Context()
			e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
			holder, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-holder", Member: e.member.ID})
			if err != nil {
				t.Fatal(err)
			}
			old := time.Now().UTC().Add(-time.Minute)
			gone := domain.StartAsk{Run: "run-gone", Member: e.member.ID, AskedAt: old}
			next := domain.StartAsk{Run: "run-next", Member: e.member.ID, AskedAt: old.Add(time.Second)}
			if err = errors.Join(e.sched.StartWaits(ctx, tc.gone, gone), e.sched.StartWaits(ctx, tc.next, next)); err != nil {
				t.Fatal(err)
			}
			holder.release()
			if _, err = e.sched.admitAwake(ctx, next); !errors.Is(err, ErrAwakeLimit) {
				t.Fatalf("the younger start while the older waits = %v; want it to wait its turn", err)
			}
			e.sched.StartLeft(tc.next, gone.Run)
			if _, err = e.sched.admitAwake(ctx, next); !errors.Is(err, ErrAwakeLimit) {
				t.Fatalf("the younger start after another queue dropped the older = %v; want only its own queue to", err)
			}
			e.sched.StartLeft(tc.gone, gone.Run)
			hold, err := e.sched.admitAwake(ctx, next)
			if err != nil {
				t.Fatalf("the younger start once the older left = %v; want it admitted", err)
			}
			hold.release()
		})
	}
}

// A place taken while a pass of its queue was listing the queue's starts
// outlasts that pass, whose list is older than it. The pass after drops a
// place still not listed.
func TestAPlaceTakenDuringAPassOutlastsIt(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	holder, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-holder", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-time.Minute)
	placed := domain.StartAsk{Run: "run-placed", Member: e.member.ID, AskedAt: old}
	later := domain.StartAsk{Run: "run-later", Member: e.member.ID, Unattended: true, AskedAt: old.Add(time.Second)}
	// The pass listed its queue, empty, before the place was taken.
	if err = e.sched.StartWaits(ctx, "launches", placed); err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.StartOrder(ctx, "launches", nil); err != nil {
		t.Fatal(err)
	}
	holder.release()
	if _, err = e.sched.admitLaunch(ctx, later); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("a later start of another queue after the older pass = %v; want it behind the place taken during the pass", err)
	}
	if _, err = e.sched.StartOrder(ctx, "launches", nil); err != nil {
		t.Fatal(err)
	}
	hold, err := e.sched.admitLaunch(ctx, later)
	if err != nil {
		t.Fatalf("the later start once a second pass did not list the place = %v; want it admitted", err)
	}
	hold.release()
}

// A schedule's start that found no awake session free keeps its place, so
// a person's later start does not take an unattended start's turn, and it
// is not made once it was asked for longer ago than starts wait.
func TestAScheduledStartKeepsItsPlaceUntilItsWaitIsOver(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1, StartWait: 5 * time.Second})
	holder, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-holder", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	fire := func(asked time.Time) error {
		_, launchErr := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "sweep", "fake", domain.LaunchTUI,
			domain.LaunchOptions{Scheduled: true, ReservedRunID: "run-scheduled", AskedAt: asked})
		return launchErr
	}
	if err = fire(time.Now().Add(-time.Second)); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("a schedule's start at 1 of 1 awake = %v; want it to wait", err)
	}
	holder.release()
	e.sched.awake.mu.Lock()
	e.sched.awake.people = peopleBeforeUnattended
	e.sched.awake.mu.Unlock()
	person := domain.StartAsk{Run: "run-person", Member: e.member.ID}
	if _, err = e.sched.admitLaunch(ctx, person); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("a person's start at the turn of the schedule's that waits = %v; want it behind", err)
	}
	if err = fire(time.Now().Add(-10 * time.Second)); !errors.Is(err, domain.ErrStartWaitOver) {
		t.Fatalf("the schedule's start 10 seconds after it was asked for, where starts wait 5 = %v; want it not made", err)
	}
	if _, err = e.db.GetRun(ctx, "run-scheduled"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the session of the start that was not made = %v; want none", err)
	}
	hold, err := e.sched.admitLaunch(ctx, person)
	if err != nil {
		t.Fatalf("the person's start once the schedule's wait is over = %v; want it admitted", err)
	}
	hold.release()
	if err = fire(time.Now()); err != nil {
		t.Fatalf("the schedule's next start with an awake session free = %v; want it made", err)
	}
	if _, err = e.db.GetRun(ctx, "run-scheduled"); err != nil {
		t.Fatalf("the session the schedule's start named: %v", err)
	}
}

func (e *testEnv) checkRunningSleeper(t *testing.T, run domain.RunID) {
	t.Helper()
	if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
		t.Errorf("awake sessions %v, want only %s", got, run)
	}
	other, err := e.sched.admitLaunch(t.Context(), domain.StartAsk{Member: e.member.ID})
	other.release()
	if !errors.Is(err, ErrAwakeLimit) {
		t.Errorf("another launch with the VM still running: %v, want the awake limit", err)
	}
}

func TestAwakeCountAfterFailedHalt(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, true)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	if !vr.Halted(t.Context(), cid) || len(e.awakeRuns()) != 0 {
		t.Fatal("a successful halt should free the place")
	}
	vr.setHaltErr(errors.New("no answer"))
	e.takeBack(t, p, run, "F5: one tree has no copy")
	if vr.Halted(t.Context(), cid) {
		t.Fatal("the VM halted")
	}
	e.checkRunningSleeper(t, run)
	vr.setHaltErr(nil)
	e.waitAwake(t, e.sched, run, cid, vr)
	if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
		t.Fatalf("awake after retry: %v", got)
	}
}

func TestAwakeCountAfterFailedUnload(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, true)
	run := e.finishedAsleep(t, 2*time.Hour)
	e.takeBack(t, p, run, "F5: one tree has no copy")
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	entry := e.entryOf(run)
	vr.saveMu.Lock()
	vr.saveErr = errors.New("cannot save")
	vr.saveMu.Unlock()
	haltErr := errors.New("cannot halt")
	vr.setHaltErr(haltErr)
	if err := e.sched.unloadIdle(t.Context(), entry); !errors.Is(err, haltErr) {
		t.Fatalf("failed unload: %v", err)
	}
	e.checkRunningSleeper(t, run)
	vr.setHaltErr(nil)
	vr.saveMu.Lock()
	vr.saveErr = nil
	vr.saveMu.Unlock()
	if err := e.sched.saveRecoveredAsleep(t.Context(), entry, vr); err != nil {
		t.Fatal(err)
	}
	if got := e.awakeRuns(); len(got) != 0 {
		t.Fatalf("after save: %v", got)
	}
}
