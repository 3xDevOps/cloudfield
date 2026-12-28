package scheduler

import (
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestUsageHeldLaunch(t *testing.T) {
	var mu sync.Mutex
	changes := make(map[domain.RunID][]AwakeChange)
	h := heldChildAsking(t, func(e *testEnv, svc *carry.Service) CarryStarts {
		e.sched.cfg.AwakeChanged = func(c AwakeChange) {
			mu.Lock()
			defer mu.Unlock()
			changes[c.Run] = append(changes[c.Run], c)
		}
		return svc
	})
	e, ctx := h.e, t.Context()
	checkHeld := func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		got := changes[h.child]
		if len(got) != 2 || got[0].From != "none" || got[0].To != "awake" || got[0].Cause != "start" ||
			got[1].From != "awake" || got[1].To != "none" || got[1].Cause != "held" || got[1].At.Before(got[0].At) {
			t.Fatalf("held launch changes: %+v", got)
		}
	}
	checkHeld()
	e.sched.noteAwake("observed")
	checkHeld()

	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	startsOnItsTask(t, e, h.child)
	waitFor(t, "the allowed session counted awake", func() bool {
		mu.Lock()
		defer mu.Unlock()
		got := changes[h.child]
		return len(got) == 3 && got[2].From == "none" && got[2].To == "awake"
	})
}

func TestUsageAwakeChanges(t *testing.T) {
	var mu sync.Mutex
	var got []AwakeChange
	e := newTestEnv(t, func(cfg *Config) {
		cfg.AwakeChanged = func(c AwakeChange) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, c)
		}
	})
	ctx := t.Context()
	r, _ := e.launchFake(t, "first")
	e.sched.noteAwake("observed")
	if err := e.sched.Pause(ctx, r.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	if err := e.sched.Resume(ctx, r.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	hold, err := e.sched.admitAwake(ctx, domain.StartAsk{Run: "other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	hold.release()
	launch, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	launch.name("named")
	launch.release()
	e.sched.noteAwake("observed")
	mu.Lock()
	defer mu.Unlock()
	want := []struct {
		run      domain.RunID
		from, to string
	}{
		{r.ID, "none", "awake"},
		{r.ID, "awake", "asleep"},
		{r.ID, "asleep", "awake"},
		{"other", "none", "awake"},
		{"other", "awake", "none"},
		{"named", "none", "awake"},
		{"named", "awake", "none"},
	}
	if len(got) != len(want) {
		t.Fatalf("changes: %+v", got)
	}
	for i, w := range want {
		c := got[i]
		if c.Run != w.run || c.Member != e.member.ID || c.From != w.from || c.To != w.to || c.At.IsZero() || c.Cause == "" || i > 0 && c.At.Before(got[i-1].At) {
			t.Errorf("change %d: %+v, want %+v", i, c, w)
		}
	}
}

func TestUsageRecoveryReplacesStaleSlots(t *testing.T) {
	var got []AwakeChange
	e := newTestEnv(t, func(cfg *Config) {
		cfg.AwakeAtStart = map[domain.RunID]domain.MemberID{"stale": "owner", "survivor": "owner"}
		cfg.AwakeChanged = func(c AwakeChange) { got = append(got, c) }
	})
	s := e.sched
	s.recovering.Store(true)
	s.noteUsage("removed")
	s.mu.Lock()
	for _, id := range []domain.RunID{"new", "survivor"} {
		s.runs[id] = &supervised{runID: id, memberID: "owner", status: domain.RunRunning}
	}
	s.mu.Unlock()
	s.noteAwake("recovery")
	s.recovering.Store(false)
	s.noteAwake("observed")
	if len(got) != 2 || got[0].Cause != "recovery" || got[0].Run != "stale" || got[0].To != "none" || got[1].Run != "new" || got[1].To != "awake" || got[0].At != got[1].At {
		t.Fatalf("recovery: %+v", got)
	}
}

func TestUsageSleepAndWake(t *testing.T) {
	events := make(chan AwakeChange, 8)
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		cfg.AwakeChanged = func(c AwakeChange) { events <- c }
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"awake", "asleep", "awake"} {
		select {
		case c := <-events:
			if c.Run != run.ID || c.To != want {
				t.Fatalf("want %s, got %+v", want, c)
			}
		default:
			t.Fatalf("missing transition to %s", want)
		}
	}
	if len(events) != 0 {
		t.Fatal("extra awake changes")
	}
}

func TestUsageObservationLeavesReturnsAlone(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.AwakeChanged = func(AwakeChange) {}
	})
	s := e.sched
	s.mu.Lock()
	for _, id := range []domain.RunID{"waiting", "running"} {
		s.runs[id] = &supervised{runID: id, memberID: e.member.ID, status: domain.RunRunning,
			gone: id == "waiting", returnWaits: &returnWait{Since: time.Now()}}
	}
	s.mu.Unlock()
	s.noteUsage("removed")
	s.awake.mu.Lock()
	defer s.awake.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.awake.waiting) != 0 || s.runs["running"].returnWaits == nil {
		t.Fatal("usage observation changed the return queue or cleared a return")
	}
}

func TestUsageSavedWake(t *testing.T) {
	events := make(chan AwakeChange, 8)
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) {
		cfg.AwakeChanged = func(c AwakeChange) { events <- c }
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if !e.sched.Sleep(run.ID).Saved {
		t.Fatal("session was not saved")
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, want := range [][2]string{{"none", "awake"}, {"awake", "asleep"}, {"asleep", "awake"}} {
		select {
		case c := <-events:
			if c.Run != run.ID || c.From != want[0] || c.To != want[1] {
				t.Fatalf("want %v, got %+v", want, c)
			}
		default:
			t.Fatalf("missing transition %v", want)
		}
	}
	if len(events) != 0 {
		t.Fatal("extra saved wake changes")
	}
}
