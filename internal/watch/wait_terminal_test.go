package watch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const (
	incarnationA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	incarnationB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// fakeTerminals holds each run's terminals by name: the incarnation it was
// last started as and how its command stands.
type fakeTerminals struct {
	mu        sync.Mutex
	terminals map[string]fakeTerminal
	err       error
	reads     int
}

type fakeTerminal struct {
	incarnation string
	exit        TerminalExit
}

func (f *fakeTerminals) TerminalExit(_ context.Context, run domain.RunID, terminal, incarnation string) (TerminalExit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.err != nil {
		return TerminalExit{}, f.err
	}
	t, ok := f.terminals[string(run)+"/"+terminal]
	if !ok || t.incarnation != incarnation {
		return TerminalExit{}, nil
	}
	t.exit.Known = true
	return t.exit, nil
}

func (f *fakeTerminals) set(run domain.RunID, terminal, incarnation string, exit TerminalExit) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminals[string(run)+"/"+terminal] = fakeTerminal{incarnation: incarnation, exit: exit}
}

func (f *fakeTerminals) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func newWaitTerminalHarness(t *testing.T) (*waitHarness, *fakeTerminals) {
	t.Helper()
	h := newWaitHarness(t)
	terminals := &fakeTerminals{terminals: map[string]fakeTerminal{}}
	h.terminals = terminals
	h.restart()
	return h, terminals
}

func terminalExit(id, incarnation string) string {
	return "terminal:" + id + ":" + incarnation + ":exit"
}

func exitCode(code int) TerminalExit { return TerminalExit{Ended: true, ExitCode: &code} }

func (h *waitHarness) holdsAwake(run domain.RunID) bool {
	h.t.Helper()
	held, err := h.svc.HoldsAwake(h.ctx, run)
	if err != nil {
		h.t.Fatalf("HoldsAwake: %v", err)
	}
	return held
}

func TestATerminalsExitWakesItsRunOnceWithTheExitCode(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner := h.run(h.ada, "Build")
	terminals.set(owner.ID, "build", incarnationA, TerminalExit{})
	if resolved := h.mustReport(owner, terminalExit("build", incarnationA)); len(resolved) != 0 {
		t.Fatalf("resolved in the report = %+v, want none while the command runs", resolved)
	}
	if w := h.only(owner.ID); w.State != protocol.WaitPending || w.Observed.TerminalState != "running" {
		t.Fatalf("wait = %+v, want pending on a running terminal", w)
	}
	if !h.holdsAwake(owner.ID) {
		t.Fatal("a wait on a running terminal does not hold its session awake")
	}
	h.settle()
	if n := len(h.inbox.messages(owner.ID)); n != 0 {
		t.Fatalf("%d wakes while the command runs", n)
	}

	terminals.set(owner.ID, "build", incarnationA, exitCode(3))
	h.clock.advance(waitTerminalPoll)
	h.eventually("the wake", func() bool { return h.only(owner.ID).DeliveredAt != "" })
	h.clock.advance(waitTerminalPoll)
	h.settle()
	w := h.only(owner.ID)
	if w.State != protocol.WaitResolved || w.Outcome != "exited" || w.Observed.ExitCode == nil || *w.Observed.ExitCode != 3 {
		t.Fatalf("wait = %+v, want resolved as exited with code 3", w)
	}
	wakes := h.inbox.messages(owner.ID)
	if len(wakes) != 1 || !strings.Contains(wakes[0].body, "terminal build exited with code 3") {
		t.Fatalf("wakes = %+v, want one naming exit code 3", wakes)
	}
	if h.holdsAwake(owner.ID) {
		t.Fatal("a resolved wait still holds its session awake")
	}
}

func TestATerminalThatAlreadyExitedResolvesInTheReport(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner := h.run(h.ada, "Build")
	terminals.set(owner.ID, "build", incarnationA, exitCode(0))
	resolved := h.mustReport(owner, terminalExit("build", incarnationA))
	if len(resolved) != 1 || resolved[0].Outcome != "exited" || resolved[0].Observed.ExitCode == nil || *resolved[0].Observed.ExitCode != 0 {
		t.Fatalf("resolved = %+v, want the exit with code 0", resolved)
	}
	h.settle()
	if n := len(h.inbox.messages(owner.ID)); n != 0 {
		t.Fatalf("%d wakes for an exit the report returned", n)
	}
	if h.holdsAwake(owner.ID) {
		t.Fatal("a wait resolved in its report holds its session awake")
	}
}

