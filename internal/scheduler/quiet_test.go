package scheduler

import (
	"strings"
	"testing"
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
