package home

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

const lockRun = "run-a"

func answer(seq, gen uint64) lockAnswer { return lockAnswer{run: lockRun, seq: seq, gen: gen} }

func lockTableFor(t *testing.T) *lockTable {
	t.Helper()
	tab := newLockTable()
	if lost, stale := tab.heard(lockRun, 1); lost || stale {
		t.Fatalf("the first run heard: lost %v, stale %v", lost, stale)
	}
	return tab
}

func heldOf(t *lockTable, id lockID) []lockRange {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.records[id]; r != nil {
		return r.now().ranges
	}
	return nil
}

// take answers a take of id through h at seq at once.
func take(tab *lockTable, id lockID, h, seq, start, end uint64, typ int16) {
	tab.ranged(tab.begin(id), answer(seq, 1), h, start, end, typ)
}

func TestLockAnswersApplyInSequenceOrder(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	read := []lockRange{{0, 9, unix.F_RDLCK}}
	for _, c := range []struct {
		name               string
		takeSeq, unlockSeq uint64
		want               []lockRange
	}{
		{"the take after the unlock, answered last", 5, 4, read},
		{"the take before the unlock, answered last", 4, 5, nil},
	} {
		tab := lockTableFor(t)
		takeCall, unlockCall := tab.begin(id), tab.begin(id)
		tab.ranged(unlockCall, answer(c.unlockSeq, 1), 1, 0, 9, unix.F_UNLCK)
		tab.ranged(takeCall, answer(c.takeSeq, 1), 1, 0, 9, unix.F_RDLCK)
		if got := heldOf(tab, id); !slices.Equal(got, c.want) {
			t.Errorf("%s: held %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLockAnswersWithoutANumberChangeNothing(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	c := tab.begin(id)
	if !tab.owned(id) {
		t.Fatal("a take out is not owned, so its owner's flush would not be forwarded")
	}
	tab.ranged(c, answer(0, 0), 1, 0, 9, unix.F_WRLCK)
	if tab.owned(id) || tab.holding() {
		t.Fatalf("an answer with lock_seq 0 left owned %v, holding %v", tab.owned(id), tab.holding())
	}
	take(tab, id, 1, 2, 0, 9, unix.F_WRLCK)
	refused := answer(9, 1)
	refused.errno = unix.EAGAIN
	tab.ranged(tab.begin(id), refused, 1, 0, 4, unix.F_UNLCK)
	if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("after a gap and a refusal: held %v, want %v", got, want)
	}
}

func TestNewerLockGenIsReportedOnce(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	for i, c := range []struct {
		seq, gen uint64
		lost     bool
	}{{1, 1, false}, {2, 1, false}, {4, 2, true}, {3, 1, false}} {
		if lost, _ := tab.ranged(tab.begin(id), answer(c.seq, c.gen), 1, c.seq*10, c.seq*10, unix.F_RDLCK); lost != c.lost {
			t.Errorf("answer %d under lock_gen %d: lost %v, want %v", i, c.gen, lost, c.lost)
		}
	}
	if got := len(heldOf(tab, id)); got != 4 {
		t.Errorf("held %d ranges, want 4: an answer under an older lock_gen is still what the program believes", got)
	}
	if lost, _ := tab.heard(lockRun, 3); !lost {
		t.Error("a Getlk or LockRenew under lock_gen 3 did not report the lapse")
	}
	if lost, _ := tab.heard(lockRun, 3); lost {
		t.Error("lock_gen 3 was reported twice")
	}
	if lost, _ := tab.ownerReleased(tab.begin(id), answer(5, 4)); !lost {
		t.Error("a LockRelease under lock_gen 4 did not report the lapse")
	}
	if lost, _ := tab.released(tab.releasing(1), answer(6, 5)); !lost {
		t.Error("a Release under lock_gen 5 did not report the lapse")
	}
}

// A Release counts from its send, and ends a record only while it links
// the released handle, whatever order the answers arrive in.
func TestReleaseIsOrderedWithTheOwnersOtherCalls(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	held := []lockRange{{0, 9, unix.F_WRLCK}}
	for _, c := range []struct {
		name  string
		end   bool
		order []int // 0: LockRelease 9, 1: Release of handle 1 at 10, 2: take through handle 2 at 11
	}{
		{"POSIX close and a take on another fd, answered 9, 11, 10", true, []int{0, 2, 1}},
		{"answered 11, 10, 9", true, []int{2, 1, 0}},
		{"OFD close and a take on a reopened fd, answered 11, 10", false, []int{2, 1}},
		{"answered 10, 11", false, []int{1, 2}},
	} {
		tab := lockTableFor(t)
		take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
		var calls [3]*lockCall
		if c.end {
			calls[0] = tab.begin(id)
		}
		calls[1] = tab.releasing(1)
		calls[2] = tab.begin(id)
		for _, i := range c.order {
			var lost, stale bool
			switch i {
			case 0:
				lost, stale = tab.ownerReleased(calls[0], answer(9, 1))
			case 1:
				lost, stale = tab.released(calls[1], answer(10, 1))
			case 2:
				lost, stale = tab.ranged(calls[2], answer(11, 1), 2, 0, 9, unix.F_WRLCK)
			}
			if lost || stale {
				t.Errorf("%s: answer %d lost %v, stale %v", c.name, i, lost, stale)
			}
		}
		if got := heldOf(tab, id); !slices.Equal(got, held) || !tab.holding() {
			t.Errorf("%s: held %v, holding %v; want %v", c.name, got, tab.holding(), held)
		}
	}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 0, unix.F_WRLCK)
	take(tab, id, 2, 2, 1, 1, unix.F_WRLCK)
	tab.released(tab.releasing(1), answer(3, 1))
	if tab.owned(id) {
		t.Errorf("a Release of a handle the record links left %v", heldOf(tab, id))
	}
	out := tab.begin(id)
	take(tab, id, 1, 4, 0, 0, unix.F_WRLCK)
	take(tab, id, 1, 5, 0, 0, unix.F_UNLCK)
	take(tab, id, 2, 6, 1, 1, unix.F_WRLCK)
	tab.released(tab.releasing(1), answer(7, 1))
	tab.ranged(out, answer(0, 0), 1, 0, 0, unix.F_WRLCK)
	if got := heldOf(tab, id); len(got) != 1 {
		t.Errorf("a Release of a handle linked to a record that ended at its last range left %v, want byte 1", got)
	}
	tab.released(tab.releasing(2), answer(8, 1))
	if tab.owned(id) {
		t.Errorf("a Release of the handle the new record links left %v", heldOf(tab, id))
	}
}

func TestAnswerFromAnEarlierRunIsStale(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	late, end := tab.begin(id), tab.begin(id)
	take(tab, id, 1, 90, 20, 29, unix.F_WRLCK)
	release := tab.releasing(1)
	tab.heard(lockRun, 3)
	if lost, stale := tab.heard("run-b", 1); !lost || stale {
		t.Fatalf("a new run while holding: lost %v, stale %v", lost, stale)
	}
	if lost, _ := tab.heard("run-b", 2); !lost {
		t.Error("lock_gen 2 of the new run did not report a lapse")
	}
	if got, want := heldOf(tab, id), []lockRange{{20, 29, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("after the new run: held %v, want %v, to take again", got, want)
	}
	unlock := tab.begin(id)
	if _, stale := tab.ranged(late, answer(91, 5), 1, 0, 9, unix.F_WRLCK); !stale {
		t.Error("a take answered by the run before was not stale")
	}
	if _, stale := tab.ownerReleased(end, answer(92, 5)); !stale {
		t.Error("a LockRelease answered by the run before was not stale")
	}
	if _, stale := tab.released(release, lockAnswer{run: "run-b", seq: 1, gen: 2}); !stale {
		t.Error("a Release sent to the run before and answered by the new one was not stale")
	}
	if _, stale := tab.ranged(unlock, lockAnswer{run: "run-b", seq: 2, gen: 2}, 1, 20, 29, unix.F_UNLCK); stale {
		t.Error("an answer of the new run was stale")
	}
	if got := heldOf(tab, id); got != nil {
		t.Errorf("held %v, want nothing: the new run's unlock comes after the old run's take", got)
	}
	if lost, stale := tab.heard(lockRun, 6); lost || !stale {
		t.Errorf("the run before heard again: lost %v, stale %v", lost, stale)
	}
}

func TestStepsFoldWhileCallsOverlap(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	out := tab.begin(id)
	for seq := uint64(1); seq <= 1000; seq++ {
		next := tab.begin(id)
		tab.ranged(out, answer(seq, 1), 1, seq%2, seq%2, unix.F_WRLCK)
		out = next
	}
	if n := len(tab.records[id].steps); n > 2 {
		t.Errorf("%d steps kept with one call out at a time", n)
	}
}

func TestOwnerReleaseEndsTheOwnersLocksOnTheFile(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	refused := answer(2, 1)
	refused.errno = unix.EBADFD
	if tab.ownerReleased(tab.begin(id), refused); heldOf(tab, id) == nil {
		t.Fatal("a refused LockRelease changed the record")
	}
	tab.ownerReleased(tab.begin(id), answer(3, 1))
	if tab.owned(id) {
		t.Errorf("after the LockRelease: held %v", heldOf(tab, id))
	}
}
