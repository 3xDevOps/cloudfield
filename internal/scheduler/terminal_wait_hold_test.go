package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// fakeTerminalWaits is the scheduler's RunWaits with a session's wait on a
// terminal switched by hand.
type fakeTerminalWaits struct {
	mu   sync.Mutex
	live map[domain.RunID]bool
	err  error
}

func (f *fakeTerminalWaits) EndRunWaits(context.Context, domain.RunID, string, time.Time) error {
	return nil
}

func (f *fakeTerminalWaits) HoldsAwake(_ context.Context, run domain.RunID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[run], f.err
}

func (f *fakeTerminalWaits) set(run domain.RunID, live bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live[run], f.err = live, err
}

func TestAVCPULimitNoticeIsHeldBackWhileTheSessionWaitsOnATerminal(t *testing.T) {
	t.Parallel()
	e, c, events, ahead := tellEnv(t, true)
	run := e.idleSession(t)
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{run.ID: true}}
	e.sched.UseRunWaits(waits)
	sample := func(at time.Duration, held bool) {
		*ahead = at
		e.sched.CPUHeld(t.Context(), run.ID, 4, held)
	}
	told := func() bool {
		t.Helper()
		size, err := e.sched.RunSize(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ep := range size.Episodes {
			if ep.Kind == "cpu" {
				return ep.Told
			}
		}
		t.Fatal("no vCPU episode recorded")
		return false
	}

	sample(0, true)
	sample(10*time.Minute, true)
	e.sched.TellHeldBack(t.Context(), run.ID)
	e.sched.retellLimits(t.Context())
	if got := c.noticesOf(run.ID); len(got) != 0 || told() {
		t.Fatalf("while the session waits on a terminal the agent was told %q", got)
	}

	target := oomTarget{e.cid(t, run.ID), e.ws.ID, run.ID}
	events("oom 0\noom_kill 0\n")
	e.sched.checkOOMKill(t.Context(), target)
	events("oom 1\noom_kill 1\n")
	e.sched.checkOOMKill(t.Context(), target)
	if got := c.noticesOf(run.ID); len(got) != 1 {
		t.Fatalf("a memory kill during the wait told the agent %q, want its one notice at once", got)
	}

	sample(12*time.Minute, false)
	waits.set(run.ID, false, nil)
	e.sched.TellHeldBack(t.Context(), run.ID)
	e.sched.TellHeldBack(t.Context(), run.ID)
	want := "Held: this session's team was at its 4 vCPUs for 10 minutes on end. Nothing failed: commands ran slower until the team used less CPU.\n" +
		"Next: " + e.sched.RunCLI(t.Context(), run.ID) + " size"
	got := c.noticesOf(run.ID)
	if len(got) != 2 || got[1] != want || !told() {
		t.Fatalf("after the wait ended the agent was told %q, want the held-back line once:\n%s", got, want)
	}
	sample(13*time.Minute, true)
	sample(23*time.Minute, true)
	if got := c.noticesOf(run.ID); len(got) != 2 {
		t.Fatalf("a later hold at the same limit told the agent again: %q", got)
	}
}

func TestAHoldThatOutlastsTheWaitIsToldAsItStands(t *testing.T) {
	t.Parallel()
	e, c, _, ahead := tellEnv(t, true)
	run := e.idleSession(t)
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{run.ID: true}}
	e.sched.UseRunWaits(waits)
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	*ahead = cpuHeldBeforeTold
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	waits.set(run.ID, false, nil)
	e.sched.TellHeldBack(t.Context(), run.ID)
	want := cpuLimitNotice(4000, e.sched.RunCLI(t.Context(), run.ID))
	if got := c.noticesOf(run.ID); len(got) != 1 || got[0] != want {
		t.Fatalf("the agent was told %q, want the line of a hold that still stands:\n%s", got, want)
	}
}

func TestAnUnreadableTerminalWaitHoldsTheLineBack(t *testing.T) {
	t.Parallel()
	e, c, _, ahead := tellEnv(t, true)
	run := e.idleSession(t)
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{}, err: errors.New("database is locked")}
	e.sched.UseRunWaits(waits)
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	*ahead = cpuHeldBeforeTold
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	e.sched.TellHeldBack(t.Context(), run.ID)
	if got := c.noticesOf(run.ID); len(got) != 0 {
		t.Fatalf("with the wait unreadable the agent was told %q", got)
	}
	waits.set(run.ID, false, nil)
	e.sched.TellHeldBack(t.Context(), run.ID)
	if got := c.noticesOf(run.ID); len(got) != 1 {
		t.Fatalf("once the wait reads as over the agent was told %q, want one line", got)
	}
}

func TestTheRetryWritesAHeldBackLineOnceTheWaitIsOver(t *testing.T) {
	t.Parallel()
	e, c, _, ahead := tellEnv(t, true)
	run := e.idleSession(t)
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{run.ID: true}}
	e.sched.UseRunWaits(waits)
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	*ahead = cpuHeldBeforeTold
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	e.sched.retellLimits(t.Context())
	if got := c.noticesOf(run.ID); len(got) != 0 {
		t.Fatalf("the retry told the agent %q during the wait", got)
	}
	waits.set(run.ID, false, nil)
	e.sched.retellLimits(t.Context())
	e.sched.retellLimits(t.Context())
	e.sched.TellHeldBack(t.Context(), run.ID)
	if got := c.noticesOf(run.ID); len(got) != 1 {
		t.Fatalf("after the wait the agent was told %q, want one line", got)
	}
}

func TestATerminalWaitKeepsTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{run.ID: true}}
	e.sched.UseRunWaits(waits)
	e.stayAwake(t, run.ID, "it waited on a terminal's exit")
	waits.set(run.ID, false, errors.New("database is locked"))
	e.stayAwake(t, run.ID, "its wait on a terminal could not be read")
	waits.set(run.ID, false, nil)
	e.sleepRun(t, run.ID)
}

func TestATerminalWaitHoldsTheSandboxFromRelease(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	waits := &fakeTerminalWaits{live: map[domain.RunID]bool{run.ID: true}}
	e.sched.UseRunWaits(waits)
	kept := func(why string) {
		t.Helper()
		e.unused(run.ID)
		e.sched.releaseIdle(t.Context())
		if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
			t.Fatalf("%s: sandbox %+v; want it kept", why, got)
		}
	}
	kept("the session waits on a terminal's exit")
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("a person's release during the wait: %v, want it refused", err)
	}
	waits.set(run.ID, false, errors.New("database is locked"))
	kept("the wait cannot be read")
	waits.set(run.ID, false, nil)
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
}
