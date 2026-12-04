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
	if tab.newRun(lockRun) {
		t.Fatal("the first run lost locks")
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
	}{{1, 1, false}, {2, 1, false}, {4, 2, true}, {3, 1, false}, {5, 2, false}} {
		if lost, _ := tab.ranged(tab.begin(id), answer(c.seq, c.gen), 1, c.seq*10, c.seq*10, unix.F_RDLCK); lost != c.lost {
			t.Errorf("answer %d under lock_gen %d: lost %v, want %v", i, c.gen, lost, c.lost)
		}
	}
	if got := len(heldOf(tab, id)); got != 5 {
		t.Errorf("held %d ranges, want 5: an answer under an older lock_gen is still what the program believes", got)
	}
	if lost, _ := tab.heard(lockRun, 0, 3); !lost {
		t.Error("a Getlk or LockRenew under lock_gen 3 did not report the lapse")
	}
	if lost, _ := tab.heard(lockRun, 0, 3); lost {
		t.Error("lock_gen 3 was reported twice")
	}
	if lost, _ := tab.ownerReleased(tab.begin(id), answer(6, 4)); !lost {
		t.Error("a LockRelease under lock_gen 4 did not report the lapse")
	}
	if lost, _ := tab.released(tab.releasing(1), answer(7, 5)); !lost {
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
	tab.heard(lockRun, 0, 3)
	if !tab.newRun("run-b") {
		t.Fatal("a new run while holding lost nothing")
	}
	if lost, _ := tab.heard("run-b", 0, 2); !lost {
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
	if lost, stale := tab.heard(lockRun, 0, 6); lost || !stale {
		t.Errorf("the run before heard again: lost %v, stale %v", lost, stale)
	}
}

// Runs are ordered by the caller: an answer from a run it has not made
// current is stale, even one never seen before, as after a second restore.
func TestOnlyTheCurrentRunIsHeard(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	inB := tab.begin(id)
	tab.newRun("run-c")
	if _, stale := tab.ranged(inB, lockAnswer{run: "run-b", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK); !stale {
		t.Error("an answer from a run never made current was not stale")
	}
	if lost, stale := tab.heard("run-b", 0, 1); lost || !stale {
		t.Errorf("run-b heard: lost %v, stale %v", lost, stale)
	}
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{run: "run-c", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK); stale {
		t.Error("an answer from the current run was stale")
	}
	if got := heldOf(tab, id); len(got) != 1 {
		t.Errorf("held %v, want the current run's take", got)
	}
}

// lock_gen counts from 1 in each run, so a first generation above 1 is a
// lapse, whichever answer brings it first.
func TestFirstHeardGenerationAboveOneIsALapse(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	for _, waitFirst := range []bool{true, false} {
		tab := lockTableFor(t)
		takeCall, wait := tab.begin(id), tab.begin(id)
		refused := answer(3, 2)
		refused.errno = unix.EAGAIN
		var lostTake, lostWait bool
		if waitFirst {
			lostWait, _ = tab.ranged(wait, refused, 1, 20, 29, unix.F_WRLCK)
		}
		lostTake, _ = tab.ranged(takeCall, answer(1, 1), 1, 0, 9, unix.F_WRLCK)
		if !waitFirst {
			lostWait, _ = tab.ranged(wait, refused, 1, 20, 29, unix.F_WRLCK)
		}
		if lostTake || !lostWait {
			t.Errorf("wait answered first %v: the take under lock_gen 1 lost %v, the wait under lock_gen 2 lost %v; want false, true", waitFirst, lostTake, lostWait)
		}
	}
}

// A call that got no answer ends with no effect, and an answer without a run
// is no run.
func TestCallWithoutAnAnswerChangesNothing(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := newLockTable()
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_WRLCK); !stale || tab.owned(id) {
		t.Errorf("an answer without a run, before any run: stale %v, owned %v", stale, tab.owned(id))
	}
	tab.newRun(lockRun)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	other := lockID{node: 8, owner: 1}
	tab.failed(tab.begin(other))
	if tab.owned(other) {
		t.Error("a call that failed left its record")
	}
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_UNLCK); !stale {
		t.Error("an answer without a run was not stale")
	}
	if _, stale := tab.ranged(tab.begin(id), answer(2, 1), 1, 20, 29, unix.F_WRLCK); stale || len(heldOf(tab, id)) != 2 {
		t.Errorf("after the answer without a run: stale %v, held %v", stale, heldOf(tab, id))
	}
}

