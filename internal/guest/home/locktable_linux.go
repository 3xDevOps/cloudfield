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

// lockCall is a call out that can change records. Its answer's lock_seq is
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
)

// lockStep is one change, at key 2*lock_seq.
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
// its ranges and the handles linked to it, any of whose Release ends it.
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
		// The service ends a record at its last range.
		if len(s.ranges) == 0 {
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

func (h *held) now() lockState {
	s := h.base
	for _, st := range h.steps {
		s = s.apply(st)
	}
	return s
}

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

type lockRecord struct {
	held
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
}

func newLockTable() *lockTable {
	return &lockTable{records: map[lockID]*lockRecord{}}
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
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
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
		r.add(lockStep{key: 2 * a.seq, kind: stepEnd})
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
}

// released ends c, the Release of c.h. Only an answer of 0 with a number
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
			r.add(lockStep{key: key, kind: stepRelease, h: c.h})
		}
		r.done(c)
		t.settle(id, r)
	}
	return lost, stale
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
	return lost
}

// settle forgets r once it holds nothing and nothing of it is out.
func (t *lockTable) settle(id lockID, r *lockRecord) {
	if len(r.out) == 0 && len(r.base.ranges) == 0 {
		delete(t.records, id)
	}
}

// holds reports whether the VM holds or waits for a lock. t.mu is held.
func (t *lockTable) holds() bool {
	return len(t.records) > 0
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
