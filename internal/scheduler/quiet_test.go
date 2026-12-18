package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// sleepHolds is SleepHolds on a scheduler whose recovery has finished.
func sleepHolds(t *testing.T, e *testEnv, closeStarts bool) ([]string, func()) {
	t.Helper()
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	return e.sched.SleepHolds(t.Context(), closeStarts)
}

// Until the sessions from before the start are recovered nothing is
// known, which is a hold.
func TestSleepHoldsBeforeRecovery(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	holds, reopen := e.sched.SleepHolds(t.Context(), true)
	if strings.Join(holds, "; ") != "sessions from before this start are not recovered yet" || reopen != nil {
		t.Fatalf("holds %q, reopen set %v", holds, reopen != nil)
	}
}

// With nothing held the check itself closes admission, and its reopen
// admits again.
func TestSleepHoldsClosesAdmissionOnAnIdleServer(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	if holds, reopen := sleepHolds(t, e, false); len(holds) != 0 || reopen != nil {
		t.Fatalf("a look at an idle server = %q, reopen set %v; want no hold and nothing closed", holds, reopen != nil)
	}
	release, err := e.sched.admitStart(t.Context())
	if err != nil {
		t.Fatalf("admitStart after a look: %v", err)
	}
	release()

	holds, reopen := sleepHolds(t, e, true)
	if len(holds) != 0 || reopen == nil {
		t.Fatalf("closing an idle server = %q, reopen set %v; want it closed", holds, reopen != nil)
	}
	_, err = e.sched.admitStart(t.Context())
	requireUpdating(t, "admitStart while closed", err)
	reopen()
	if release, err = e.sched.admitStart(t.Context()); err != nil {
		t.Fatalf("admitStart after reopen: %v", err)
	}
	release()
}

// Anything in flight is a hold, and a hold closes nothing.
func TestSleepHoldsLeavesAdmissionOpenWhileSomethingHolds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		hold func(t *testing.T, e *testEnv) (release func())
		want string
	}{
		{"an admitted start", func(t *testing.T, e *testEnv) func() {
			release, err := e.sched.admitStart(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return release
		}, "1 session is starting or waking"},
		{"an attached terminal", func(_ *testing.T, e *testEnv) func() { return e.sched.HoldShell() }, "1 terminal is attached"},
		{"a session frozen in memory", func(_ *testing.T, e *testEnv) func() {
			return holdEntry(e, &supervised{runID: "frozen", containerID: "c", paused: true})
		}, "1 session is paused in memory or changing state"},
		{"a working session saved to make room", func(_ *testing.T, e *testEnv) func() {
			return holdEntry(e, &supervised{runID: "saved", containerID: "c", paused: true, asleepSince: time.Now(), asleepSaved: true, memorySaved: 1 << 30})
		}, "1 working session waits for memory"},
		{"a reboot being prepared", func(_ *testing.T, e *testEnv) func() {
			e.sched.rebooting.Store(true)
			return func() { e.sched.rebooting.Store(false) }
		}, "the server is preparing to reboot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e, _ := newMemoryEnv(t)
			release := tt.hold(t, e)
			holds, reopen := sleepHolds(t, e, true)
			if strings.Join(holds, "; ") != tt.want || reopen != nil {
				t.Fatalf("holds %q, reopen set %v; want %q and nothing closed", holds, reopen != nil, tt.want)
			}
			release()
			admitted, err := e.sched.admitStart(t.Context())
			if err != nil {
				t.Fatalf("admitStart after a refused close: %v", err)
			}
			admitted()
			if holds, reopen = sleepHolds(t, e, true); len(holds) != 0 || reopen == nil {
				t.Fatalf("after the hold ended: %q, reopen set %v; want it closed", holds, reopen != nil)
			}
		})
	}
}

// holdEntry supervises entry and returns what forgets it.
func holdEntry(e *testEnv, entry *supervised) func() {
	e.sched.mu.Lock()
	e.sched.runs[entry.runID] = entry
	e.sched.mu.Unlock()
	return func() {
		e.sched.mu.Lock()
		delete(e.sched.runs, entry.runID)
		e.sched.mu.Unlock()
	}
}