// A Release refused at the kept bound changes nothing; one answered ESTALE
// ends the linked records as the program believes and reports a loss.
func TestRefusedAndReboundReleases(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	busy := answer(0, 0)
	busy.errno = unix.EBUSY
	if lost, stale := tab.released(tab.releasing(1), busy); lost || stale || len(heldOf(tab, id)) != 1 {
		t.Errorf("a Release refused with EBUSY: lost %v, stale %v, held %v", lost, stale, heldOf(tab, id))
	}
	rebound := answer(0, 0)
	rebound.errno = unix.ESTALE
	if lost, _ := tab.released(tab.releasing(1), rebound); !lost || tab.owned(id) {
		t.Errorf("a Release answered ESTALE: lost %v, owned %v; want the loss and the record ended", lost, tab.owned(id))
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
	tab.ranged(out, answer(1001, 1), 1, 0, 0, unix.F_WRLCK)
	out = tab.begin(id)
	for seq := uint64(1002); seq <= 2000; seq++ {
		take(tab, id, 1, seq, seq%2, seq%2, unix.F_WRLCK)
	}
	tab.ranged(out, answer(2001, 1), 1, 0, 0, unix.F_WRLCK)
	if n := cap(tab.records[id].steps); n != 0 {
		t.Errorf("the folded steps keep an array of %d", n)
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

// Records are keyed as the service keys them, by share as well as node.
func TestRecordsAreKeptPerShare(t *testing.T) {
	home, pin := lockID{share: 0, node: 7, owner: 1}, lockID{share: 2, node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, home, 1, 1, 0, 9, unix.F_WRLCK)
	take(tab, pin, 2, 2, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(tab.begin(home), answer(3, 1))
	if tab.owned(home) || !tab.owned(pin) {
		t.Errorf("after a LockRelease through share 0: owned %v through share 0, %v through share 2", tab.owned(home), tab.owned(pin))
	}
}

// A stale answer changes nothing, not even the lock_gen the current run's
// own answers are measured against.
func TestStaleAnswerTakesNoLapse(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	inA := tab.begin(id)
	tab.newRun("run-b")
	if lost, stale := tab.ranged(inA, lockAnswer{run: "run-b", seq: 9, gen: 2}, 1, 0, 9, unix.F_WRLCK); lost || !stale {
		t.Errorf("a call to the run before answered by the new one: lost %v, stale %v; want false, true", lost, stale)
	}
	if lost, _ := tab.ranged(tab.begin(id), lockAnswer{run: "run-b", seq: 1, gen: 2}, 1, 0, 9, unix.F_WRLCK); !lost {
		t.Error("the new run's first answer under lock_gen 2 did not report the lapse")
	}
}

// LockRenew's lock_seq raises the mark of the calls sent after it, so a
// Release answered ESTALE is placed after a take the service decided before
// the renewal, as a Release numbered after both would be.
func TestRenewalNumberMarksLaterCalls(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	rebound := answer(0, 0)
	rebound.errno = unix.ESTALE
	for _, a := range []lockAnswer{answer(6, 1), rebound} {
		tab := lockTableFor(t)
		take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
		late := tab.begin(id)
		tab.heard(lockRun, 5, 1)
		tab.released(tab.releasing(1), a)
		tab.ranged(late, answer(4, 1), 2, 20, 29, unix.F_WRLCK)
		if got := heldOf(tab, id); got != nil {
			t.Errorf("a Release answered errno %d after a renewal at 5 and a take at 4: held %v, want nothing", a.errno, got)
		}
	}
}

// A call given up in the run it was sent to may have run: the table keeps
// what the program was told and reports a loss, so the caller takes that
// again. One sent to a run before changes nothing the new run holds.
func TestGivenUpCallIsALossInItsRun(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	if !tab.failed(tab.begin(id)) {
		t.Error("a downgrade given up in its run was no loss")
	}
	if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("after a downgrade given up: held %v, want %v", got, want)
	}
	before := tab.begin(id)
	tab.newRun("run-b")
	if tab.failed(before) {
		t.Error("a call to the run before, given up, was a loss of the new run")
	}
}

// EINPROGRESS does not end a call: the caller repeats it under the same call,
// whose mark still places its final answer before a later one.
func TestInterimAnswerKeepsTheCallOut(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	wait := tab.begin(id)
	interim := lockAnswer{run: lockRun, errno: unix.EINPROGRESS}
	if lost, stale := tab.ranged(wait, interim, 1, 0, 9, unix.F_WRLCK); lost || stale {
		t.Errorf("EINPROGRESS: lost %v, stale %v", lost, stale)
	}
	take(tab, id, 2, 5, 0, 9, unix.F_RDLCK)
	tab.ranged(wait, answer(4, 1), 1, 0, 9, unix.F_WRLCK)
	if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_RDLCK}}; !slices.Equal(got, want) {
		t.Errorf("a wait decided at 4 answered after a read at 5: held %v, want %v", got, want)
	}
}

func TestFlockAnswersFollowTheConversionRules(t *testing.T) {
	for _, c := range []struct {
		name  string
		held  int16
		wait  bool
		typ   int16
		errno unix.Errno
		seq   uint64
		want  int16
	}{
		{"(a) converts", unix.F_RDLCK, false, unix.F_WRLCK, 0, 3, unix.F_WRLCK},
		{"(a) refused", unix.F_RDLCK, false, unix.F_WRLCK, unix.EAGAIN, 3, unix.F_UNLCK},
		{"(a) fails otherwise", unix.F_RDLCK, false, unix.F_WRLCK, unix.ENOLCK, 3, unix.F_UNLCK},
		{"(a) same type fails", unix.F_RDLCK, false, unix.F_RDLCK, unix.ENOMEM, 3, unix.F_RDLCK},
		{"(a) without a number", unix.F_RDLCK, false, unix.F_WRLCK, unix.EBADFD, 0, unix.F_RDLCK},
		{"(b) takes", unix.F_UNLCK, true, unix.F_WRLCK, 0, 3, unix.F_WRLCK},
		{"(b) finds another flock", unix.F_RDLCK, true, unix.F_WRLCK, unix.EEXIST, 3, unix.F_RDLCK},
		{"(b) slice ends", unix.F_UNLCK, true, unix.F_WRLCK, unix.EAGAIN, 3, unix.F_UNLCK},
		{"unlock", unix.F_WRLCK, false, unix.F_UNLCK, 0, 3, unix.F_UNLCK},
	} {
		tab := lockTableFor(t)
		tab.opened(1)
		if c.held != unix.F_UNLCK {
			tab.flocked(tab.beginFlock(1), answer(1, 1), false, c.held)
		}
		a := answer(c.seq, 2)
		if c.seq == 0 {
			a.gen = 0
		}
		a.errno = c.errno
		if lost, stale := tab.flocked(tab.beginFlock(1), a, c.wait, c.typ); lost != (c.seq != 0) || stale {
			t.Errorf("%s: lost %v, stale %v", c.name, lost, stale)
		}
		got := int16(unix.F_UNLCK)
		if r := tab.files[1].flock.now().ranges; len(r) > 0 {
			got = r[0].typ
		}
		if got != c.want {
			t.Errorf("%s: flock %d, want %d", c.name, got, c.want)
		}
	}
}

func TestLostUnlockStaysOutUntilItsResendSucceeds(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(id), 0, 4)
	free := []lockRange{{5, 9, unix.F_WRLCK}}
	due := []lockRange{{0, 4, unix.F_UNLCK}}
	for i := range 2 {
		if got := tab.dueUnlocks(id); !slices.Equal(got, due) {
			t.Fatalf("due unlocks %v, want %v", got, due)
		}
		if i == 1 {
			tab.lostUnlock(tab.begin(id), 0, 4)
		} else {
			failed := answer(0, 0)
			failed.errno = unix.EBADFD
			tab.ranged(tab.begin(id), failed, 1, 0, 4, unix.F_UNLCK)
		}
		if got := heldOf(tab, id); !slices.Equal(got, free) {
			t.Errorf("after resend %d failed: held %v, want %v", i, got, free)
		}
	}
	tab.ranged(tab.begin(id), answer(5, 1), 1, 0, 4, unix.F_UNLCK)
	if got := tab.dueUnlocks(id); got != nil {
		t.Errorf("after the resend succeeded: due %v", got)
	}
}

