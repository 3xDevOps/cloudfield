package home

import (
	"cmp"
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// noWait is a context already done: a call start under it that would wait
// for a recovery fails at once.
func noWait() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// unhold ends a recovery without deciding, for tests of what the table
// believes across a loss.
func unhold(tab *lockTable) {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	tab.recovering = false
}

func started(c *lockCall, err error) *lockCall {
	if err != nil {
		panic("a call start waited for a recovery: " + err.Error())
	}
	return c
}

// testBegin begins a range call through handle 0, which has no entry, so no
// fence refuses it.
func testBegin(tab *lockTable, id lockID) *lockCall { return started(tab.begin(noWait(), id, 0)) }

func testReleasingOwner(tab *lockTable, id lockID) *lockCall {
	return started(tab.releasingOwner(noWait(), id))
}

func testBeginFlock(tab *lockTable, h uint64) *lockCall {
	return started(tab.beginFlock(noWait(), h))
}

func testReleasing(tab *lockTable, h uint64) *lockCall {
	return started(tab.releasing(noWait(), h))
}

// recoverAll runs a recovery with no call out to its end: each retake is
// answered 0 under the current lock_gen. It returns the decision.
func recoverAll(t *testing.T, tab *lockTable) (fence []fileKey, retakes []lockRetake) {
	t.Helper()
	fence, retakes, err := tab.recover(noWait())
	if err != nil {
		t.Fatalf("recovery with a call out: %v", err)
	}
	for i, rt := range retakes {
		a := answer(tab.seq+1, tab.gen)
		if rt.flock {
			tab.flocked(rt.c, a, false, unix.F_RDLCK)
		} else {
			tab.ranged(rt.c, a, rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
		}
		retakes[i].c = nil
	}
	if !tab.recovered() {
		t.Fatal("the recovery did not end")
	}
	return fence, retakes
}

// take answers a take of id through h at seq at once.
func take(tab *lockTable, id lockID, h, seq, start, end uint64, typ int16) {
	tab.ranged(testBegin(tab, id), answer(seq, 1), h, start, end, typ, 0)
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
		takeCall, unlockCall := testBegin(tab, id), testBegin(tab, id)
		tab.ranged(unlockCall, answer(c.unlockSeq, 1), 1, 0, 9, unix.F_UNLCK, 0)
		tab.ranged(takeCall, answer(c.takeSeq, 1), 1, 0, 9, unix.F_RDLCK, 0)
		if got := heldOf(tab, id); !slices.Equal(got, c.want) {
			t.Errorf("%s: held %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLockAnswersWithoutANumberChangeNothing(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	c := testBegin(tab, id)
	if !tab.owned(id) {
		t.Fatal("a take out is not owned, so its owner's flush would not be forwarded")
	}
	tab.ranged(c, answer(0, 0), 1, 0, 9, unix.F_WRLCK, 0)
	if tab.owned(id) || tab.holding() {
		t.Fatalf("an answer with lock_seq 0 left owned %v, holding %v", tab.owned(id), tab.holding())
	}
	take(tab, id, 1, 2, 0, 9, unix.F_WRLCK)
	refused := answer(9, 1)
	refused.errno = unix.EAGAIN
	tab.ranged(testBegin(tab, id), refused, 1, 0, 4, unix.F_UNLCK, 0)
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
	}{{1, 1, false}, {2, 1, false}, {4, 2, true}, {3, 1, true}, {5, 2, false}} {
		unhold(tab)
		if lost, _ := tab.ranged(testBegin(tab, id), answer(c.seq, c.gen), 1, c.seq*10, c.seq*10, unix.F_RDLCK, 0); lost != c.lost {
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
	unhold(tab)
	if lost, _ := tab.ownerReleased(testReleasingOwner(tab, id), answer(6, 4)); !lost {
		t.Error("a LockRelease under lock_gen 4 did not report the lapse")
	}
	unhold(tab)
	if lost, _ := tab.released(testReleasing(tab, 1), answer(7, 5)); !lost {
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
			calls[0] = testBegin(tab, id)
		}
		calls[1] = testReleasing(tab, 1)
		calls[2] = testBegin(tab, id)
		for _, i := range c.order {
			var lost, stale bool
			switch i {
			case 0:
				lost, stale = tab.ownerReleased(calls[0], answer(9, 1))
			case 1:
				lost, stale = tab.released(calls[1], answer(10, 1))
			case 2:
				lost, stale = tab.ranged(calls[2], answer(11, 1), 2, 0, 9, unix.F_WRLCK, 0)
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
	tab.released(testReleasing(tab, 1), answer(3, 1))
	if got, want := heldOf(tab, id), []lockRange{{0, 1, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("a Release of one of the record's two links left %v, want %v", got, want)
	}
	tab.released(testReleasing(tab, 2), answer(4, 1))
	if tab.owned(id) {
		t.Errorf("a Release of the record's last link left %v", heldOf(tab, id))
	}
	out := testBegin(tab, id)
	take(tab, id, 1, 5, 0, 0, unix.F_WRLCK)
	take(tab, id, 1, 6, 0, 0, unix.F_UNLCK)
	take(tab, id, 2, 7, 1, 1, unix.F_WRLCK)
	tab.released(testReleasing(tab, 1), answer(8, 1))
	tab.ranged(out, answer(0, 0), 1, 0, 0, unix.F_WRLCK, 0)
	if got := heldOf(tab, id); len(got) != 1 {
		t.Errorf("a Release of a handle linked to a record that ended at its last range left %v, want byte 1", got)
	}
	tab.released(testReleasing(tab, 2), answer(9, 1))
	if tab.owned(id) {
		t.Errorf("a Release of the handle the new record links left %v", heldOf(tab, id))
	}
}

func TestAnswerFromAnEarlierRunIsStale(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	late, end := testBegin(tab, id), testBegin(tab, id)
	take(tab, id, 1, 90, 20, 29, unix.F_WRLCK)
	release := testReleasing(tab, 1)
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
	unhold(tab)
	unlock := testBegin(tab, id)
	if _, stale := tab.ranged(late, answer(91, 5), 1, 0, 9, unix.F_WRLCK, 0); !stale {
		t.Error("a take answered by the run before was not stale")
	}
	if _, stale := tab.ownerReleased(end, answer(92, 5)); !stale {
		t.Error("a LockRelease answered by the run before was not stale")
	}
	if _, stale := tab.released(release, lockAnswer{run: "run-b", seq: 1, gen: 2}); !stale {
		t.Error("a Release sent to the run before and answered by the new one was not stale")
	}
	if _, stale := tab.ranged(unlock, lockAnswer{run: "run-b", seq: 2, gen: 2}, 1, 20, 29, unix.F_UNLCK, 0); stale {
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
	inB := testBegin(tab, id)
	tab.newRun("run-c")
	unhold(tab)
	if _, stale := tab.ranged(inB, lockAnswer{run: "run-b", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK, 0); !stale {
		t.Error("an answer from a run never made current was not stale")
	}
	if lost, stale := tab.heard("run-b", 0, 1); lost || !stale {
		t.Errorf("run-b heard: lost %v, stale %v", lost, stale)
	}
	if _, stale := tab.ranged(testBegin(tab, id), lockAnswer{run: "run-c", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK, 0); stale {
		t.Error("an answer from the current run was stale")
	}
	if got := heldOf(tab, id); len(got) != 1 {
		t.Errorf("held %v, want the current run's take", got)
	}
}

// lock_gen counts from 1 in each run, so a first generation above 1 is a
// lapse, whichever answer brings it first; a take answered under lock_gen 1
// after it was decided before that lapse, so it is lost too.
func TestFirstHeardGenerationAboveOneIsALapse(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	for _, waitFirst := range []bool{true, false} {
		tab := lockTableFor(t)
		takeCall, wait := testBegin(tab, id), testBegin(tab, id)
		refused := answer(3, 2)
		refused.errno = unix.EAGAIN
		var lostTake, lostWait bool
		if waitFirst {
			lostWait, _ = tab.ranged(wait, refused, 1, 20, 29, unix.F_WRLCK, 0)
		}
		lostTake, _ = tab.ranged(takeCall, answer(1, 1), 1, 0, 9, unix.F_WRLCK, 0)
		if !waitFirst {
			lostWait, _ = tab.ranged(wait, refused, 1, 20, 29, unix.F_WRLCK, 0)
		}
		if lostTake != waitFirst || !lostWait {
			t.Errorf("wait answered first %v: the take under lock_gen 1 lost %v, the wait under lock_gen 2 lost %v; want %v, true", waitFirst, lostTake, lostWait, waitFirst)
		}
	}
}

// A call that got no answer ends with no effect, and an answer without a run
// is no run.
func TestCallWithoutAnAnswerChangesNothing(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := newLockTable()
	if _, stale := tab.ranged(testBegin(tab, id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_WRLCK, 0); !stale || tab.owned(id) {
		t.Errorf("an answer without a run, before any run: stale %v, owned %v", stale, tab.owned(id))
	}
	tab.newRun(lockRun)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	other := lockID{node: 8, owner: 1}
	tab.failed(testBegin(tab, other))
	unhold(tab)
	if tab.owned(other) {
		t.Error("a call that failed left its record")
	}
	if _, stale := tab.ranged(testBegin(tab, id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_UNLCK, 0); !stale {
		t.Error("an answer without a run was not stale")
	}
	if _, stale := tab.ranged(testBegin(tab, id), answer(2, 1), 1, 20, 29, unix.F_WRLCK, 0); stale || len(heldOf(tab, id)) != 2 {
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
	if lost, stale := tab.released(testReleasing(tab, 1), busy); lost || stale || len(heldOf(tab, id)) != 1 {
		t.Errorf("a Release refused with EBUSY: lost %v, stale %v, held %v", lost, stale, heldOf(tab, id))
	}
	rebound := answer(0, 0)
	rebound.errno = unix.ESTALE
	if lost, _ := tab.released(testReleasing(tab, 1), rebound); !lost || heldOf(tab, id) != nil {
		t.Errorf("a Release answered ESTALE: lost %v, held %v; want the loss and the record ended", lost, heldOf(tab, id))
	}
}

func TestStepsFoldWhileCallsOverlap(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	out := testBegin(tab, id)
	for seq := uint64(1); seq <= 1000; seq++ {
		next := testBegin(tab, id)
		tab.ranged(out, answer(seq, 1), 1, seq%2, seq%2, unix.F_WRLCK, 0)
		out = next
	}
	if n := len(tab.records[id].steps); n > 2 {
		t.Errorf("%d steps kept with one call out at a time", n)
	}
	tab.ranged(out, answer(1001, 1), 1, 0, 0, unix.F_WRLCK, 0)
	out = testBegin(tab, id)
	for seq := uint64(1002); seq <= 2000; seq++ {
		take(tab, id, 1, seq, seq%2, seq%2, unix.F_WRLCK)
	}
	tab.ranged(out, answer(2001, 1), 1, 0, 0, unix.F_WRLCK, 0)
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
	if tab.ownerReleased(testReleasingOwner(tab, id), refused); heldOf(tab, id) == nil {
		t.Fatal("a refused LockRelease changed the record")
	}
	tab.ownerReleased(testReleasingOwner(tab, id), answer(3, 1))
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
	tab.ownerReleased(testReleasingOwner(tab, home), answer(3, 1))
	if tab.owned(home) || !tab.owned(pin) {
		t.Errorf("after a LockRelease through share 0: owned %v through share 0, %v through share 2", tab.owned(home), tab.owned(pin))
	}
}

// A stale answer changes nothing, not even the lock_gen the current run's
// own answers are measured against.
func TestStaleAnswerTakesNoLapse(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	inA := testBegin(tab, id)
	tab.newRun("run-b")
	unhold(tab)
	if lost, stale := tab.ranged(inA, lockAnswer{run: "run-b", seq: 9, gen: 2}, 1, 0, 9, unix.F_WRLCK, 0); lost || !stale {
		t.Errorf("a call to the run before answered by the new one: lost %v, stale %v; want false, true", lost, stale)
	}
	if lost, _ := tab.ranged(testBegin(tab, id), lockAnswer{run: "run-b", seq: 1, gen: 2}, 1, 0, 9, unix.F_WRLCK, 0); !lost {
		t.Error("the new run's first answer under lock_gen 2 did not report the lapse")
	}
}

// LockRenew's lock_seq raises the mark of the calls sent after it, so a
// Release answered ESTALE is placed after a take the service decided before
// the renewal, as a Release numbered after both would be: the take links its
// handle first, so the record outlives the Release.
func TestRenewalNumberMarksLaterCalls(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	rebound := answer(0, 0)
	rebound.errno = unix.ESTALE
	for _, a := range []lockAnswer{answer(6, 1), rebound} {
		tab := lockTableFor(t)
		take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
		late := testBegin(tab, id)
		tab.heard(lockRun, 5, 1)
		tab.released(testReleasing(tab, 1), a)
		tab.ranged(late, answer(4, 1), 2, 20, 29, unix.F_WRLCK, 0)
		if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_WRLCK}, {20, 29, unix.F_WRLCK}}; !slices.Equal(got, want) {
			t.Errorf("a Release answered errno %d after a renewal at 5 and a take at 4: held %v, want %v", a.errno, got, want)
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
	if !tab.failed(testBegin(tab, id)) {
		t.Error("a downgrade given up in its run was no loss")
	}
	if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("after a downgrade given up: held %v, want %v", got, want)
	}
	unhold(tab)
	before := testBegin(tab, id)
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
	wait := testBegin(tab, id)
	interim := lockAnswer{run: lockRun, errno: unix.EINPROGRESS}
	if lost, stale := tab.ranged(wait, interim, 1, 0, 9, unix.F_WRLCK, 0); lost || stale {
		t.Errorf("EINPROGRESS: lost %v, stale %v", lost, stale)
	}
	take(tab, id, 2, 5, 0, 9, unix.F_RDLCK)
	tab.ranged(wait, answer(4, 1), 1, 0, 9, unix.F_WRLCK, 0)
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
		tab.opened(1, 0, 7)
		if c.held != unix.F_UNLCK {
			tab.flocked(testBeginFlock(tab, 1), answer(1, 1), false, c.held)
		}
		a := answer(c.seq, 2)
		if c.seq == 0 {
			a.gen = 0
		}
		a.errno = c.errno
		if lost, stale := tab.flocked(testBeginFlock(tab, 1), a, c.wait, c.typ); lost != (c.seq != 0) || stale {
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

// A call that will get no answer, whose program was told it ran, leaves what
// the table holds and reports a loss: an unlock, a LockRelease, a Release, a
// flock unlock. The caller ends such calls before a new run.
func TestCallWithoutAnAnswerLeavesWhatTheProgramGaveUp(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	for _, c := range []struct {
		name  string
		end   func(tab *lockTable, c *lockCall) bool
		held  []lockRange
		flock bool
	}{
		{"an unlock of 0 to 4", func(tab *lockTable, c *lockCall) bool { return tab.lostUnlock(c, 0, 4) }, []lockRange{{5, 9, unix.F_WRLCK}}, true},
		{"a LockRelease", func(tab *lockTable, c *lockCall) bool { return tab.lostUnlock(c, 0, offsetMax) }, nil, true},
		{"a Release", func(tab *lockTable, c *lockCall) bool { return tab.lostRelease(c) }, nil, false},
		{"a flock unlock", func(tab *lockTable, c *lockCall) bool { return tab.lostFlockUnlock(c) }, []lockRange{{0, 9, unix.F_WRLCK}}, false},
	} {
		tab := lockTableFor(t)
		tab.opened(1, 0, 7)
		take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
		tab.flocked(testBeginFlock(tab, 1), answer(2, 1), false, unix.F_WRLCK)
		var call *lockCall
		switch c.name {
		case "a Release":
			call = testReleasing(tab, 1)
		case "a flock unlock":
			call = testBeginFlock(tab, 1)
		default:
			call = testBegin(tab, id)
		}
		if !c.end(tab, call) {
			t.Errorf("%s without an answer was no loss", c.name)
		}
		tab.newRun("run-b")
		if got := heldOf(tab, id); !slices.Equal(got, c.held) {
			t.Errorf("%s without an answer: held %v, want %v", c.name, got, c.held)
		}
		f := tab.files[1]
		if flock := f != nil && len(f.flock.now().ranges) > 0; flock != c.flock {
			t.Errorf("%s without an answer: flock held %v, want %v", c.name, flock, c.flock)
		}
	}
}

// An unlock without an answer is placed just after its mark, before a take
// answered later: the program that was told the take ran still holds it.
func TestUnlockWithoutAnAnswerComesBeforeALaterTake(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	tab.flocked(testBeginFlock(tab, 1), answer(2, 1), false, unix.F_RDLCK)
	unlock, flockUnlock := testBegin(tab, id), testBeginFlock(tab, 1)
	take(tab, id, 1, 3, 0, 9, unix.F_WRLCK)
	tab.flocked(testBeginFlock(tab, 1), answer(4, 1), false, unix.F_WRLCK)
	tab.lostUnlock(unlock, 0, 9)
	tab.lostFlockUnlock(flockUnlock)
	tab.newRun("run-b")
	if got, want := heldOf(tab, id), []lockRange{{0, 9, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("held %v, want %v", got, want)
	}
	if r := tab.files[1].flock.now().ranges; len(r) != 1 || r[0].typ != unix.F_WRLCK {
		t.Errorf("flock %v, want the exclusive flock answered after the unlock was sent", r)
	}
}

func TestReleaseAndNewRunCoverFlocks(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.flocked(testBeginFlock(tab, 1), answer(1, 1), false, unix.F_WRLCK)
	busy := answer(0, 0)
	busy.errno = unix.EBUSY
	tab.released(testReleasing(tab, 1), busy)
	if !tab.holding() {
		t.Error("a Release refused with EBUSY forgot the flock")
	}
	tab.released(testReleasing(tab, 1), answer(2, 1))
	if tab.holding() {
		t.Error("the flock of a released handle is still held")
	}
	tab.opened(2, 0, 7)
	late := testBeginFlock(tab, 2)
	tab.flocked(testBeginFlock(tab, 2), answer(50, 1), false, unix.F_WRLCK)
	tab.newRun("run-b")
	unhold(tab)
	unlock := testBeginFlock(tab, 2)
	tab.flocked(late, answer(51, 1), false, unix.F_RDLCK)
	tab.flocked(unlock, lockAnswer{run: "run-b", seq: 1, gen: 1}, false, unix.F_UNLCK)
	if tab.holding() {
		t.Errorf("the new run's flock unlock did not come after the old run's take: %v", tab.files[2].flock.now())
	}
}

// A flock call given up ends, and is a loss in its run.
func TestFailedFlockCallEnds(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	if !tab.failed(testBeginFlock(tab, 1)) {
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
	tab.opened(1, 0, 7)
	wait := testBeginFlock(tab, 1)
	tab.flocked(wait, lockAnswer{run: lockRun, errno: unix.EINPROGRESS}, true, unix.F_WRLCK)
	tab.flocked(testBeginFlock(tab, 1), answer(5, 1), false, unix.F_RDLCK)
	tab.flocked(wait, answer(4, 1), true, unix.F_WRLCK)
	if r := tab.files[1].flock.now().ranges; len(r) != 1 || r[0].typ != unix.F_RDLCK {
		t.Errorf("a wait decided at 4 answered after a conversion at 5: flock %v, want a read flock", r)
	}
}

// After a lapse, a file whose lock was ever exclusive is fenced and its locks
// forgotten; a shared lock never upgraded is taken again through its links.
func TestLapseFencesExclusiveFilesAndRetakesSharedLocks(t *testing.T) {
	tab := lockTableFor(t)
	downgraded, shared, renewed := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 1}, lockID{node: 11, owner: 1}
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	tab.opened(3, 0, 8)
	tab.opened(4, 0, 9)
	tab.opened(5, 0, 10)
	tab.opened(6, 0, 11)
	tab.opened(7, 0, 7)
	tab.opened(8, 2, 7)
	tab.ranged(testBegin(tab, downgraded), answer(1, 1), 1, 0, 9, unix.F_WRLCK, 0)
	tab.ranged(testBegin(tab, downgraded), answer(2, 1), 1, 0, 9, unix.F_RDLCK, 0)
	tab.ranged(testBegin(tab, shared), answer(3, 1), 2, 0, 9, unix.F_RDLCK, 41)
	tab.ranged(testBegin(tab, shared), answer(4, 1), 3, 40, 49, unix.F_RDLCK, 42)
	tab.flocked(testBeginFlock(tab, 4), answer(5, 1), false, unix.F_WRLCK)
	tab.flocked(testBeginFlock(tab, 5), answer(6, 1), false, unix.F_RDLCK)
	tab.ranged(testBegin(tab, renewed), answer(7, 1), 6, 0, 0, unix.F_WRLCK, 0)
	tab.ranged(testBegin(tab, renewed), answer(8, 1), 6, 0, 0, unix.F_UNLCK, 0)
	tab.ranged(testBegin(tab, renewed), answer(9, 1), 6, 0, 0, unix.F_RDLCK, 0)
	if lost, _ := tab.heard(lockRun, 10, 2); !lost {
		t.Fatal("the lapse was not reported")
	}
	fence, retakes := recoverAll(t, tab)
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	if want := []fileKey{{0, 7}, {0, 9}}; !slices.Equal(fence, want) {
		t.Errorf("fenced %v, want %v: a write range downgraded since, and an exclusive flock", fence, want)
	}
	slices.SortFunc(retakes, func(a, b lockRetake) int {
		return cmp.Or(cmp.Compare(a.id.node, b.id.node), cmp.Compare(a.h, b.h), cmp.Compare(a.start, b.start))
	})
	want := []lockRetake{
		{id: shared, h: 2, start: 0, end: 9, pid: 42},
		{id: shared, h: 2, start: 40, end: 49, pid: 42},
		{id: shared, h: 3, start: 0, end: 9, pid: 42},
		{id: lockID{node: 10}, h: 5, flock: true},
		{id: renewed, h: 6, start: 0, end: 0},
	}
	if !slices.Equal(retakes, want) {
		t.Errorf("retakes\n%+v, want every shared range through the first link, one through each other link, the last taker's pid, a record that ended counted afresh\n%+v", retakes, want)
	}
	if !tab.fenced(1) || !tab.fenced(7) || !tab.fenced(4) || tab.fenced(2) || tab.fenced(8) {
		t.Errorf("fenced 1 %v, 7 %v, 4 %v; not 2 %v, 8 through another share %v", tab.fenced(1), tab.fenced(7), tab.fenced(4), tab.fenced(2), tab.fenced(8))
	}
	if tab.owned(downgraded) || tab.files[4].flock.now().ranges != nil {
		t.Errorf("the fenced files' record kept %v, flock %v", tab.owned(downgraded), tab.files[4].flock.now())
	}
	if fence, retakes := recoverAll(t, tab); fence != nil || retakes != nil {
		t.Errorf("a second recovery with nothing lost: fence %v, retakes %v", fence, retakes)
	}
}

// A new run holds nothing: each believed lock is lost.
func TestNewRunLosesEveryLock(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	tab.newRun("run-b")
	if _, retakes := recoverAll(t, tab); len(retakes) != 1 {
		t.Errorf("after a new run: retakes %+v, want the read range", retakes)
	}
}

// A take answered under a lock_gen older than one heard was decided before
// the lapse that dropped it: it is lost.
func TestTakeAnsweredUnderAnOlderGenerationIsLost(t *testing.T) {
	id, fresh := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	tab.opened(3, 0, 9)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	upgrade, take2, flock := testBegin(tab, id), testBegin(tab, fresh), testBeginFlock(tab, 3)
	tab.heard(lockRun, 6, 2)
	for _, c := range []struct {
		name string
		lost bool
	}{
		{"an upgrade", func() bool { l, _ := tab.ranged(upgrade, answer(3, 1), 1, 0, 9, unix.F_WRLCK, 0); return l }()},
		{"a take", func() bool { l, _ := tab.ranged(take2, answer(2, 1), 2, 20, 29, unix.F_WRLCK, 0); return l }()},
		{"a flock", func() bool { l, _ := tab.flocked(flock, answer(4, 1), false, unix.F_WRLCK); return l }()},
	} {
		if !c.lost {
			t.Errorf("%s answered under lock_gen 1 after lock_gen 2 was no loss", c.name)
		}
	}
	fence, _ := recoverAll(t, tab)
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	if want := []fileKey{{0, 7}, {0, 8}, {0, 9}}; !slices.Equal(fence, want) {
		t.Errorf("fenced %v, want %v", fence, want)
	}
}

// A Release answered ESTALE, a call given up in its run and an unlock that
// will get no answer leave locks the service may no longer hold: they are
// lost.
func TestLossesWithinARunAreRecovered(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	take(tab, id, 2, 2, 20, 29, unix.F_RDLCK)
	rebound := answer(0, 0)
	rebound.errno = unix.ESTALE
	tab.released(testReleasing(tab, 1), rebound)
	if fence, _ := recoverAll(t, tab); len(fence) != 1 {
		t.Errorf("after ESTALE: fence %v, want the file whose record held a write", fence)
	}
	other := lockID{node: 8, owner: 1}
	tab.opened(3, 0, 8)
	take(tab, other, 3, 3, 0, 9, unix.F_RDLCK)
	tab.failed(testBegin(tab, other))
	if _, retakes := recoverAll(t, tab); len(retakes) != 1 {
		t.Errorf("after a call given up in its run: retakes %+v, want the read range", retakes)
	}
	tab.opened(4, 0, 9)
	tab.flocked(testBeginFlock(tab, 4), answer(4, 1), false, unix.F_RDLCK)
	tab.failed(testBeginFlock(tab, 4))
	if _, retakes := recoverAll(t, tab); !slices.Equal(retakes, []lockRetake{{id: lockID{node: 9}, h: 4, flock: true}}) {
		t.Errorf("after a flock call given up in its run: retakes %+v, want the read flock", retakes)
	}
	unlocked := lockID{node: 10, owner: 1}
	tab.opened(5, 0, 10)
	tab.opened(6, 0, 11)
	take(tab, unlocked, 5, 5, 0, 9, unix.F_WRLCK)
	tab.flocked(testBeginFlock(tab, 6), answer(6, 1), false, unix.F_WRLCK)
	unlock, flockUnlock := testBegin(tab, unlocked), testBeginFlock(tab, 6)
	tab.lostUnlock(unlock, 5, 9)
	tab.lostFlockUnlock(flockUnlock)
	fence, _ := recoverAll(t, tab)
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	if want := []fileKey{{0, 10}, {0, 11}}; !slices.Equal(fence, want) {
		t.Errorf("after an unlock and a flock unlock of exclusive locks without an answer: fence %v, want %v", fence, want)
	}
}

// A retake refused fences its file: the earlier handles fail and the file's
// locks are forgotten.
func TestRefusedRetakeFencesTheFile(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	tab.opened(2, 0, 7)
	tab.flocked(testBeginFlock(tab, 2), answer(2, 1), false, unix.F_RDLCK)
	tab.fence(fileKey{0, 7})
	if !tab.fenced(1) || !tab.fenced(2) || tab.owned(id) || tab.holding() {
		t.Errorf("after a fence: handles fenced %v and %v, record kept %v, holding %v", tab.fenced(1), tab.fenced(2), tab.owned(id), tab.holding())
	}
}

// A lapse loses only what was held when it was heard: a fresh take whose
// answer is the first under the new lock_gen was decided after it, so an
// exclusive one does not fence its file and a shared one is not taken again.
func TestFreshTakeUnderTheNewGenerationIsNotLost(t *testing.T) {
	held, fresh, freshRead := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 1}, lockID{node: 10, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	tab.opened(3, 0, 9)
	tab.opened(4, 0, 10)
	tab.opened(5, 0, 11)
	take(tab, held, 1, 1, 0, 9, unix.F_RDLCK)
	read, write, flock, readFlock := testBegin(tab, freshRead), testBegin(tab, fresh), testBeginFlock(tab, 3), testBeginFlock(tab, 5)
	if lost, _ := tab.ranged(write, answer(4, 2), 2, 0, 9, unix.F_WRLCK, 0); !lost {
		t.Error("the first answer under lock_gen 2 did not report the lapse")
	}
	tab.flocked(flock, answer(5, 2), false, unix.F_WRLCK)
	tab.ranged(read, answer(6, 2), 4, 0, 9, unix.F_RDLCK, 0)
	tab.flocked(readFlock, answer(7, 2), false, unix.F_RDLCK)
	fence, retakes := recoverAll(t, tab)
	if want := []lockRetake{{id: held, h: 1, start: 0, end: 9}}; fence != nil || !slices.Equal(retakes, want) {
		t.Errorf("fence %v, retakes %+v; want no fence and %+v", fence, retakes, want)
	}
}

// Whether a file is fenced is decided by what it held when the lapse was
// heard: an exclusive record unlocked by the first answer under the new
// lock_gen is still fenced.
func TestFenceIsDecidedAtTheLoss(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.ranged(testBegin(tab, id), answer(3, 2), 1, 0, 9, unix.F_UNLCK, 0)
	if fence, _ := recoverAll(t, tab); !slices.Equal(fence, []fileKey{{0, 7}}) {
		t.Errorf("fence %v, want the file whose write the lapse dropped", fence)
	}
}

// A fenced file stays fenced while a handle of it from before the fence is
// open, so new opens and path calls naming it fail too; it is not once the
// last such handle's Release ran or was given up.
func TestFencedFileLastsUntilItsEarlierHandlesClose(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	file, otherShare := fileKey{0, 7}, fileKey{2, 7}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 7)
	tab.opened(3, 2, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	if tab.fencedFile(file) {
		t.Error("a file was fenced before any loss")
	}
	tab.heard(lockRun, 2, 2)
	recoverAll(t, tab)
	if !tab.fencedFile(file) || tab.fencedFile(otherShare) {
		t.Errorf("after the fence: file fenced %v, through another share %v; want true, false", tab.fencedFile(file), tab.fencedFile(otherShare))
	}
	tab.released(testReleasing(tab, 1), answer(3, 2))
	if !tab.fencedFile(file) {
		t.Error("the file was no longer fenced with an earlier handle still open")
	}
	tab.lostRelease(testReleasing(tab, 2))
	if tab.fencedFile(file) {
		t.Error("the file was still fenced after the Release of its last earlier handle was given up")
	}
}

// A retake refused fences its file: the fence forgets the file's records and
// flocks, and the answers of that file's retakes still out change nothing.
func TestLateAnswerOnAFencedFileIsNotRetaken(t *testing.T) {
	refused, late := lockID{node: 7, owner: 1}, lockID{node: 7, owner: 2}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 7)
	take(tab, refused, 1, 1, 0, 9, unix.F_RDLCK)
	take(tab, late, 2, 2, 20, 29, unix.F_RDLCK)
	tab.flocked(testBeginFlock(tab, 2), answer(3, 1), false, unix.F_RDLCK)
	tab.heard(lockRun, 4, 2)
	_, retakes, err := tab.recover(noWait())
	if err != nil || len(retakes) != 3 {
		t.Fatalf("recover: retakes %+v, %v; want three", retakes, err)
	}
	refusal := answer(5, 2)
	refusal.errno = unix.EAGAIN
	for _, rt := range retakes {
		if rt.id == refused {
			tab.ranged(rt.c, refusal, rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
		}
	}
	tab.fence(fileKey{0, 7})
	for _, rt := range retakes {
		if rt.flock {
			tab.flocked(rt.c, answer(6, 2), false, unix.F_RDLCK)
		} else if rt.id == late {
			tab.ranged(rt.c, answer(7, 2), rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
		}
	}
	if tab.owned(late) || tab.files[2].flock.now().ranges != nil || !tab.recovered() {
		t.Errorf("after late answers on a fenced file: record %v, flock %v; want nothing held and the recovery ended", heldOf(tab, late), tab.files[2].flock.now().ranges)
	}
}

// A lost lock that is exclusive when recovery decides fences its file, even
// when it was shared at the loss: an upgrade out at a lapse, and a
// write answered after an unlock that got no answer, may be locks the
// service does not hold.
func TestExclusiveWhileLostFencesTheFile(t *testing.T) {
	upgraded := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	take(tab, upgraded, 1, 1, 0, 9, unix.F_RDLCK)
	tab.flocked(testBeginFlock(tab, 2), answer(2, 1), false, unix.F_RDLCK)
	upgrade, conversion := testBegin(tab, upgraded), testBeginFlock(tab, 2)
	tab.heard(lockRun, 3, 2)
	tab.ranged(upgrade, answer(4, 2), 1, 0, 9, unix.F_WRLCK, 0)
	tab.flocked(conversion, answer(5, 2), false, unix.F_WRLCK)
	fence, retakes := recoverAll(t, tab)
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	if want := []fileKey{{0, 7}, {0, 8}}; !slices.Equal(fence, want) || retakes != nil {
		t.Errorf("after upgrades answered under the new lock_gen: fence %v, retakes %+v; want %v and none", fence, retakes, want)
	}

	unlocked := lockID{node: 9, owner: 1}
	tab = lockTableFor(t)
	tab.opened(1, 0, 9)
	take(tab, unlocked, 1, 1, 0, 9, unix.F_RDLCK)
	release, write := testReleasingOwner(tab, unlocked), testBegin(tab, unlocked)
	tab.lostUnlock(release, 0, offsetMax)
	tab.ranged(write, answer(2, 1), 1, 0, 9, unix.F_WRLCK, 0)
	if fence, retakes := recoverAll(t, tab); !slices.Equal(fence, []fileKey{{0, 9}}) || retakes != nil {
		t.Errorf("after a LockRelease without an answer and a write answered later: fence %v, retakes %+v; want the file and none", fence, retakes)
	}
}

// An Open out when its file was fenced binds a fenced handle.
func TestOpenOutAtTheFenceIsFenced(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.heard(lockRun, 2, 2)
	recoverAll(t, tab)
	if fenced := tab.opened(2, 0, 7); !fenced || !tab.fenced(2) {
		t.Errorf("an Open answered after the fence: opened reported %v, handle fenced %v; want both", fenced, tab.fenced(2))
	}
	if fenced := tab.opened(3, 2, 7); fenced || tab.fenced(3) {
		t.Errorf("an Open through another share: opened reported %v, handle fenced %v; want neither", fenced, tab.fenced(3))
	}
}

func callsOut(tab *lockTable) (n int) {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	for _, r := range tab.records {
		n += len(r.out)
	}
	for _, f := range tab.files {
		n += len(f.flock.out)
	}
	return n
}

// lockCallsOut counts the calls out that are not Releases, which a
// recovery admits through a handle holding nothing.
func lockCallsOut(tab *lockTable) (n int) {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	calls := map[*lockCall]bool{}
	for _, r := range tab.records {
		for c := range r.out {
			calls[c] = !c.closing
		}
	}
	for _, f := range tab.files {
		for c := range f.flock.out {
			calls[c] = !c.closing
		}
	}
	for _, lock := range calls {
		if lock {
			n++
		}
	}
	return n
}

// From a loss until recovered no program call begins: recover decides once
// the calls out at the loss have ended, a write begun during the recovery
// comes after its retakes, and a call that waits can give up.
func TestRecoveryHoldsLockCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	held, other := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	take(tab, held, 1, 1, 0, 9, unix.F_RDLCK)
	take(tab, other, 2, 2, 0, 9, unix.F_RDLCK)
	release, write := testReleasingOwner(tab, other), testBegin(tab, other)
	tab.heard(lockRun, 3, 2)
	if _, err := tab.begin(noWait(), held, 1); err == nil {
		t.Fatal("a call began after the loss")
	}
	if _, err := tab.beginFlock(noWait(), 1); err == nil {
		t.Fatal("a flock call began after the loss")
	}
	if _, err := tab.releasing(noWait(), 1); err == nil {
		t.Fatal("a Release began after the loss")
	}
	waiting, giveUp := context.WithCancel(ctx)
	defer giveUp()
	gaveUp := make(chan error, 1)
	go func() {
		_, err := tab.begin(waiting, held, 1)
		gaveUp <- err
	}()
	upgrade := make(chan *lockCall, 1)
	go func() {
		c, err := tab.begin(ctx, held, 1)
		if err != nil {
			t.Error(err)
		}
		upgrade <- c
	}()
	type decision struct {
		fence   []fileKey
		retakes []lockRetake
	}
	decided := make(chan decision, 1)
	go func() {
		fence, retakes, err := tab.recover(ctx)
		if err != nil {
			t.Error(err)
		}
		decided <- decision{fence, retakes}
	}()
	select {
	case <-decided:
		t.Fatal("recover decided with calls out")
	case <-time.After(50 * time.Millisecond):
	}
	tab.lostUnlock(release, 0, offsetMax)
	tab.ranged(write, answer(4, 2), 2, 0, 9, unix.F_WRLCK, 0)
	d := <-decided
	if !slices.Equal(d.fence, []fileKey{{0, 8}}) || len(d.retakes) != 1 || d.retakes[0].id != held {
		t.Fatalf("decided fence %v, retakes %+v; want the file of the write answered after a LockRelease without an answer, and the read", d.fence, d.retakes)
	}
	giveUp()
	if err := <-gaveUp; !errors.Is(err, context.Canceled) {
		t.Errorf("a waiting call that gave up: %v", err)
	}
	rt := d.retakes[0]
	if tab.recovered() {
		t.Fatal("the recovery ended with a retake out")
	}
	tab.ranged(rt.c, answer(5, 2), rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
	select {
	case <-upgrade:
		t.Fatal("a call began before recovered")
	case <-time.After(50 * time.Millisecond):
	}
	if !tab.recovered() {
		t.Fatal("the recovery did not end")
	}
	tab.ranged(<-upgrade, answer(6, 2), 1, 0, 9, unix.F_WRLCK, 0)
	if got, want := heldOf(tab, held), []lockRange{{0, 9, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("held %v, want %v: the retake comes before a write begun during the recovery", got, want)
	}
}

// A recovery and program calls (range calls, wait slices, flock takes,
// conversions and unlocks, and Releases of handles with a flock, ranges or
// both) started together, many times: no call begins between the loss and
// recovered, recover decides with no program call out, the calls that
// waited go on after it, a waiter that gives up leaves, and a stream of wait
// slices on one record holds the recovery up by the one slice out at most.
func TestRecoveryAndCallsTogether(t *testing.T) {
	rounds := 2000
	if testing.Short() {
		rounds = 200
	}
	var out, flocks, releases int
	for round := range rounds {
		at := recoveryRound(t, round)
		if at.any {
			out++
		}
		if at.flock {
			flocks++
		}
		if at.release {
			releases++
		}
		if t.Failed() {
			t.Fatalf("round %d", round)
		}
	}
	t.Logf("of %d rounds, %d had a program call out at the loss, at least %d a flock call, at least %d a Release", rounds, out, flocks, releases)
}

// outAtLoss is what a round had out when the lapse was heard.
type outAtLoss struct{ any, flock, release bool }

func recoveryRound(t *testing.T, round int) (at outAtLoss) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	held, sliced, taker, quitter := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 2}, lockID{node: 9, owner: 3}, lockID{node: 10, owner: 4}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	tab.opened(3, 0, 9)
	take(tab, held, 1, 1, 0, 9, unix.F_RDLCK)
	// A write and an exclusive flock held at the lapse fence their files,
	// and the exclusive flock's handle is closed during the round.
	tab.opened(4, 0, 11)
	tab.opened(5, 0, 12)
	take(tab, lockID{node: 11, owner: 5}, 4, 2, 0, 9, unix.F_WRLCK)
	tab.flocked(testBeginFlock(tab, 5), answer(3, 1), false, unix.F_WRLCK)
	var seq, gen, epoch, sliceCount, flockOut, releaseOut atomic.Uint64
	seq.Store(3)
	gen.Store(1)
	errs := make(chan string, 64)
	// started checks the hold: a call whose start began after the loss was
	// seen (epoch odd) returns only after recovered was called (epoch moved).
	// A lock call through a handle the recovery fenced is refused.
	started := func(start func(context.Context) (*lockCall, error)) *lockCall {
		before := epoch.Load()
		c, err := start(ctx)
		if errors.Is(err, errFenced) {
			return nil
		}
		if err != nil {
			errs <- "a call never began: " + err.Error()
			return nil
		}
		if before%2 == 1 && epoch.Load() == before {
			errs <- "a call began during the recovery"
		}
		return c
	}
	// release sends a Release of h, answered EBUSY first when busy, and
	// again under the same call until it runs. It begins during the
	// recovery only when the table holds nothing through h.
	release := func(h uint64, busy bool) bool {
		before := epoch.Load()
		c, err := tab.releasing(ctx, h)
		if err != nil {
			errs <- "a Release never began: " + err.Error()
			return false
		}
		tab.mu.Lock()
		unlocked := tab.unlocked(h)
		tab.mu.Unlock()
		if before%2 == 1 && epoch.Load() == before && !unlocked {
			errs <- "a Release through a handle with a lock began during the recovery"
		}
		if !unlocked {
			releaseOut.Store(1)
		}
		runtime.Gosched()
		releaseOut.Store(0)
		if busy {
			refused := answer(0, gen.Load())
			refused.errno = unix.EBUSY
			tab.released(c, refused)
			runtime.Gosched()
		}
		tab.released(c, answer(seq.Add(1), gen.Load()))
		return true
	}
	begin := func(id lockID, h uint64) *lockCall {
		return started(func(ctx context.Context) (*lockCall, error) { return tab.begin(ctx, id, h) })
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		<-start
		for range round % 7 {
			runtime.Gosched()
		}
		release(5, round%2 == 0)
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 20 {
			c := begin(sliced, 2)
			if c == nil {
				return
			}
			sliceCount.Add(1)
			runtime.Gosched()
			refused := answer(seq.Add(1), gen.Load())
			refused.errno = unix.EAGAIN
			tab.ranged(c, refused, 2, 0, 0, unix.F_WRLCK, 0)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 20 {
			for _, typ := range []int16{unix.F_RDLCK, unix.F_UNLCK} {
				c := begin(taker, 3)
				if c == nil {
					return
				}
				tab.ranged(c, answer(seq.Add(1), gen.Load()), 3, 0, 9, typ, 0)
			}
		}
	}()
	// Handles opened, locked and closed: a flock only (take, conversion,
	// unlock), a range only, or both, each ended by its Release, also after
	// a lock call refused as the recovery fenced the handle's file.
	go func() {
		defer wg.Done()
		<-start
		for i := range uint64(12) {
			h := 100 + i
			tab.opened(h, 0, h)
			if i%3 != 1 {
				for _, typ := range []int16{unix.F_RDLCK, unix.F_WRLCK, unix.F_UNLCK, unix.F_RDLCK} {
					c := started(func(ctx context.Context) (*lockCall, error) { return tab.beginFlock(ctx, h) })
					if c == nil {
						break
					}
					flockOut.Store(1)
					runtime.Gosched()
					flockOut.Store(0)
					tab.flocked(c, answer(seq.Add(1), gen.Load()), false, typ)
				}
			}
			if i%3 != 0 {
				if c := begin(lockID{node: h, owner: h}, h); c != nil {
					tab.ranged(c, answer(seq.Add(1), gen.Load()), h, 0, 9, unix.F_RDLCK, 0)
				}
			}
			if !release(h, i%2 == 0) {
				return
			}
		}
	}()
	close(start)
	for range round % 13 {
		runtime.Gosched()
	}
	gen.Store(2)
	tab.heard(lockRun, seq.Add(1), 2)
	epoch.Add(1)
	at = outAtLoss{any: callsOut(tab) > 0, flock: flockOut.Load() == 1, release: releaseOut.Load() == 1}
	before := sliceCount.Load()
	waiting, giveUp := context.WithCancel(ctx)
	defer giveUp()
	gaveUp := make(chan error, 1)
	go func() {
		_, err := tab.begin(waiting, quitter, 0)
		gaveUp <- err
	}()
	for first := true; ; first = false {
		if ctx.Err() != nil {
			t.Fatalf("the recovery did not end: %v", ctx.Err())
		}
		_, retakes, err := tab.recover(ctx)
		if err != nil {
			t.Fatalf("recover: %v", err)
		}
		if n := lockCallsOut(tab); n != len(retakes) {
			t.Errorf("recover decided with %d program calls out", n-len(retakes))
		}
		if flockOut.Load() == 1 || releaseOut.Load() == 1 {
			t.Error("recover decided with a flock call or a Release out")
		}
		if n := sliceCount.Load() - before; n > 1 {
			t.Errorf("%d wait slices began before recover decided, want the one out at most", n)
		}
		if first {
			giveUp()
			if err := <-gaveUp; !errors.Is(err, context.Canceled) {
				t.Errorf("a waiting call that gave up: %v", err)
			}
		}
		for _, rt := range retakes {
			a := answer(seq.Add(1), 2)
			if rt.flock {
				tab.flocked(rt.c, a, false, unix.F_RDLCK)
			} else {
				tab.ranged(rt.c, a, rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
			}
		}
		epoch.Add(1)
		if tab.recovered() {
			break
		}
		epoch.Add(1)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the calls that waited did not go on")
	}
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	if callsOut(tab) != 0 || tab.owned(quitter) {
		t.Errorf("after the round: %d calls out, the waiter that gave up owns a record %v", callsOut(tab), tab.owned(quitter))
	}
	return at
}

// A loss reported during a recovery, here a retake given up, extends it:
// recovered does not end it until a second recover has retaken what was
// lost again.
func TestLossDuringRecoveryExtendsIt(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	for _, failedFlock := range []bool{false, true} {
		tab := lockTableFor(t)
		tab.opened(1, 0, 7)
		tab.opened(2, 0, 8)
		take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
		tab.flocked(testBeginFlock(tab, 2), answer(2, 1), false, unix.F_RDLCK)
		tab.heard(lockRun, 3, 2)
		for i := range 2 {
			_, retakes, err := tab.recover(noWait())
			if err != nil || len(retakes) != 2-i {
				t.Fatalf("failed flock %v, recover %d: retakes %+v, %v; want %d", failedFlock, i, retakes, err, 2-i)
			}
			for j, rt := range retakes {
				a := answer(uint64(4+2*i+j), 2)
				if i == 0 && rt.flock == failedFlock {
					tab.failed(rt.c)
				} else if rt.flock {
					tab.flocked(rt.c, a, false, unix.F_RDLCK)
				} else {
					tab.ranged(rt.c, a, rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
				}
			}
			if ended := tab.recovered(); ended != (i == 1) {
				t.Errorf("failed flock %v, recover %d: recovered %v", failedFlock, i, ended)
			}
		}
	}
}

// A Release of a handle that holds only a flock is a call out: recover waits
// for it, then retakes nothing. One refused at the kept bound (EBUSY) stays
// out until the Release sent again under it is answered. A flock call whose
// handle's entry is gone ends.
func TestReleaseOfAFlockOnlyHandleIsOut(t *testing.T) {
	for _, busy := range []bool{false, true} {
		tab := lockTableFor(t)
		tab.opened(1, 0, 7)
		tab.flocked(testBeginFlock(tab, 1), answer(1, 1), false, unix.F_RDLCK)
		release := testReleasing(tab, 1)
		tab.heard(lockRun, 2, 2)
		if _, _, err := tab.recover(noWait()); err == nil {
			t.Fatalf("busy %v: recover decided with the Release out", busy)
		}
		if busy {
			refused := answer(0, 2)
			refused.errno = unix.EBUSY
			tab.released(release, refused)
			if _, _, err := tab.recover(noWait()); err == nil {
				t.Fatal("recover decided with a Release answered EBUSY not sent again")
			}
		}
		tab.released(release, answer(3, 2))
		_, retakes, err := tab.recover(noWait())
		if err != nil || len(retakes) != 0 {
			t.Fatalf("busy %v: retakes %+v, %v; want none", busy, retakes, err)
		}
		if !tab.recovered() {
			t.Errorf("busy %v: the recovery did not end", busy)
		}
	}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take, unlock := testBeginFlock(tab, 1), testBeginFlock(tab, 1)
	tab.lostRelease(testReleasing(tab, 1))
	tab.flocked(take, answer(2, 1), false, unix.F_RDLCK)
	tab.lostFlockUnlock(unlock)
	if tab.holding() || callsOut(tab) != 0 {
		t.Errorf("flock calls through a handle whose entry is gone: holding %v, %d calls out", tab.holding(), callsOut(tab))
	}
}

// The Release of a handle that holds nothing, begun before a loss, does not
// make a guest that holds no lock renew its lease or stamp its calls, and
// no recovery waits for it: nothing is taken again through that handle. Its
// answer still forgets the handle.
func TestReleaseOfAnUnlockedHandleHoldsNothing(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	closing := testReleasing(tab, 1)
	if tab.holding() {
		t.Error("holding with only a Release out")
	}
	tab.heard(lockRun, 1, 2)
	if _, retakes, err := tab.recover(noWait()); err != nil || len(retakes) != 0 || !tab.recovered() {
		t.Errorf("recover with the Release out = retakes %+v, %v; want none and the recovery ended", retakes, err)
	}
	tab.released(closing, answer(2, 2))
	if tab.files[1] != nil || callsOut(tab) != 0 {
		t.Error("the answered Release left the handle's entry or a call out")
	}
}
