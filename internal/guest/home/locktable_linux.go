package home

import (
	"cmp"
	"math"
	"slices"
	"sync"

	"golang.org/x/sys/unix"
)

// lockID names one POSIX lock owner's locks on one host file through one
// share, as the service keys its records: node and share are those of the
// handle's Open, not the FUSE inode, which can stand for a file replaced
// between lookup and open.
type lockID struct {
	share       uint32
	node, owner uint64
}

// lockCall is a call out that can change records or a flock. Its answer's lock_seq is
// above mark, the highest heard when it was sent, since the service decided
// it after that answer.
type lockCall struct {
	run  string
	mark uint64
	ids  []lockID
	h    uint64
}

// lockAnswer is what the service answered a lockCall, and the service run
// (ServiceKey) that answered.
type lockAnswer struct {
	run      string
	seq, gen uint64
	errno    unix.Errno
}

type stepKind uint8

const (
	// stepSet sets the ranges to typ; a take links h.
	stepSet stepKind = iota
	// stepEnd is a LockRelease: the record ends.
	stepEnd
	// stepRelease ends the record if h is linked to it.
	stepRelease
	// stepOnlyOther is a refused non-waiting flock: the service dropped the
	// open file's flock only if it was of another type than the one asked.
	stepOnlyOther
)

// lockStep is one change at key: 2*lock_seq for an answer, 2*mark+1 for a
// call whose answer was lost or never numbered, which the service ran after
// mark if at all.
type lockStep struct {
	key        uint64
	kind       stepKind
	start, end uint64
	typ        int16
	h          uint64
}

// releaseEndsRecord is the service's link rule (locks.released): a Release
// of any handle linked to a record ends it. #1938 changes the service to
// unlink the handle and end the record at its last link; then this is false.
const releaseEndsRecord = true

// lockState is what the guest believes the service holds for one record:
// its ranges and the handles linked to it, any of whose Release ends it. An
// open file's flock is the range [0, 0].
type lockState struct {
	ranges []lockRange
	links  []uint64
}

func (s lockState) apply(st lockStep) lockState {
	switch st.kind {
	case stepSet:
		s.ranges = set(s.ranges, st.start, st.end, st.typ)
		if st.typ != unix.F_UNLCK && !slices.Contains(s.links, st.h) {
			s.links = append(slices.Clone(s.links), st.h)
		}
		// The service ends a record at its last range; a lost unlock may not
		// have run, so the record may still be linked.
		if len(s.ranges) == 0 && st.key%2 == 0 {
			s = lockState{}
		}
	case stepEnd:
		s = lockState{}
	case stepRelease:
		if i := slices.Index(s.links, st.h); i >= 0 {
			s.links = slices.Delete(slices.Clone(s.links), i, i+1)
			if releaseEndsRecord || len(s.links) == 0 {
				s = lockState{}
			}
		}
	case stepOnlyOther:
		if len(s.ranges) > 0 && s.ranges[0].typ != st.typ {
			s = lockState{}
		}
	}
	return s
}

// held is base, then the steps a call still out can come before, in key
// order.
type held struct {
	base  lockState
	steps []lockStep
	out   map[*lockCall]struct{}
}

func (h *held) at(key uint64) lockState {
	s := h.base
	for _, st := range h.steps {
		if st.key >= key {
			break
		}
		s = s.apply(st)
	}
	return s
}

func (h *held) now() lockState { return h.at(math.MaxUint64) }

func (h *held) add(st lockStep) {
	i, _ := slices.BinarySearchFunc(h.steps, st.key, func(a lockStep, k uint64) int { return cmp.Compare(a.key, k) })
	h.steps = slices.Insert(h.steps, i, st)
}

// done takes c off the calls out and folds every step whose key is below
// what any call still out can answer.
func (h *held) done(c *lockCall) {
	delete(h.out, c)
	low := uint64(math.MaxUint64)
	for o := range h.out {
		low = min(low, 2*o.mark+2)
	}
	n := 0
	for ; n < len(h.steps) && h.steps[n].key < low; n++ {
		h.base = h.base.apply(h.steps[n])
	}
	if n > 0 {
		// A copy, so the folded steps' array is not kept alive.
		h.steps = slices.Clone(h.steps[n:])
	}
}