func TestATerminalEndedAnyOtherWayIsNotAnExitCode(t *testing.T) {
	t.Parallel()
	code := 143
	for name, tc := range map[string]struct {
		after       func(*fakeTerminals, domain.RunID)
		outcome     string
		body        string
		withoutCode bool
	}{
		"stopped by hand": {
			after: func(f *fakeTerminals, run domain.RunID) {
				f.set(run, "build", incarnationA, TerminalExit{Ended: true, ExitCode: &code, Stopped: true})
			},
			outcome: "stopped", body: "terminal build was stopped; its command ended with exit code 143",
		},
		"sandbox ended": {
			after: func(f *fakeTerminals, run domain.RunID) {
				f.set(run, "build", incarnationA, TerminalExit{Ended: true, Reason: "session sandbox exited; command exit status unavailable"})
			},
			outcome: "lost", body: "terminal build ended and left no exit status", withoutCode: true,
		},
		"started again": {
			after: func(f *fakeTerminals, run domain.RunID) {
				f.set(run, "build", incarnationB, TerminalExit{})
			},
			outcome: "lost", body: "terminal build no longer exists at that incarnation", withoutCode: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, terminals := newWaitTerminalHarness(t)
			owner := h.run(h.ada, "Build")
			terminals.set(owner.ID, "build", incarnationA, TerminalExit{})
			h.mustReport(owner, terminalExit("build", incarnationA))
			tc.after(terminals, owner.ID)
			h.clock.advance(waitTerminalPoll)
			h.eventually("the wake", func() bool { return h.only(owner.ID).DeliveredAt != "" })
			w := h.only(owner.ID)
			if w.State != protocol.WaitResolved || w.Outcome != tc.outcome || (w.Observed.ExitCode == nil) != tc.withoutCode {
				t.Fatalf("wait = %+v, want resolved as %s", w, tc.outcome)
			}
			wakes := h.inbox.messages(owner.ID)
			if len(wakes) != 1 || !strings.Contains(wakes[0].body, tc.body) {
				t.Fatalf("wakes = %+v, want one saying %q", wakes, tc.body)
			}
			if tc.withoutCode && strings.Contains(wakes[0].body, "exit code") {
				t.Fatalf("wake names an exit code the command never left: %s", wakes[0].body)
			}
		})
	}
}

func TestAWaitOnATerminalTheRunDoesNotHaveIsRefused(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner, other := h.run(h.ada, "Build"), h.run(h.ada, "Other")
	terminals.set(other.ID, "build", incarnationA, TerminalExit{})
	terminals.set(owner.ID, "build", incarnationB, TerminalExit{})
	for name, until := range map[string]string{
		"another run's terminal": terminalExit("build", incarnationA),
		"no such terminal":       terminalExit("tests", incarnationB),
	} {
		if err := h.register(owner, name, until); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "has no terminal") {
			t.Fatalf("%s: register = %v, want it refused as not this session's terminal", name, err)
		}
	}
	if len(h.waits(owner.ID)) != 0 || h.holdsAwake(owner.ID) {
		t.Fatal("a refused wait was recorded")
	}
}

func TestTerminalWaitsAreOffUnlessTheServerReadsTerminals(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	owner := h.run(h.ada, "Build")
	err := h.register(owner, "k", terminalExit("build", incarnationA))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "terminal-waits is off") {
		t.Fatalf("register = %v, want it refused naming the switch", err)
	}
}

func TestATerminalReadThatFailsNeitherWakesNorDropsTheWait(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner := h.run(h.ada, "Build")
	terminals.set(owner.ID, "build", incarnationA, TerminalExit{})
	h.mustReport(owner, terminalExit("build", incarnationA))
	terminals.fail(errors.New("exec helper unreachable"))
	h.clock.advance(waitTerminalPoll)
	h.eventually("a failed read", func() bool { return h.only(owner.ID).ConsecutiveFailures >= 1 })
	if w := h.only(owner.ID); w.State != protocol.WaitPending || !strings.Contains(w.LastError, "exec helper unreachable") {
		t.Fatalf("wait = %+v, want pending with the read's error", w)
	}
	if !h.holdsAwake(owner.ID) {
		t.Fatal("a failed read released the session")
	}
	terminals.fail(nil)
	terminals.set(owner.ID, "build", incarnationA, exitCode(1))
	h.clock.advance(maxBackoff)
	h.eventually("the wake", func() bool { return h.only(owner.ID).DeliveredAt != "" })
	if w := h.only(owner.ID); w.Outcome != "exited" || w.ConsecutiveFailures != 0 {
		t.Fatalf("wait = %+v, want exited with the failures cleared", w)
	}
	if n := len(h.inbox.messages(owner.ID)); n != 1 {
		t.Fatalf("%d wakes, want one", n)
	}
}

func TestAnExitDuringARestartIsReadOnStartAndWakesOnce(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner := h.run(h.ada, "Build")
	terminals.set(owner.ID, "build", incarnationA, TerminalExit{})
	h.mustReport(owner, terminalExit("build", incarnationA))
	_ = h.svc.Close()
	terminals.set(owner.ID, "build", incarnationA, exitCode(0))
	h.restart()
	h.eventually("the wake", func() bool { return h.only(owner.ID).DeliveredAt != "" })
	_ = h.svc.Close()
	h.restart()
	h.clock.advance(waitTerminalPoll)
	h.settle()
	if n := len(h.inbox.messages(owner.ID)); n != 1 {
		t.Fatalf("%d wakes across two restarts, want one", n)
	}
}

func TestAPersonsPromptEndsATerminalWaitAndItsHold(t *testing.T) {
	t.Parallel()
	h, terminals := newWaitTerminalHarness(t)
	owner := h.run(h.ada, "Build")
	terminals.set(owner.ID, "build", incarnationA, TerminalExit{})
	h.mustReport(owner, terminalExit("build", incarnationA))
	if err := h.svc.EndRunWaits(h.ctx, owner.ID, "a person sent a new prompt", h.clock.now()); err != nil {
		t.Fatal(err)
	}
	if h.holdsAwake(owner.ID) {
		t.Fatal("a cancelled wait holds its session awake")
	}
	terminals.set(owner.ID, "build", incarnationA, exitCode(0))
	h.clock.advance(waitTerminalPoll)
	h.settle()
	if n := len(h.inbox.messages(owner.ID)); n != 0 {
		t.Fatalf("%d wakes for a cancelled wait", n)
	}
}