// A session saved to disk because nobody used it, and one whose sandbox
// is gone, hold nothing.
func TestSleepHoldsLeavesOutSessionsThatHoldNoMemory(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	holdEntry(e, &supervised{runID: "saved", containerID: "c", paused: true, asleepSince: time.Now(), asleepSaved: true})
	holdEntry(e, &supervised{runID: "gone", gone: true, paused: true})
	holds, reopen := sleepHolds(t, e, true)
	if len(holds) != 0 || reopen == nil {
		t.Fatalf("holds %q, reopen set %v; want none and admission closed", holds, reopen != nil)
	}
	reopen()
}

// A sleep check and a server update each take back only their own
// closure: starts are refused until both have.
func TestSleepHoldsAndAnUpdateReopenOnlyTheirOwnClosure(t *testing.T) {
	t.Parallel()
	for _, sleepFirst := range []bool{true, false} {
		e, _ := newMemoryEnv(t)
		_, reopenSleep := sleepHolds(t, e, true)
		if reopenSleep == nil {
			t.Fatal("the sleep check did not close admission")
		}
		_, reopenUpdate := e.sched.CloseStarts(t.Context(), true)
		if reopenUpdate == nil {
			t.Fatal("the update did not close admission")
		}
		first, second := reopenSleep, reopenUpdate
		if !sleepFirst {
			first, second = second, first
		}
		first()
		first()
		_, err := e.sched.admitStart(t.Context())
		requireUpdating(t, "admitStart after one of two reopens", err)
		second()
		release, err := e.sched.admitStart(t.Context())
		if err != nil {
			t.Fatalf("admitStart after both reopened (sleep first %v): %v", sleepFirst, err)
		}
		release()
	}
}

// A server update that closed admission keeps it closed: the check
// neither takes the closure over nor reopens it.
func TestSleepHoldsRespectsAnUpdatesClosedAdmission(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	_, reopenUpdate := e.closeStarts(t, false)
	if reopenUpdate == nil {
		t.Fatal("the update did not close admission")
	}
	holds, reopen := sleepHolds(t, e, true)
	if strings.Join(holds, "; ") != "a server update has closed admission" || reopen != nil {
		t.Fatalf("holds %q, reopen set %v", holds, reopen != nil)
	}
	_, err := e.sched.admitStart(t.Context())
	requireUpdating(t, "admitStart under the update's closure", err)
	reopenUpdate()
}

// A sandbox nobody used holds the server once its release is due, and
// before that names when the server must run again; one that no release
// takes, and a server with releases off, name nothing.
func TestNextReleaseOfUnusedSandboxes(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	e.sched.cfg.RunReleaseAfter = 48 * time.Hour
	now := time.Now().UTC()
	used := now.Add(-47 * time.Hour)
	open := func(id string, lastUsed time.Time, mode domain.LaunchMode) *supervised {
		return &supervised{runID: domain.RunID(id), containerID: "c", status: domain.RunRunning, launchMode: mode,
			paused: true, asleepSince: lastUsed, asleepSaved: true, lastUsed: lastUsed}
	}
	holdEntry(e, open("idle", used, domain.LaunchTUI))
	holdEntry(e, open("later", used.Add(time.Hour), domain.LaunchTUI))
	holdEntry(e, open("background", now.Add(-72*time.Hour), domain.LaunchHeadless))
	if due, next := e.sched.NextRelease(now); due != 0 || !next.Equal(used.Add(48*time.Hour)) {
		t.Fatalf("an hour before the release: %d due, next %s; want none and %s", due, next, used.Add(48*time.Hour))
	}
	if holds, reopen := sleepHolds(t, e, true); len(holds) != 0 || reopen == nil {
		t.Fatalf("an hour before the release: holds %q, reopen set %v", holds, reopen != nil)
	} else {
		reopen()
	}

	later := now.Add(90 * time.Minute)
	if due, next := e.sched.NextRelease(later); due != 1 || !next.Equal(used.Add(49*time.Hour)) {
		t.Fatalf("once one is due: %d due, next %s", due, next)
	}
	e.sched.mu.Lock()
	e.sched.runs["idle"].lastUsed = now.Add(-49 * time.Hour)
	e.sched.mu.Unlock()
	holds, reopen := sleepHolds(t, e, true)
	if strings.Join(holds, "; ") != "1 unused session's sandbox is due for release" || reopen != nil {
		t.Fatalf("with a release due: holds %q, reopen set %v", holds, reopen != nil)
	}

	e.sched.cfg.RunReleaseAfter = 0
	if due, next := e.sched.NextRelease(later); due != 0 || !next.IsZero() {
		t.Fatalf("with releases off: %d due, next %s", due, next)
	}
}