// lockDue is an unlock whose answer was lost, sent after mark.
type lockDue struct{ start, end, mark uint64 }

type lockRecord struct {
	held
	// due are unlocks answered 0 to the program whose answer was lost, sent
	// again before the owner's next call on the file until one succeeds.
	due []lockDue
}

type lockedFile struct {
	flock    held
	flockDue *lockDue
}

// lockTable is what the VM's programs believe they hold through the mount,
// kept so the guest can take it again when the service lost it.
type lockTable struct {
	mu  sync.Mutex
	run string
	gen uint64
	// seq is the highest lock_seq heard from run.
	seq     uint64
	records map[lockID]*lockRecord
	files   map[uint64]*lockedFile
}

func newLockTable() *lockTable {
	return &lockTable{records: map[lockID]*lockRecord{}, files: map[uint64]*lockedFile{}}
}

func (t *lockTable) opened(h uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.files[h] = &lockedFile{flock: held{out: map[*lockCall]struct{}{}}}
}

func (t *lockTable) call(ids []lockID, h uint64) *lockCall {
	return &lockCall{run: t.run, mark: t.seq, ids: ids, h: h}
}

// begin counts a range call or LockRelease of id from the moment it is sent;
// until it is answered, its owner may hold a lock, so its flush is forwarded.
func (t *lockTable) begin(id lockID) *lockCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.call([]lockID{id}, 0)
	r := t.records[id]
	if r == nil {
		r = &lockRecord{held: held{out: map[*lockCall]struct{}{}}}
		t.records[id] = r
	}
	r.out[c] = struct{}{}
	return c
}

// releasing counts a Release of h, sent after every call through h was
// answered, on each record h may be linked to.
func (t *lockTable) releasing(h uint64) *lockCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.call(nil, h)
	for id, r := range t.records {
		if slices.Contains(r.base.links, h) || slices.ContainsFunc(r.steps, func(st lockStep) bool { return st.h == h }) {
			c.ids = append(c.ids, id)
			r.out[c] = struct{}{}
		}
	}
	return c
}

func (t *lockTable) beginFlock(h uint64) *lockCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.call(nil, h)
	t.files[h].flock.out[c] = struct{}{}
	return c
}

// heard notes the lock_seq and lock_gen of an answer that changes no lock,
// LockRenew's, or Getlk's with lock_seq 0, and reports whether the service
// lost locks since, or that the answer is not from the current run.
func (t *lockTable) heard(run string, seq, gen uint64) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observe(run, seq, gen)
}

// observe: lock_gen counts from 1 in each run, so any generation above 1 is
// a lapse unless one before it was heard.
func (t *lockTable) observe(run string, seq, gen uint64) (lost, stale bool) {
	if run == "" || run != t.run {
		return false, true
	}
	lost = gen > max(t.gen, 1)
	t.gen = max(t.gen, gen)
	t.seq = max(t.seq, seq)
	return lost, false
}

// newRun makes run the current run of the service, which the caller learns
// in the order it connected to the runs: the table cannot order run ids. A
// new run holds none of the VM's locks and counts lock_seq and lock_gen from
// the start, and answers from any other run are stale. It reports whether
// the table held anything, which the new run lost.
func (t *lockTable) newRun(run string) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if run == t.run {
		return false
	}
	lost = t.run != "" && t.holds()
	t.run, t.gen, t.seq = run, 0, 0
	for id, r := range t.records {
		clear(r.out)
		r.done(nil)
		t.settle(id, r)
	}
	for _, f := range t.files {
		clear(f.flock.out)
		f.flock.done(nil)
	}
	return lost
}