func TestLateEndKeepsALaterLostUnlock(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	end := tab.begin(id)
	take(tab, id, 2, 3, 20, 29, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(id), 20, 29)
	tab.ownerReleased(end, answer(2, 1))
	if got := tab.dueUnlocks(id); len(got) != 1 || len(heldOf(tab, id)) != 0 {
		t.Errorf("after a late LockRelease: due %v, held %v; want the later unlock due and nothing held", got, heldOf(tab, id))
	}
	tab.released(tab.releasing(2), answer(5, 1))
	if tab.owned(id) || tab.holding() {
		t.Errorf("after the release of the handle the record linked: due %v", tab.dueUnlocks(id))
	}
	take(tab, id, 1, 6, 0, 9, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(id), 0, 9)
	tab.ownerReleased(tab.begin(id), answer(7, 1))
	if tab.owned(id) {
		t.Errorf("after a LockRelease sent after the lost unlock: due %v", tab.dueUnlocks(id))
	}
}

func TestLostFlockUnlockIsDueUntilAFlockSucceeds(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1)
	tab.flocked(tab.beginFlock(1), answer(1, 1), false, unix.F_WRLCK)
	tab.lostFlockUnlock(tab.beginFlock(1))
	if !tab.dueFlockUnlock(1) || len(tab.files[1].flock.now().ranges) != 0 {
		t.Error("a lost flock unlock is not due, or its flock is still believed held")
	}
	if !tab.holding() {
		t.Error("a due flock unlock does not keep the lease")
	}
	tab.flocked(tab.beginFlock(1), answer(4, 1), false, unix.F_UNLCK)
	if tab.dueFlockUnlock(1) || tab.holding() {
		t.Error("the resent flock unlock did not end the due one")
	}
}

