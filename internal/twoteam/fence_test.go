package twoteam

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// silence runs the fence for d, one tick a second from from. Team B's
// controller answers every heartbeat; team A's never does. It returns the
// second at which team A's slice first read frozen, or -1.
func (b *bench) silence(from time.Time, d time.Duration) (frozenAt int) {
	b.t.Helper()
	frozenAt = -1
	for s := 1; s <= int(d/time.Second); s++ {
		now := from.Add(time.Duration(s) * time.Second)
		if err := b.fence.Heartbeat(b.b.team, now, false); err != nil {
			b.t.Fatal(err)
		}
		_ = b.fence.Tick(context.Background(), now)
		if frozenAt < 0 && b.m.isFrozen(b.a.team) {
			frozenAt = s
		}
	}
	return frozenAt
}

func (b *bench) watchBoth() {
	b.fence.Watch(b.a.team, start)
	b.fence.Watch(b.b.team, start)
}

// untouched fails the test when anything acted on team B's slice or taps.
func (b *bench) untouched(what string) {
	b.t.Helper()
	if acts := b.m.on(b.b.team); len(acts) != 0 {
		b.t.Errorf("%s: team B's slice or taps were acted on: %v", what, acts)
	}
	if b.fence.State(b.b.team) != workercheck.FenceOpen || !b.fence.Forwarding(b.b.team) {
		b.t.Errorf("%s: team B is fenced", what)
	}
}

func groupFreeze(t *testing.T) {
	b := newBench(t)
	b.watchBoth()
	if at := b.silence(start, 40*time.Second); at < 0 {
		t.Fatal("control: team A was never frozen")
	}
	b.untouched("team A's freeze")
	if b.m.isFrozen(b.b.team) {
		t.Error("team B's slice is frozen")
	}
}

var g11 = []ruleCase{
	{name: "lost-controller-freezes-its-team-only", run: func(t *testing.T) {
		b := newBench(t)
		la := b.link(b.a)
		b.watchBoth()
		if b.silence(start, 9*time.Second); len(b.m.on(b.a.team)) != 0 {
			t.Fatalf("before 10 s of silence team A saw %v", b.m.on(b.a.team))
		}
		if b.silence(start.Add(9*time.Second), time.Second); !slices.Equal(b.m.on(b.a.team), []string{"block"}) {
			t.Fatalf("at 10 s team A saw %v, want new connections blocked", b.m.on(b.a.team))
		}
		at := b.silence(start.Add(10*time.Second), 26*time.Second)
		if at < 0 || 10+at > 36 {
			t.Fatalf("team A frozen %d s after its controller went silent, want within 36", 10+at)
		}
		if 10+at < 30 {
			t.Fatalf("team A frozen at %d s, before the grace of 30", 10+at)
		}
		if !slices.Equal(b.m.on(b.a.team), []string{"block", "freeze"}) || b.fence.Forwarding(b.a.team) {
			t.Errorf("team A saw %v, forwarding %v", b.m.on(b.a.team), b.fence.Forwarding(b.a.team))
		}
		b.untouched("team A's fence")

		// A heartbeat does not lift a fence, and neither does a thaw that
		// is not on a live link at the current epoch.
		now := start.Add(40 * time.Second)
		if err := b.fence.Heartbeat(b.a.team, now, false); err != nil || !b.m.isFrozen(b.a.team) {
			t.Errorf("a late heartbeat thawed team A: %v", err)
		}
		b.w.CloseLink(la)
		if err := b.fence.Thaw(b.w, la, now); err == nil || !b.m.isFrozen(b.a.team) {
			t.Errorf("a thaw on a closed link: %v", err)
		}
		if err := b.fence.Thaw(b.w, b.link(b.b), now); err != nil || !b.m.isFrozen(b.a.team) {
			t.Errorf("a thaw on team B's link reached team A: %v", err)
		}
		if err := b.fence.Thaw(b.w, b.link(b.a), now); err != nil || b.m.isFrozen(b.a.team) || !b.fence.Forwarding(b.a.team) {
			t.Errorf("control: a thaw on team A's live link: %v", err)
		}
	}},
	{name: "unconfirmed-freeze-cuts-its-taps-only", run: func(t *testing.T) {
		b := newBench(t)
		b.watchBoth()
		b.m.unconfirmed = b.a.team
		b.silence(start, 31*time.Second)
		acts := b.m.on(b.a.team)
		if !slices.Contains(acts, "cut") || b.fence.Forwarding(b.a.team) {
			t.Fatalf("a freeze that did not confirm: team A saw %v, forwarding %v", acts, b.fence.Forwarding(b.a.team))
		}
		b.untouched("team A's unconfirmed freeze")
		b.m.unconfirmed = ""
		if at := b.silence(start.Add(31*time.Second), 2*time.Second); at < 0 {
			t.Error("the freeze was not tried again")
		}
	}},
	{name: "operation-in-flight", run: func(t *testing.T) {
		b := newBench(t)
		b.watchBoth()
		done, err := b.fence.Begin(b.a.team)
		if err != nil {
			t.Fatal(err)
		}
		if at := b.silence(start, 32*time.Second); at >= 0 {
			t.Fatal("team A's slice was frozen under an operation in flight")
		}
		if acts := b.m.on(b.a.team); !slices.Contains(acts, "cut") || b.fence.Forwarding(b.a.team) {
			t.Fatalf("with an operation in flight at 30 s team A saw %v", acts)
		}
		if _, err := b.fence.Begin(b.a.team); err == nil {
			t.Error("a new operation began on a fenced team")
		}
		done()
		if at := b.silence(start.Add(32*time.Second), time.Second); at < 0 {
			t.Error("the freeze did not follow the end of the operation")
		}
		b.untouched("team A's operation")
	}},
	{name: "planned-restart", run: func(t *testing.T) {
		b := newBench(t)
		b.watchBoth()
		if err := b.fence.Heartbeat(b.a.team, start, true); err != nil {
			t.Fatal(err)
		}
		if at := b.silence(start, 59*time.Second); at >= 0 {
			t.Fatalf("a planned restart was fenced at %d s, before 60", at)
		}
		if !slices.Equal(b.m.on(b.a.team), []string{"block"}) {
			t.Errorf("during a planned restart team A saw %v, want new connections blocked at 10 s", b.m.on(b.a.team))
		}
		if at := b.silence(start.Add(59*time.Second), 2*time.Second); at < 0 {
			t.Fatal("a planned restart of over 60 s was not fenced")
		}
		// Back, and "restarting" again inside 10 minutes: the plain grace.
		again := start.Add(2 * time.Minute)
		if err := b.fence.Thaw(b.w, b.link(b.a), again); err != nil {
			t.Fatal(err)
		}
		if err := b.fence.Heartbeat(b.a.team, again, true); err != nil {
			t.Fatal(err)
		}
		if at := b.silence(again, 31*time.Second); at < 0 || at > 31 {
			t.Errorf("a second planned restart inside 10 minutes got more than the plain grace: frozen at %d", at)
		}
		b.untouched("team A's restarts")
	}},
}