// answered notes a's run, number and generation; stale means a is not from
// the current run or c was sent to another, so c is to be sent again, and
// a changes nothing. A stale answer is told apart before its generation is
// heard, so it cannot take the current run's lapse from a later answer.
func (t *lockTable) answered(c *lockCall, a lockAnswer) (lost, stale bool) {
	if c.run != a.run {
		return false, true
	}
	return t.observe(a.run, a.seq, a.gen)
}

// ranged ends a range call of c's owner through h with its answer, except
// EINPROGRESS to a wait: an earlier attempt still runs, and the caller
// repeats the operation under c.
func (t *lockTable) ranged(c *lockCall, a lockAnswer, h, start, end uint64, typ int16) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost, stale = t.answered(c, a)
	if !stale && a.errno == unix.EINPROGRESS {
		return lost, stale
	}
	id := c.ids[0]
	r := t.records[id]
	if r == nil {
		return lost, stale
	}
	if !stale && a.seq != 0 && a.errno == 0 {
		r.add(lockStep{key: 2 * a.seq, start: start, end: end, typ: typ, h: h})
		if typ == unix.F_UNLCK {
			r.due = slices.DeleteFunc(r.due, func(d lockDue) bool { return d.start == start && d.end == end })
		}
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
}

// lostUnlock ends an unlock call whose answer was lost: the program was
// told 0, so the bytes are no longer believed held. A LockRelease whose
// answer was lost is the unlock of [0, offsetMax].
func (t *lockTable) lostUnlock(c *lockCall, start, end uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := c.ids[0]
	r := t.records[id]
	if r == nil {
		return
	}
	if c.run == t.run {
		r.add(lockStep{key: 2*c.mark + 1, start: start, end: end, typ: unix.F_UNLCK})
		r.due = append(r.due, lockDue{start, end, c.mark})
	}
	r.done(c)
	t.settle(id, r)
}

// dueUnlocks returns the unlocks of id to send before its next call.
func (t *lockTable) dueUnlocks(id lockID) []lockRange {
	t.mu.Lock()
	defer t.mu.Unlock()
	var u []lockRange
	if r := t.records[id]; r != nil {
		for _, d := range r.due {
			u = append(u, lockRange{d.start, d.end, unix.F_UNLCK})
		}
	}
	return u
}

// ownerReleased ends a LockRelease of c's owner: the owner closed a
// descriptor of the file, which ends all its locks there.
func (t *lockTable) ownerReleased(c *lockCall, a lockAnswer) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost, stale = t.answered(c, a)
	id := c.ids[0]
	r := t.records[id]
	if r == nil {
		return lost, stale
	}
	if !stale && a.seq != 0 && a.errno == 0 {
		r.ended(lockStep{key: 2 * a.seq, kind: stepEnd})
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
}

// released ends c, the Release of c.h; the file is forgotten once the
// Release ran. Only an answer of 0 with a number
// releases; EBUSY, a refusal at the kept bound, changes nothing and the
// caller sends the Release again. ESTALE means the service holds the id for
// another file: an Open of another client rebound it, which ended the
// records as a Release does, at a point no number gives. The table
// places the program's close just after the call's mark and reports
// a loss: the service may lack a range taken through another handle after
// that mark, which a retake of what is believed takes again, or still hold
// one the table ended, until it ends that record.
func (t *lockTable) released(c *lockCall, a lockAnswer) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost, stale = t.answered(c, a)
	key := uint64(0)
	switch {
	case stale:
	case a.errno == unix.ESTALE:
		key, lost = 2*c.mark+1, true
	case a.errno == 0 && a.seq != 0:
		key = 2 * a.seq
	}
	for _, id := range c.ids {
		r := t.records[id]
		if r == nil {
			continue
		}
		if key != 0 {
			r.ended(lockStep{key: key, kind: stepRelease, h: c.h})
		}
		r.done(c)
		t.settle(id, r)
	}
	if key != 0 {
		delete(t.files, c.h)
	}
	return lost, stale
}

