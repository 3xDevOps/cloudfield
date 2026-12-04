package home

import (
	"cmp"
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
	tab.ranged(tab.begin(id), answer(seq, 1), h, start, end, typ, 0)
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
	c := tab.begin(id)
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
	tab.ranged(tab.begin(id), refused, 1, 0, 4, unix.F_UNLCK, 0)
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
		if lost, _ := tab.ranged(tab.begin(id), answer(c.seq, c.gen), 1, c.seq*10, c.seq*10, unix.F_RDLCK, 0); lost != c.lost {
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
	tab.released(tab.releasing(1), answer(3, 1))
	if got, want := heldOf(tab, id), []lockRange{{0, 1, unix.F_WRLCK}}; !slices.Equal(got, want) {
		t.Errorf("a Release of one of the record's two links left %v, want %v", got, want)
	}
	tab.released(tab.releasing(2), answer(4, 1))
	if tab.owned(id) {
		t.Errorf("a Release of the record's last link left %v", heldOf(tab, id))
	}
	out := tab.begin(id)
	take(tab, id, 1, 5, 0, 0, unix.F_WRLCK)
	take(tab, id, 1, 6, 0, 0, unix.F_UNLCK)
	take(tab, id, 2, 7, 1, 1, unix.F_WRLCK)
	tab.released(tab.releasing(1), answer(8, 1))
	tab.ranged(out, answer(0, 0), 1, 0, 0, unix.F_WRLCK, 0)
	if got := heldOf(tab, id); len(got) != 1 {
		t.Errorf("a Release of a handle linked to a record that ended at its last range left %v, want byte 1", got)
	}
	tab.released(tab.releasing(2), answer(9, 1))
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
	inB := tab.begin(id)
	tab.newRun("run-c")
	if _, stale := tab.ranged(inB, lockAnswer{run: "run-b", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK, 0); !stale {
		t.Error("an answer from a run never made current was not stale")
	}
	if lost, stale := tab.heard("run-b", 0, 1); lost || !stale {
		t.Errorf("run-b heard: lost %v, stale %v", lost, stale)
	}
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{run: "run-c", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK, 0); stale {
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
		takeCall, wait := tab.begin(id), tab.begin(id)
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
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_WRLCK, 0); !stale || tab.owned(id) {
		t.Errorf("an answer without a run, before any run: stale %v, owned %v", stale, tab.owned(id))
	}
	tab.newRun(lockRun)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	other := lockID{node: 8, owner: 1}
	tab.failed(tab.begin(other))
	if tab.owned(other) {
		t.Error("a call that failed left its record")
	}
	if _, stale := tab.ranged(tab.begin(id), lockAnswer{errno: unix.EIO}, 1, 0, 9, unix.F_UNLCK, 0); !stale {
		t.Error("an answer without a run was not stale")
	}
	if _, stale := tab.ranged(tab.begin(id), answer(2, 1), 1, 20, 29, unix.F_WRLCK, 0); stale || len(heldOf(tab, id)) != 2 {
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
	if lost, _ := tab.released(tab.releasing(1), rebound); !lost || heldOf(tab, id) != nil {
		t.Errorf("a Release answered ESTALE: lost %v, held %v; want the loss and the record ended", lost, heldOf(tab, id))
	}
}

func TestStepsFoldWhileCallsOverlap(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	out := tab.begin(id)
	for seq := uint64(1); seq <= 1000; seq++ {
		next := tab.begin(id)
		tab.ranged(out, answer(seq, 1), 1, seq%2, seq%2, unix.F_WRLCK, 0)
		out = next
	}
	if n := len(tab.records[id].steps); n > 2 {
		t.Errorf("%d steps kept with one call out at a time", n)
	}
	tab.ranged(out, answer(1001, 1), 1, 0, 0, unix.F_WRLCK, 0)
	out = tab.begin(id)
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
	if lost, stale := tab.ranged(inA, lockAnswer{run: "run-b", seq: 9, gen: 2}, 1, 0, 9, unix.F_WRLCK, 0); lost || !stale {
		t.Errorf("a call to the run before answered by the new one: lost %v, stale %v; want false, true", lost, stale)
	}
	if lost, _ := tab.ranged(tab.begin(id), lockAnswer{run: "run-b", seq: 1, gen: 2}, 1, 0, 9, unix.F_WRLCK, 0); !lost {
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
		late := tab.begin(id)
		tab.heard(lockRun, 5, 1)
		tab.released(tab.releasing(1), a)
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
		tab.flocked(tab.beginFlock(1), answer(2, 1), false, unix.F_WRLCK)
		var call *lockCall
		switch c.name {
		case "a Release":
			call = tab.releasing(1)
		case "a flock unlock":
			call = tab.beginFlock(1)
		default:
			call = tab.begin(id)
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
	tab.flocked(tab.beginFlock(1), answer(2, 1), false, unix.F_RDLCK)
	unlock, flockUnlock := tab.begin(id), tab.beginFlock(1)
	take(tab, id, 1, 3, 0, 9, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(1), answer(4, 1), false, unix.F_WRLCK)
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
	tab.opened(2, 0, 7)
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

// A flock call given up ends, and is a loss in its run.
func TestFailedFlockCallEnds(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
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
	tab.opened(1, 0, 7)
	wait := tab.beginFlock(1)
	tab.flocked(wait, lockAnswer{run: lockRun, errno: unix.EINPROGRESS}, true, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(1), answer(5, 1), false, unix.F_RDLCK)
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
	tab.ranged(tab.begin(downgraded), answer(1, 1), 1, 0, 9, unix.F_WRLCK, 0)
	tab.ranged(tab.begin(downgraded), answer(2, 1), 1, 0, 9, unix.F_RDLCK, 0)
	tab.ranged(tab.begin(shared), answer(3, 1), 2, 0, 9, unix.F_RDLCK, 41)
	tab.ranged(tab.begin(shared), answer(4, 1), 3, 40, 49, unix.F_RDLCK, 42)
	tab.flocked(tab.beginFlock(4), answer(5, 1), false, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(5), answer(6, 1), false, unix.F_RDLCK)
	tab.ranged(tab.begin(renewed), answer(7, 1), 6, 0, 0, unix.F_WRLCK, 0)
	tab.ranged(tab.begin(renewed), answer(8, 1), 6, 0, 0, unix.F_UNLCK, 0)
	tab.ranged(tab.begin(renewed), answer(9, 1), 6, 0, 0, unix.F_RDLCK, 0)
	if lost, _ := tab.heard(lockRun, 10, 2); !lost {
		t.Fatal("the lapse was not reported")
	}
	fence, retakes, _ := tab.recovery()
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
	if fence, retakes, _ := tab.recovery(); fence != nil || retakes != nil {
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
	if _, retakes, _ := tab.recovery(); len(retakes) != 1 {
		t.Errorf("after a new run: retakes %+v, want the read range", retakes)
	}
}

// A take answered under a lock_gen older than one heard was decided before
// the lapse that dropped it: it is lost, also after a recovery.
func TestTakeAnsweredUnderAnOlderGenerationIsLost(t *testing.T) {
	id, fresh := lockID{node: 7, owner: 1}, lockID{node: 8, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	tab.opened(3, 0, 9)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	upgrade, take2, flock := tab.begin(id), tab.begin(fresh), tab.beginFlock(3)
	tab.heard(lockRun, 6, 2)
	tab.recovery()
	tab.ranged(tab.begin(id), answer(7, 2), 1, 0, 9, unix.F_RDLCK, 0)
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
	fence, _, _ := tab.recovery()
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
	tab.released(tab.releasing(1), rebound)
	if fence, _, _ := tab.recovery(); len(fence) != 1 {
		t.Errorf("after ESTALE: fence %v, want the file whose record held a write", fence)
	}
	other := lockID{node: 8, owner: 1}
	tab.opened(3, 0, 8)
	take(tab, other, 3, 3, 0, 9, unix.F_RDLCK)
	tab.failed(tab.begin(other))
	if _, retakes, _ := tab.recovery(); len(retakes) != 1 {
		t.Errorf("after a call given up in its run: retakes %+v, want the read range", retakes)
	}
	tab.opened(4, 0, 9)
	tab.flocked(tab.beginFlock(4), answer(4, 1), false, unix.F_RDLCK)
	tab.failed(tab.beginFlock(4))
	if _, retakes, _ := tab.recovery(); !slices.Equal(retakes, []lockRetake{{id: lockID{node: 9}, h: 4, flock: true}}) {
		t.Errorf("after a flock call given up in its run: retakes %+v, want the read flock", retakes)
	}
	unlocked := lockID{node: 10, owner: 1}
	tab.opened(5, 0, 10)
	tab.opened(6, 0, 11)
	take(tab, unlocked, 5, 5, 0, 9, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(6), answer(6, 1), false, unix.F_WRLCK)
	tab.lostUnlock(tab.begin(unlocked), 5, 9)
	tab.lostFlockUnlock(tab.beginFlock(6))
	fence, _, _ := tab.recovery()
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
	tab.flocked(tab.beginFlock(2), answer(2, 1), false, unix.F_RDLCK)
	release := tab.fence(fileKey{0, 7})
	if !tab.fenced(1) || !tab.fenced(2) || tab.owned(id) || tab.holding() {
		t.Errorf("after a fence: handles fenced %v and %v, record kept %v, holding %v", tab.fenced(1), tab.fenced(2), tab.owned(id), tab.holding())
	}
	if want := []fencedLock{{id: lockID{node: 7}, h: 2, flock: true}, {id: id}}; !slices.Equal(release, want) {
		t.Errorf("fence returned %+v; want %+v, whose retakes the caller releases", release, want)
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
	read := tab.begin(freshRead)
	if lost, _ := tab.ranged(tab.begin(fresh), answer(4, 2), 2, 0, 9, unix.F_WRLCK, 0); !lost {
		t.Error("the first answer under lock_gen 2 did not report the lapse")
	}
	tab.flocked(tab.beginFlock(3), answer(5, 2), false, unix.F_WRLCK)
	tab.ranged(read, answer(6, 2), 4, 0, 9, unix.F_RDLCK, 0)
	tab.flocked(tab.beginFlock(5), answer(7, 2), false, unix.F_RDLCK)
	fence, retakes, _ := tab.recovery()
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
	tab.ranged(tab.begin(id), answer(3, 2), 1, 0, 9, unix.F_UNLCK, 0)
	if fence, _, _ := tab.recovery(); !slices.Equal(fence, []fileKey{{0, 7}}) {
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
	tab.recovery()
	if !tab.fencedFile(file) || tab.fencedFile(otherShare) {
		t.Errorf("after the fence: file fenced %v, through another share %v; want true, false", tab.fencedFile(file), tab.fencedFile(otherShare))
	}
	tab.released(tab.releasing(1), answer(3, 2))
	if !tab.fencedFile(file) {
		t.Error("the file was no longer fenced with an earlier handle still open")
	}
	tab.lostRelease(tab.releasing(2))
	if tab.fencedFile(file) {
		t.Error("the file was still fenced after the Release of its last earlier handle was given up")
	}
}

// An answer to a call that was out when its file was fenced changes nothing:
// the file's locks are forgotten, and none is taken again through a fenced
// handle.
func TestLateAnswerOnAFencedFileIsNotRetaken(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(2), answer(2, 1), false, unix.F_WRLCK)
	down, conv := tab.begin(id), tab.beginFlock(2)
	tab.heard(lockRun, 3, 2)
	if fence, _, _ := tab.recovery(); len(fence) != 2 {
		t.Fatalf("fence %v, want both files", fence)
	}
	tab.ranged(down, answer(4, 1), 1, 0, 9, unix.F_RDLCK, 0)
	tab.flocked(conv, answer(5, 1), false, unix.F_RDLCK)
	if fence, retakes, _ := tab.recovery(); fence != nil || retakes != nil {
		t.Errorf("after late answers on fenced files: fence %v, retakes %+v; want nothing", fence, retakes)
	}
	if tab.owned(id) {
		t.Errorf("the fenced file's record holds %v", heldOf(tab, id))
	}
}

// A lost lock that is exclusive when recovery decides fences its file, even
// when it was shared at the loss: an upgrade answered after a lapse, and a
// write answered after an unlock that got no answer, may be locks the
// service does not hold.
func TestExclusiveWhileLostFencesTheFile(t *testing.T) {
	upgraded := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	take(tab, upgraded, 1, 1, 0, 9, unix.F_RDLCK)
	tab.flocked(tab.beginFlock(2), answer(2, 1), false, unix.F_RDLCK)
	tab.heard(lockRun, 3, 2)
	tab.ranged(tab.begin(upgraded), answer(4, 2), 1, 0, 9, unix.F_WRLCK, 0)
	tab.flocked(tab.beginFlock(2), answer(5, 2), false, unix.F_WRLCK)
	fence, retakes, _ := tab.recovery()
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	if want := []fileKey{{0, 7}, {0, 8}}; !slices.Equal(fence, want) || retakes != nil {
		t.Errorf("after upgrades answered under the new lock_gen: fence %v, retakes %+v; want %v and none", fence, retakes, want)
	}

	unlocked := lockID{node: 9, owner: 1}
	tab = lockTableFor(t)
	tab.opened(1, 0, 9)
	take(tab, unlocked, 1, 1, 0, 9, unix.F_RDLCK)
	release, write := tab.begin(unlocked), tab.begin(unlocked)
	tab.lostUnlock(release, 0, offsetMax)
	tab.ranged(write, answer(2, 1), 1, 0, 9, unix.F_WRLCK, 0)
	if fence, retakes, _ := tab.recovery(); !slices.Equal(fence, []fileKey{{0, 9}}) || retakes != nil {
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
	tab.recovery()
	if fenced := tab.opened(2, 0, 7); !fenced || !tab.fenced(2) {
		t.Errorf("an Open answered after the fence: opened reported %v, handle fenced %v; want both", fenced, tab.fenced(2))
	}
	if fenced := tab.opened(3, 2, 7); fenced || tab.fenced(3) {
		t.Errorf("an Open through another share: opened reported %v, handle fenced %v; want neither", fenced, tab.fenced(3))
	}
}

// A fence the recovery decides returns what it forgot, as fence does: here
// another owner's read and a flock taken under the new lock_gen, which the
// service holds, besides the lost write.
func TestRecoveryFenceReturnsWhatItForgot(t *testing.T) {
	lost, fresh := lockID{node: 7, owner: 1}, lockID{node: 7, owner: 2}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 7)
	tab.opened(3, 0, 7)
	take(tab, lost, 1, 1, 0, 9, unix.F_WRLCK)
	read, flock := tab.begin(fresh), tab.beginFlock(3)
	tab.heard(lockRun, 2, 2)
	tab.ranged(read, answer(3, 2), 2, 20, 29, unix.F_RDLCK, 0)
	tab.flocked(flock, answer(4, 2), false, unix.F_RDLCK)
	fence, _, release := tab.recovery()
	slices.SortFunc(release, func(a, b fencedLock) int { return cmp.Or(cmp.Compare(a.id.owner, b.id.owner), cmp.Compare(a.h, b.h)) })
	want := []fencedLock{{id: lockID{node: 7}, h: 3, flock: true}, {id: lost}, {id: fresh}}
	if !slices.Equal(fence, []fileKey{{0, 7}}) || !slices.Equal(release, want) {
		t.Errorf("fence %v, release %+v; want the file and %+v", fence, release, want)
	}
}

// An exclusive lock whose unlock got no answer may still be held: the fence
// it causes returns its owner and its flock handle to release.
func TestFenceReleasesALockWhoseUnlockGotNoAnswer(t *testing.T) {
	id := lockID{node: 7, owner: 1}
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	tab.opened(2, 0, 8)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.flocked(tab.beginFlock(2), answer(2, 1), false, unix.F_WRLCK)
	unlock, flockUnlock := tab.begin(id), tab.beginFlock(2)
	tab.lostUnlock(unlock, 0, 9)
	tab.lostFlockUnlock(flockUnlock)
	fence, _, release := tab.recovery()
	slices.SortFunc(fence, func(a, b fileKey) int { return cmp.Compare(a.node, b.node) })
	slices.SortFunc(release, func(a, b fencedLock) int { return cmp.Compare(a.h, b.h) })
	want := []fencedLock{{id: id}, {id: lockID{node: 8}, h: 2, flock: true}}
	if !slices.Equal(fence, []fileKey{{0, 7}, {0, 8}}) || !slices.Equal(release, want) {
		t.Errorf("fence %v, release %+v; want both files and %+v", fence, release, want)
	}
}