var g12 = []ruleCase{
	{name: "restarted-agent-thaws-only-with-current-controller", run: func(t *testing.T) {
		b := newBench(t)
		b.create(b.link(b.a), b.a, "a1")
		b.create(b.link(b.b), b.b, "b1")

		// The agent dies: the system freezes the slice above every team.
		// It starts again with team A's controller down.
		b.restart()
		var teams []teamkey.Key
		for _, name := range b.w.Teams() {
			teams = append(teams, teamkey.Key(name))
		}
		if len(teams) != 2 {
			t.Fatalf("the restarted agent knows teams %v, want both", teams)
		}
		if err := b.fence.Recover(context.Background(), teams, start); err != nil {
			t.Fatal(err)
		}
		for _, c := range []controller{b.a, b.b} {
			if !b.m.isFrozen(c.team) || b.fence.Forwarding(c.team) {
				t.Fatalf("after the restart team %s is not held before the freeze above is lifted", c.team)
			}
		}
		// Only now may the caller lift the freeze above. Team B's
		// controller is up and thaws its team.
		lb := b.link(b.b)
		if err := b.fence.Thaw(b.w, lb, start); err != nil || b.m.isFrozen(b.b.team) {
			t.Fatalf("team B's thaw: %v", err)
		}
		if _, err := b.w.VM(lb, "b1"); err != nil {
			t.Errorf("team B's session after the restart: %v", err)
		}
		b.silence(start, 5*time.Minute)
		if !b.m.isFrozen(b.a.team) || slices.Contains(b.m.on(b.a.team), "thaw") {
			t.Errorf("team A ran with its controller down: %v", b.m.on(b.a.team))
		}
		// Team A's controller comes back restored, at a higher epoch. A
		// copy of it still at the old epoch cannot thaw.
		restored := b.a
		restored.epoch = 8
		lnew := b.link(restored)
		stale, _, err := b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
		if err == nil {
			t.Fatalf("a link at the old epoch opened: %+v", stale)
		}
		if err := b.fence.Thaw(b.w, stale, start); err == nil || !b.m.isFrozen(b.a.team) {
			t.Errorf("a thaw at the old epoch: %v", err)
		}
		if err := b.fence.Thaw(b.w, lnew, start); err != nil || b.m.isFrozen(b.a.team) {
			t.Errorf("control: team A's thaw at the current epoch: %v", err)
		}
	}},
}
