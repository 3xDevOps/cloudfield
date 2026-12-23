package hostfreeze

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A machine that freezes its VMs team by team lifts the freeze of the
// group it started with, with no primary's link, and feeds its own
// watchdog. A feed that fails freezes the group again.
func TestLiftThawsTheGroupWithNoLink(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("the group's freeze after the start: %q", got)
	}
	thaws := f.thaws()
	if err := f.Lift(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" || f.thaws() != thaws+1 || f.Link() != 0 {
		t.Fatalf("after the lift the group's freeze is %q, with %d thaws counted after %d and link %d up", got, f.thaws(), thaws, f.Link())
	}
	if err := f.Feed(); err != nil {
		t.Fatalf("a feed with no link: %v", err)
	}

	h.mu.Lock()
	h.notifyErr = errors.New("dial unixgram /run/systemd/notify: connect: connection refused")
	h.mu.Unlock()
	if err := f.Feed(); err == nil {
		t.Fatal("a feed that failed returned no error")
	}
	deadline := time.Now().Add(5 * time.Second)
	for readFile(t, filepath.Join(group, "cgroup.freeze")) != "1" {
		if time.Now().After(deadline) {
			t.Fatal("a failed feed did not freeze the group")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A machine that lifted its group and finds it held again, as after a
// suspend, says so once it has been awake for a while, and feeds its
// watchdog until then.
func TestAHoldAfterTheLiftIsReported(t *testing.T) {
	f, _, group := newTestFreezer(t)
	f.heldLimit = 50 * time.Millisecond
	if err := f.Lift(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.FeedLifted(); err != nil {
		t.Fatalf("a feed of a group that runs: %v", err)
	}
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.SleepFreeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.FeedLifted(); err != nil {
		t.Fatalf("a feed right after the hold: %v", err)
	}
	time.Sleep(2 * f.heldLimit)
	if err := f.FeedLifted(); err == nil {
		t.Fatal("a group that stays held is not reported")
	}
	if err := f.Lift(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.FeedLifted(); err != nil {
		t.Fatalf("a feed after the next lift: %v", err)
	}
}
