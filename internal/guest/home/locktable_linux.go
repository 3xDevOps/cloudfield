package home

import (
	"cmp"
	"context"
	"errors"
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

// lockCall is a call out that can change records or a flock. Its answer's
// lock_seq is above mark, the highest heard when it was sent, since the
// service decided it after that answer.
type lockCall struct {
	run  string
	mark uint64
	ids  []lockID
	h    uint64
	// fenced: c was out when its file was fenced, so its answer changes
	// nothing the table holds.
	fenced bool
	// closing: c is the Release of h, out on h's flock so that a recovery
	// waits for it, without holding a lock.
	closing bool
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
	// stepSet sets the ranges to typ; a take links h and records pid.
	stepSet stepKind = iota
	// stepEnd is a LockRelease: the record ends.
	stepEnd
	// stepRelease unlinks h, ending the record at its last link.
	stepRelease
	// stepOnlyOther is a refused non-waiting flock: the service dropped the
	// open file's flock only if it was of another type than the one asked.
	stepOnlyOther
)

// lockStep is one change, at key 2*lock_seq.
type lockStep struct {
	key        uint64
	kind       stepKind
	start, end uint64
	typ        int16
	h          uint64
	pid        uint32
}

// lockState is what the guest believes the service holds for one record:
// its ranges and the handles linked to it; the Release of its last link ends
// it, as locks.released does. An open file's flock is the range [0, 0]. excl
// says it held a write range or an exclusive flock at some time since it
// began.
type lockState struct {
	ranges []lockRange
	links  []uint64
	pid    uint32
	excl   bool
}

func (s lockState) apply(st lockStep) lockState {
	switch st.kind {
	case stepSet:
		s.ranges = set(s.ranges, st.start, st.end, st.typ)
		s.excl = s.excl || st.typ == unix.F_WRLCK
		if st.typ != unix.F_UNLCK {
			s.pid = st.pid
			if !slices.Contains(s.links, st.h) {
				s.links = append(slices.Clone(s.links), st.h)
			}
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
			if len(s.links) == 0 {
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
	// lost: the service may no longer hold it (a lapse, a new run, a take
	// answered under an older lock_gen, a Release answered ESTALE, a call
	// without an answer); lostExcl: it was ever exclusive then.
	lost, lostExcl bool
}

func (h *held) now() lockState {
	s := h.base
	for _, st := range h.steps {
		s = s.apply(st)
	}
	return s
}

// markLost notes that the service may no longer hold h, and whether h was
// ever exclusive at that moment: what a later answer adds does not decide.
func (h *held) markLost() {
	h.lost, h.lostExcl = true, h.lostExcl || h.now().excl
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

// lockRecord is one owner's locks on one file. pending: a close's
// LockRelease of the owner was refused ENOLCK and is not answered yet: the
// service still holds what the owner held at the close, which nobody
// believes held any more; the owner's later calls on the file wait, and
// the release is sent again (#1938 condition 3). resender: a goroutine
// sends it.
type lockRecord struct {
	held
	pending, resender bool
}

type lockedFile struct {
	fileKey
	flock  held
	fenced bool
}

// fileKey is a file as the service keys its records: the share and host
// node of a handle's Open.
type fileKey struct {
	share uint32
	node  uint64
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
	// files has an entry from opened until the handle's Release ran or was
	// given up; every flock call goes through such a handle, since a Release
	// is sent after every call through it was answered. An answer to a flock
	// call whose entry is gone ends it and changes nothing.
	files map[uint64]*lockedFile
	// recovering: a loss was reported and recovered has not ended the
	// recovery; program calls wait to begin.
	recovering bool
	// wake is closed when a call ends, a loss is reported or a recovery
	// ends, for waiters to look again.
	wake chan struct{}
}

func newLockTable() *lockTable {
	return &lockTable{records: map[lockID]*lockRecord{}, files: map[uint64]*lockedFile{}}
}

// opened registers a handle the service's Open or Create bound, never one
// reopened after EBADFD, which keeps its entry. fenced: its file was fenced
// while the Open was out, so the handle is fenced too.
func (t *lockTable) opened(h uint64, share uint32, node uint64) (fenced bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	file := fileKey{share, node}
	fenced = t.fencedLocked(file)
	t.files[h] = &lockedFile{
		fileKey: file,
		flock:   held{out: map[*lockCall]struct{}{}},
		fenced:  fenced,
	}
	return fenced
}

func (t *lockTable) call(ids []lockID, h uint64) *lockCall {
	return &lockCall{run: t.run, mark: t.seq, ids: ids, h: h}
}

// errFenced refuses a program's lock call through a fenced handle: the
// program gets EIO and nothing is sent.
var errFenced = errors.New("the handle's file was fenced")

// begin counts a program's range call of id through h from the moment it
// is sent; until it is answered, its owner may hold a lock, so its flush is
// forwarded. Like releasing, releasingOwner and beginFlock, it waits while a
// recovery runs, for a non-waiting lock too. After that wait, it refuses a
// fenced h with errFenced, so no call begins through a handle a recovery
// fenced while the call waited. It also waits while a close's release of
// id is pending.
func (t *lockTable) begin(ctx context.Context, id lockID, h uint64) (*lockCall, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.admitThrough(ctx, h, func() bool { r := t.records[id]; return r == nil || !r.pending }); err != nil {
		return nil, err
	}
	return t.beginRecord(id), nil
}

// releasingOwner counts a LockRelease of id, as begin a range call. It is
// sent through a fenced handle too: what the service still holds of the
// owner on the file ends with it.
func (t *lockTable) releasingOwner(ctx context.Context, id lockID) (*lockCall, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.admit(ctx); err != nil {
		return nil, err
	}
	return t.beginRecord(id), nil
}

func (t *lockTable) beginRecord(id lockID) *lockCall {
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
// answered, on each record h may be linked to and on h's flock, so a
// recovery waits for it. A Release of a fenced handle is never refused: it
// ends what the service holds through the handle.
func (t *lockTable) releasing(ctx context.Context, h uint64) (*lockCall, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.admit(ctx); err != nil {
		return nil, err
	}
	c := t.call(nil, h)
	c.closing = true
	for id, r := range t.records {
		if slices.Contains(r.base.links, h) || slices.ContainsFunc(r.steps, func(st lockStep) bool { return st.h == h }) {
			c.ids = append(c.ids, id)
			r.out[c] = struct{}{}
		}
	}
	if f := t.files[h]; f != nil {
		f.flock.out[c] = struct{}{}
	}
	return c, nil
}

// beginFlock counts a program's flock call through h, refusing a fenced h
// as begin does.
func (t *lockTable) beginFlock(ctx context.Context, h uint64) (*lockCall, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.admitThrough(ctx, h, func() bool { return true }); err != nil {
		return nil, err
	}
	return t.beginFileFlock(h), nil
}

// beginFileFlock counts c on h's flock; with h's entry gone, c's answer
// changes nothing (flocked).
func (t *lockTable) beginFileFlock(h uint64) *lockCall {
	c := t.call(nil, h)
	if f := t.files[h]; f != nil {
		f.flock.out[c] = struct{}{}
	}
	return c
}

// exclusive reports whether the program believes id's owner holds a write
// lock on a byte of start to end; flockExclusive, whether h's open file
// holds an exclusive flock.
func (t *lockTable) exclusive(id lockID, start, end uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.records[id]
	return r != nil && slices.ContainsFunc(r.now().ranges, func(g lockRange) bool {
		return g.typ == unix.F_WRLCK && g.start <= end && start <= g.end
	})
}

func (t *lockTable) flockExclusive(h uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.files[h]
	return f != nil && slices.ContainsFunc(f.flock.now().ranges, func(g lockRange) bool { return g.typ == unix.F_WRLCK })
}

// heard notes the lock_seq and lock_gen of an answer that changes no lock,
// LockRenew's, or Getlk's with lock_seq 0, and reports whether the service
// lost locks since, or that the answer is not from the current run.
func (t *lockTable) heard(run string, seq, gen uint64) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	return t.observe(run, seq, gen)
}

// observe: lock_gen counts from 1 in each run, so any generation above 1 is
// a lapse unless one before it was heard.
func (t *lockTable) observe(run string, seq, gen uint64) (lost, stale bool) {
	if run == "" || run != t.run {
		return false, true
	}
	lost = gen > max(t.gen, 1)
	if lost {
		t.lose()
	}
	t.gen = max(t.gen, gen)
	t.seq = max(t.seq, seq)
	return lost, false
}

// newRun makes run the current run of the service, which the caller learns
// in the order it connected to the runs: the table cannot order run ids. A
// new run holds none of the VM's locks and counts lock_seq and lock_gen from
// the start, and answers from any other run are stale; a pending release
// has nothing left to end. It reports whether the table held anything,
// which the new run lost.
func (t *lockTable) newRun(run string) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	if run == t.run {
		return false
	}
	lost = t.run != "" && t.holds()
	t.lose()
	t.run, t.gen, t.seq = run, 0, 0
	for id, r := range t.records {
		clear(r.out)
		if r.pending {
			r.held, r.pending = held{out: r.out}, false
		}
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
// repeats the operation under c. A take answered under a lock_gen older
// than one heard was decided before a lapse that dropped it: it is lost.
func (t *lockTable) ranged(c *lockCall, a lockAnswer, h, start, end uint64, typ int16, pid uint32) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	lost, stale = t.answered(c, a)
	if !stale && a.errno == unix.EINPROGRESS {
		return lost, stale
	}
	id := c.ids[0]
	r := t.records[id]
	if r == nil {
		return lost, stale
	}
	if !stale && a.seq != 0 && a.errno == 0 && !c.fenced {
		r.add(lockStep{key: 2 * a.seq, start: start, end: end, typ: typ, h: h, pid: pid})
		if typ != unix.F_UNLCK && a.gen < t.gen {
			r.markLost()
			lost = true
		}
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
}

// ownerReleased ends a LockRelease of c's owner: the owner closed a
// descriptor of the file, which ends all its locks there. ENOLCK, a
// refusal that changed nothing, makes the release pending; so does EBADFD
// to a release sent again, whose handle's Release ran first. Any other
// answer ends a pending release.
func (t *lockTable) ownerReleased(c *lockCall, a lockAnswer) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	lost, stale = t.answered(c, a)
	id := c.ids[0]
	r := t.records[id]
	if r == nil {
		return lost, stale
	}
	switch {
	case stale:
	case a.errno == unix.ENOLCK || a.errno == unix.EBADFD && r.pending:
		r.pending = true
	default:
		r.pending = false
		if a.seq != 0 && a.errno == 0 {
			r.add(lockStep{key: 2 * a.seq, kind: stepEnd})
		}
	}
	r.done(c)
	t.settle(id, r)
	return lost, stale
}

// quiet waits until no call of id is out while its release is pending, so
// that a grant the program got before close(2) returned ends with the
// release. It reports whether the caller is to send the release again.
func (t *lockTable) quiet(ctx context.Context, id lockID) (resend bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err = t.wait(ctx, func() bool { r := t.records[id]; return r == nil || !r.pending || len(r.out) == 0 }); err != nil {
		return false, err
	}
	r := t.records[id]
	if r == nil || !r.pending || r.resender {
		return false, nil
	}
	r.resender = true
	return true, nil
}

// resending begins id's pending release again, once no recovery runs and
// no call of id is out, through the lowest handle linked to its record,
// which is open, as a Release unlinks its handle. c is nil once it is not
// pending: answered, or with no handle linked, as the last one's Release
// ended the record, which settle then forgets: with no recovery running it
// is not lost.
func (t *lockTable) resending(ctx context.Context, id lockID) (c *lockCall, h uint64, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err = t.wait(ctx, func() bool { r := t.records[id]; return !t.recovering && (r == nil || len(r.out) == 0) }); err != nil {
		return nil, 0, err
	}
	r := t.records[id]
	if r == nil {
		return nil, 0, nil
	}
	if links := r.now().links; r.pending && len(links) > 0 {
		return t.beginRecord(id), slices.Min(links), nil
	}
	r.resender = false
	t.settle(id, r)
	t.ended(false)
	return nil, 0, nil
}

// released ends c, the Release of c.h; the file is forgotten once the
// Release ran. Only an answer of 0 with a number releases; EBUSY, a refusal
// at the kept bound, changes nothing and the caller sends the Release again.
// ESTALE means the service holds the id for another file: an Open of
// another client rebound it, which ended the records as a Release does, at
// a point no number gives. The table places the program's close just after
// the call's mark and reports a loss: the service may lack a range taken
// through another handle after that mark, which a retake of what is
// believed takes again, or still hold one the table ended, until it ends
// that record. EBADFD, the service holding no such id, is placed the same.
func (t *lockTable) released(c *lockCall, a lockAnswer) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	lost, stale = t.answered(c, a)
	key := uint64(0)
	switch {
	case stale:
	case a.errno == unix.ESTALE || a.errno == unix.EBADFD:
		key, lost = 2*c.mark+1, true
		for _, id := range c.ids {
			if r := t.records[id]; r != nil {
				r.markLost()
			}
		}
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
	if f := t.files[c.h]; f != nil {
		f.flock.done(c)
	}
	if key != 0 {
		delete(t.files, c.h)
	}
	return lost, stale
}

// lostUnlock, lostFlockUnlock and lostRelease end c, a call that will get
// no answer, whose program was told it ran: the unlock of start to end (a
// LockRelease is that of 0 to offsetMax), the flock unlock of c.h, or the
// Release of c.h. A lock call gets no answer when the service refuses its
// repeat as lost, when the transport gives it up, or when the run changes;
// the caller ends each such call before it calls newRun. What the program
// gave up leaves what the table holds, placed just after c's mark: the
// service ran it after that, if at all, possibly after answers numbered
// later, so each reports a loss. lostOwnerRelease is lostUnlock of a
// LockRelease, which also ends a release pending: a range unlock begun
// before the release was refused can end after.
func (t *lockTable) lostUnlock(c *lockCall, start, end uint64) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	return t.gaveUp(c, lockStep{key: 2*c.mark + 1, start: start, end: end, typ: unix.F_UNLCK})
}

func (t *lockTable) lostOwnerRelease(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	if r := t.records[c.ids[0]]; r != nil {
		r.pending = false
	}
	return t.gaveUp(c, lockStep{key: 2*c.mark + 1, end: offsetMax, typ: unix.F_UNLCK})
}

func (t *lockTable) lostFlockUnlock(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	f := t.files[c.h]
	if f == nil {
		return false
	}
	f.flock.markLost()
	f.flock.add(lockStep{key: 2*c.mark + 1, typ: unix.F_UNLCK})
	f.flock.done(c)
	return true
}

func (t *lockTable) lostRelease(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	delete(t.files, c.h)
	return t.gaveUp(c, lockStep{key: 2*c.mark + 1, kind: stepRelease, h: c.h})
}

// gaveUp adds st to the records of c and ends c. t.mu is held.
func (t *lockTable) gaveUp(c *lockCall, st lockStep) (lost bool) {
	for _, id := range c.ids {
		if r := t.records[id]; r != nil {
			r.markLost()
			r.add(st)
			r.done(c)
			t.settle(id, r)
			lost = true
		}
	}
	return lost
}

// failed ends c, a Lock call that will get no answer, as lostUnlock ends
// one, but whose error the program got: what the program believes is what
// it held before c, and so is the table. The service may have run c, so
// its records and flock are lost, and the table reports it. A LockRelease
// or Release given up is ended by lostUnlock or lostRelease.
func (t *lockTable) failed(c *lockCall) (lost bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	for _, id := range c.ids {
		if r := t.records[id]; r != nil {
			r.done(c)
			if c.run == t.run {
				r.markLost()
			}
			lost = c.run == t.run
			t.settle(id, r)
		}
	}
	if f := t.files[c.h]; f != nil {
		if _, out := f.flock.out[c]; out {
			f.flock.done(c)
			if c.run == t.run {
				f.flock.markLost()
			}
			lost = c.run == t.run
		}
	}
	return lost
}

// settle forgets r once it holds nothing and nothing of it is out.
func (t *lockTable) settle(id lockID, r *lockRecord) {
	if len(r.out) == 0 && len(r.base.ranges) == 0 && (!r.lost || !r.lostExcl) {
		delete(t.records, id)
	}
}

// flocked ends a flock call through c.h with its answer (#1858's rules),
// except EINPROGRESS to a wait, and a take lost to a lapse, as ranged.
func (t *lockTable) flocked(c *lockCall, a lockAnswer, wait bool, typ int16) (lost, stale bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() { t.ended(lost) }()
	lost, stale = t.answered(c, a)
	if !stale && a.errno == unix.EINPROGRESS {
		return lost, stale
	}
	f := t.files[c.h]
	if f == nil {
		return lost, stale
	}
	switch {
	case stale || a.seq == 0 || c.fenced:
	case a.errno == 0:
		f.flock.add(lockStep{key: 2 * a.seq, typ: typ, h: c.h})
		if typ != unix.F_UNLCK && a.gen < t.gen {
			f.flock.markLost()
			lost = true
		}
	case !wait:
		f.flock.add(lockStep{key: 2 * a.seq, kind: stepOnlyOther, typ: typ})
	}
	f.flock.done(c)
	return lost, stale
}

// holds reports whether the VM holds or waits for a lock. t.mu is held.
func (t *lockTable) holds() bool {
	if len(t.records) > 0 {
		return true
	}
	for _, f := range t.files {
		if f.flock.calling() || len(f.flock.now().ranges) > 0 {
			return true
		}
	}
	return false
}

// calling reports whether a call other than a Release is out on h.
func (h *held) calling() bool {
	for c := range h.out {
		if !c.closing {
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

// lose marks every record and flock that holds something lost: the service
// holds none of them. A take still out is lost by its answer's older
// lock_gen, or was decided after the lapse. t.mu is held.
func (t *lockTable) lose() {
	for _, r := range t.records {
		if len(r.now().ranges) > 0 {
			r.markLost()
		}
	}
	for _, f := range t.files {
		if len(f.flock.now().ranges) > 0 {
			f.flock.markLost()
		}
	}
}

// lockRetake is one non-waiting shared Lock, through h, that takes a
// believed lock again.
type lockRetake struct {
	id         lockID
	h          uint64
	flock      bool
	start, end uint64
	pid        uint32
	// c is the retake's call, begun by recover.
	c *lockCall
}

// fences reports whether a lost h fences its file: it was exclusive when it
// was lost, or is now; an exclusive lock answered while it was lost may be
// one the service no longer holds.
func (h *held) fences() bool {
	return h.lost && (h.lostExcl || h.now().excl)
}

// decide decides what each lost record and flock becomes. A file one of
// them fences is fenced, since another session may have taken the lock and
// changed the file meanwhile; its records and flocks are forgotten and it
// is listed for the caller to log. Each other lost lock was shared since it
// began and is listed to take again: its ranges through the record's first
// linked handle and one through each other, so the service links each
// again. Each linked handle is open and took a read, since a Release of a
// linked handle unlinks it and fencing forgets the record. A record whose
// release is pending is neither: its owner closed the file, and the release
// is still sent. t.mu is held.
func (t *lockTable) decide() (fence []fileKey, retakes []lockRetake) {
	for id, r := range t.records {
		if file := (fileKey{id.share, id.node}); r.fences() && !r.pending && !slices.Contains(fence, file) {
			fence = append(fence, file)
		}
	}
	for _, f := range t.files {
		if f.flock.fences() && !slices.Contains(fence, f.fileKey) {
			fence = append(fence, f.fileKey)
		}
	}
	for _, file := range fence {
		t.fenceFile(file)
	}
	for id, r := range t.records {
		if !r.lost {
			continue
		}
		r.lost = false
		s := r.now()
		if r.pending {
			s.links = nil
		}
		ranges := s.ranges
		for i, h := range s.links {
			if i > 0 {
				ranges = ranges[:min(1, len(ranges))]
			}
			for _, g := range ranges {
				retakes = append(retakes, lockRetake{id: id, h: h, start: g.start, end: g.end, pid: s.pid})
			}
		}
		t.settle(id, r)
	}
	for h, f := range t.files {
		if !f.flock.lost {
			continue
		}
		f.flock.lost = false
		if len(f.flock.now().ranges) > 0 {
			retakes = append(retakes, lockRetake{id: lockID{share: f.share, node: f.node}, h: h, flock: true})
		}
	}
	return fence, retakes
}

// fence fails every handle of the file open now, after a retake of its lock
// was refused, and forgets the file's records and flocks: its programs lost
// them. Nothing is released: what the service still holds for this VM on
// the file (another owner's read lock when there was no lapse, a lock taken
// under the new lock_gen, what a retake took, a lock left by an unlock that
// got no answer) stays held until the program closes its handles of the
// file, or until the lease lapses because the VM made no lock call and held
// or waited for no lock for about 30 seconds; other sessions wait for the
// file until then.
func (t *lockTable) fence(file fileKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fenceFile(file)
}

// fenceFile is fence with t.mu held. Calls still out on the file are
// marked, so their answers change nothing.
func (t *lockTable) fenceFile(file fileKey) {
	for _, f := range t.files {
		if f.fileKey == file {
			f.fenced = true
			fenceCalls(f.flock.out)
			f.flock = held{out: f.flock.out}
		}
	}
	for id, r := range t.records {
		if (fileKey{id.share, id.node}) == file {
			fenceCalls(r.out)
			r.held = held{out: r.out}
			t.settle(id, r)
		}
	}
}

func fenceCalls(out map[*lockCall]struct{}) {
	for c := range out {
		c.fenced = true
	}
}

func (t *lockTable) fenced(h uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := t.files[h]
	return f != nil && f.fenced
}

// fencedFile reports whether a handle of file that was open when the file
// was fenced, or whose Open was out then, is still open: until the last
// such handle's Release, new opens of the file and path calls naming it
// fail too.
func (t *lockTable) fencedFile(file fileKey) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.fencedLocked(file)
}

func (t *lockTable) fencedLocked(file fileKey) bool {
	for _, f := range t.files {
		if f.fenced && f.fileKey == file {
			return true
		}
	}
	return false
}

// recover runs a recovery. While recovery runs, the program's own lock
// calls wait; recovery's own retakes and the renew call go out. recover
// holds program calls, as a reported loss already does, waits until no call
// is out, decides (decide) and begins each retake's call. The caller sends
// the retakes, ends each, fences (fence) the file of each refused, and
// calls recovered. If ctx ends first, the recovery stays and program calls
// keep waiting until recover is called again.
func (t *lockTable) recover(ctx context.Context) (fence []fileKey, retakes []lockRetake, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recovering = true
	if err := t.wait(ctx, func() bool { return !t.out() }); err != nil {
		return nil, nil, err
	}
	fence, retakes = t.decide()
	for i, rt := range retakes {
		if rt.flock {
			retakes[i].c = t.beginFileFlock(rt.h)
		} else {
			retakes[i].c = t.beginRecord(rt.id)
		}
	}
	return fence, retakes, nil
}

// recovered ends the recovery, and the program calls waiting begin, once no
// retake is out and nothing is lost. A loss reported during the recovery,
// by a retake's answer too, leaves it running: the caller recovers again.
func (t *lockTable) recovered() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out() {
		return false
	}
	for _, r := range t.records {
		if r.lost {
			return false
		}
	}
	for _, f := range t.files {
		if f.flock.lost {
			return false
		}
	}
	t.recovering = false
	t.ended(false)
	return true
}

// admit waits until no recovery runs. t.mu is held.
func (t *lockTable) admit(ctx context.Context) error {
	return t.wait(ctx, func() bool { return !t.recovering })
}

// admitThrough admits a program's lock call through h once ready holds.
// t.mu is held.
func (t *lockTable) admitThrough(ctx context.Context, h uint64, ready func() bool) error {
	if err := t.wait(ctx, func() bool { return !t.recovering && ready() }); err != nil {
		return err
	}
	if f := t.files[h]; f != nil && f.fenced {
		return errFenced
	}
	return nil
}

// wait releases t.mu until ready holds or ctx ends. t.mu is held.
func (t *lockTable) wait(ctx context.Context, ready func() bool) error {
	for !ready() {
		if t.wake == nil {
			t.wake = make(chan struct{})
		}
		wake := t.wake
		t.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			t.mu.Lock()
			return ctx.Err()
		}
		t.mu.Lock()
	}
	return nil
}

// ended wakes the waiters after a call ended or a loss was reported; a loss
// begins a recovery. t.mu is held.
func (t *lockTable) ended(lost bool) {
	t.recovering = t.recovering || lost
	if t.wake != nil {
		close(t.wake)
		t.wake = nil
	}
}

// out reports whether a call is out. t.mu is held.
func (t *lockTable) out() bool {
	for _, r := range t.records {
		if len(r.out) > 0 {
			return true
		}
	}
	for _, f := range t.files {
		if len(f.flock.out) > 0 {
			return true
		}
	}
	return false
}