func TestReleaseOfAnUnlinkedHandleKeepsTheDueUnlocks(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	out := tab.begin(id)
	take(tab, id, 2, 1, 0, 0, unix.F_WRLCK)
	take(tab, id, 2, 2, 0, 0, unix.F_UNLCK)
	take(tab, id, 1, 3, 5, 5, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(id), 5, 5)
	tab.released(tab.releasing(2), answer(5, 1))
	tab.ranged(out, answer(0, 0), 1, 0, 0, unix.F_WRLCK)
	if got := tab.dueUnlocks(id); len(got) != 1 {
		t.Errorf("after a Release of a handle the record no longer linked: due %v, want byte 5", got)
	}
}

func TestReleaseAndNewRunCoverFlocks(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1)
	tab.flocked(tab.beginFlock(1), answer(1, 1), false, unix.F_WRLCK)
	busy := answer(0, 0)
	busy.errno = unix.EBUSY
	tab.released(tab.releasing(1), busy)
	if !tab.holding() {
		t.Error("a Release refused with EBUSY forgot the flock")
	}
	tab.released(tab.releasing(1), answer(2, 1))
	if tab.holding() {
		t.Error("the flock of a released handle is still held")
	}
	tab.opened(2)
	late := tab.beginFlock(2)
	tab.flocked(tab.beginFlock(2), answer(50, 1), false, unix.F_WRLCK)
	tab.newRun("run-b")
	unlock := tab.beginFlock(2)
	tab.flocked(late, answer(51, 1), false, unix.F_RDLCK)
	tab.flocked(unlock, lockAnswer{run: "run-b", seq: 1, gen: 1}, false, unix.F_UNLCK)
	if tab.holding() {
		t.Errorf("the new run's flock unlock did not come after the old run's take: %v", tab.files[2].flock.now())
	}
}

// A LockRelease whose answer was lost is the unlock of every byte: nothing
// is believed held, and it is due until an end numbered after it.
func TestLostLockReleaseIsDueUntilAnEndAfterIt(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(id), 0, offsetMax)
	if got := tab.dueUnlocks(id); len(heldOf(tab, id)) != 0 || len(got) != 1 {
		t.Errorf("after a lost LockRelease: held %v, due %v", heldOf(tab, id), got)
	}
	tab.ownerReleased(tab.begin(id), answer(3, 1))
	if tab.owned(id) {
		t.Errorf("after the LockRelease sent again: due %v", tab.dueUnlocks(id))
	}
}

// A Release given up without an answer ends what it would end, as the
// program closed the file, forgets the file, and is a loss in its run.
func TestLostReleaseEndsWhatItWouldEnd(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(1), answer(2, 1), false, unix.F_WRLCK)
	if !tab.lostRelease(tab.releasing(1)) {
		t.Error("a lost Release in its run was no loss, though it may have ended later takes")
	}
	if tab.owned(id) || tab.holding() {
		t.Errorf("after a lost Release: held %v, holding %v", heldOf(tab, id), tab.holding())
	}
}

// A flock call given up ends, and is a loss in its run.
func TestFailedFlockCallEnds(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1)
	if !tab.failed(tab.beginFlock(1)) {
		t.Error("a flock call given up in its run was no loss")
	}
	if tab.holding() {
		t.Error("a failed flock call is still out")
	}
}

// EINPROGRESS does not end a waiting flock: its final answer is placed by
// the call's mark, before a conversion decided after it.
func TestInterimFlockAnswerKeepsTheCallOut(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1)
	wait := tab.beginFlock(1)
	tab.flocked(wait, lockAnswer{run: lockRun, errno: unix.EINPROGRESS}, true, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(1), answer(5, 1), false, unix.F_RDLCK)
	tab.flocked(wait, answer(4, 1), true, unix.F_WRLCK)
	if r := tab.files[1].flock.now().ranges; len(r) != 1 || r[0].typ != unix.F_RDLCK {
		t.Errorf("a wait decided at 4 answered after a conversion at 5: flock %v, want a read flock", r)
	}
}