// lostRelease ends c, a Release whose answer was lost and that the caller
// gave up: the program closed the file, so what the Release ends is no
// longer believed held, though the service may still hold it. If it ran, it
// ran at a point no number gives and is not sent again, as for ESTALE, so
// it reports a loss in its run.
func (t *lockTable) lostRelease(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range c.ids {
		if r := t.records[id]; r != nil {
			if c.run == t.run {
				r.ended(lockStep{key: 2*c.mark + 1, kind: stepRelease, h: c.h})
				lost = true
			}
			r.done(c)
			t.settle(id, r)
		}
	}
	delete(t.files, c.h)
	return lost
}

// ended adds a step that may end r; if apply says it does, it also ends the
// unlocks due that were sent before it.
func (r *lockRecord) ended(st lockStep) {
	if b := r.at(st.key); st.kind == stepEnd || len(b.links) > 0 && len(b.apply(st).links) == 0 {
		r.due = slices.DeleteFunc(r.due, func(d lockDue) bool { return 2*d.mark+1 < st.key })
	}
	r.add(st)
}

// failed ends c, which got no answer (EIO: the call's time limit, or a
// repeat refused as lost) and whose error the program got: what the program
// believes is what it held before c, and so is the table. Within the same
// run the service may have run c, so the table reports a loss: a retake of
// what is believed takes again what c may have unlocked or downgraded, and
// downgrades what it may have upgraded; a range c may have taken stays on
// the service until it ends that record. A new run holds nothing and was
// reported. It is for calls whose error the program receives: Lock calls. A
// given-up LockRelease or Release is not ended with it.
func (t *lockTable) failed(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range c.ids {
		if r := t.records[id]; r != nil {
			r.done(c)
			t.settle(id, r)
			lost = c.run == t.run
		}
	}
	if f := t.files[c.h]; f != nil {
		if _, out := f.flock.out[c]; out {
			f.flock.done(c)
			lost = c.run == t.run
		}
	}
	return lost
}

// settle forgets r once it holds nothing, owes nothing and nothing of it is
// out.
func (t *lockTable) settle(id lockID, r *lockRecord) {
	if len(r.out) == 0 && len(r.base.ranges) == 0 && len(r.due) == 0 {
		delete(t.records, id)
	}
}

// flocked ends a flock call through c.h with its answer (#1858's rules),
// except EINPROGRESS to a wait, as ranged.
func (t *lockTable) flocked(c *lockCall, a lockAnswer, wait bool, typ int16) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost, stale = t.answered(c, a)
	if !stale && a.errno == unix.EINPROGRESS {
		return lost, stale
	}
	f := t.files[c.h]
	switch {
	case stale || a.seq == 0:
	case a.errno == 0:
		f.flock.add(lockStep{key: 2 * a.seq, typ: typ, h: c.h})
		if f.flockDue != nil && c.mark >= f.flockDue.mark {
			f.flockDue = nil
		}
	case !wait:
		f.flock.add(lockStep{key: 2 * a.seq, kind: stepOnlyOther, typ: typ})
	}
	f.flock.done(c)
	return lost, stale
}

// lostFlockUnlock ends a flock unlock whose answer was lost.
func (t *lockTable) lostFlockUnlock(c *lockCall) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.files[c.h]
	if c.run == t.run {
		f.flock.add(lockStep{key: 2*c.mark + 1, typ: unix.F_UNLCK})
		f.flockDue = &lockDue{mark: c.mark}
	}
	f.flock.done(c)
}

// dueFlockUnlock reports whether h's flock unlock is to be sent again before
// its next flock call.
func (t *lockTable) dueFlockUnlock(h uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.files[h].flockDue != nil
}

// holds reports whether the VM holds, waits for or owes a lock. t.mu is
// held.
func (t *lockTable) holds() bool {
	if len(t.records) > 0 {
		return true
	}
	for _, f := range t.files {
		if len(f.flock.out) > 0 || len(f.flock.now().ranges) > 0 || f.flockDue != nil {
			return true
		}
	}
	return false
}

// holding reports whether the guest renews its lease and stamps its calls.
func (t *lockTable) holding() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.holds()
}

func (t *lockTable) owned(id lockID) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.records[id] != nil
}
