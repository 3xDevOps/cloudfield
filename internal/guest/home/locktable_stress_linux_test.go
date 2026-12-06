package home

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// TestLockTableStress drives the table through a seeded random schedule of
// opens, lock calls, unlocks, conversions, closes, refusals, calls without
// an answer, lapses, fences outside a recovery and recoveries, against a
// model of the service, and checks after every step that what the table
// believes held is held by the service, that whatever the service holds of
// the guest is held through a handle still open, so it ends at that
// handle's Release, that neither believes anything held through a handle
// after its Release ran, that no program call begins during a recovery,
// that no program lock call begins through a fenced handle and one through
// a handle not fenced is not refused as fenced, that recovered never ends
// one with its calls out, that it reports exclusive coverage exactly where
// a lock it believes held is a write lock or an exclusive flock at the
// service, and that no answer finds its handle's entry gone. Every call
// carries an operation number and done-below, and the service's kept table
// decides whether it runs: a live call always does, and an earlier attempt
// the guest gave up on, delivered late, never changes the service's lock
// state as the model sees it. A late Release runs, being exempt, and the
// model queues Release ghosts only after the Release was answered 0, when
// the handle is already released. A second source closes owners: a close's
// LockRelease the service refuses ENOLCK stays pending, the close returns
// once no call of the owner on the file is out, and the release is sent
// again through a linked handle until it is answered; the owner's id is
// used again by the program's later calls, as the kernel gives it to a new
// process. No later call of the owner may begin while the release is
// pending, the table believes nothing of the owner once it is answered, a
// pending release that ends unsent leaves nothing at the service, and no
// recovery takes it again. The service also answers lock calls EBADFD,
// changing nothing, and runs a Release it answers EBADFD.
// LOCKTABLE_STRESS_SEEDS raises the number of seeds; LOCKTABLE_STRESS_SEED
// replays one, or with LOCKTABLE_STRESS_SEEDS starts the run there.
func TestLockTableStress(t *testing.T) {
	first, seeds := stressSeeds(t)
	failed := 0
	var n stressStats
	for seed := first; seed < first+seeds; seed++ {
		if err := stressRun(seed, 300, &n); err != nil {
			t.Error(err)
			if failed++; failed == 5 {
				t.Fatal("five seeds failed")
			}
		}
	}
	t.Logf("%d seeds from %d: %+v", seeds, first, n)
}

// stressSeeds is the stress tests' seeds: 50 from 1 by default.
func stressSeeds(t *testing.T) (first, seeds uint64) {
	first, seeds = 1, 50
	if v := os.Getenv("LOCKTABLE_STRESS_SEEDS"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seeds = n
	}
	if v := os.Getenv("LOCKTABLE_STRESS_SEED"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		first = n
		if os.Getenv("LOCKTABLE_STRESS_SEEDS") == "" {
			seeds = 1
		}
	}
	return first, seeds
}

// stressStats counts what the seeds exercised.
type stressStats struct {
	Lapses, Recoveries, Retakes, Closes, Refused, NoAnswers, Compared, OutsideFences, OverHeld, Late, Coverage int

	OwnerReleases, Pending, Resends, ResendsAnswered, Held, EndedUnsent, BadFD int

	NewRuns, Reopened, ReopenedElsewhere, NotReopened, RetakesFenced, FencesDuring, FencedTakes, BusyResends, BusyGhosts, Rounds int

	Churned, FreeOut int
}

const (
	flockOnly = iota
	fcntlOnly
	bothKinds
)

const (
	callRange = iota
	callFlock
	callRelease
	callRetake
	callFlockRetake
	callOwnerRelease
)

type stressCall struct {
	kind    int
	c       *lockCall
	h       uint64
	id      lockID
	typ     int16
	ran     bool
	a       lockAnswer
	program bool
	rt      lockRetake
	// resend: a pending release sent again, through h but not its program's.
	// refuse: the service answers ENOLCK, changing nothing; badFD: EBADFD,
	// changing nothing but a Release, which it runs. orphan: a retake of a
	// recovery a new run replaced, which the driver still waits for. free: a
	// Release of a handle that held nothing when it began, which no recovery
	// waits for.
	resend, refuse, badFD, orphan, free bool
	// n is the call's operation number and below the done-below it was
	// sent with, to the service run svc.
	n, below uint64
	svc      string
}

type stressHandle struct {
	file    fileKey
	kind    int
	busy    bool
	closing bool
	// released is the run the table began the handle's last Release under.
	released string
}

// stressRecord is one owner's lock on a file at the service: its type and
// the handles it was taken through; a handle's Release unlinks it, and the
// record ends at its last link.
type stressRecord struct {
	typ   int16
	links []uint64
}

// stressService is the service as the guest sees it: the guest's locks per
// owner and per handle, another session's exclusive locks, and lock_gen.
type stressService struct {
	runID      string
	gen, seq   uint64
	posix      map[lockID]stressRecord
	flock      map[uint64]int16
	open       map[uint64]fileKey
	otherPosix map[fileKey]bool
	otherFlock map[fileKey]bool
}

func (s *stressService) answer(errno unix.Errno) lockAnswer {
	s.seq++
	return lockAnswer{run: s.runID, seq: s.seq, gen: s.gen, errno: errno}
}

func (s *stressService) posixFree(id lockID, typ int16) bool {
	file := fileKey{id.share, id.node}
	if s.otherPosix[file] {
		return false
	}
	for o, rec := range s.posix {
		if o != id && o.share == id.share && o.node == id.node && (typ == unix.F_WRLCK || rec.typ == unix.F_WRLCK) {
			return false
		}
	}
	return true
}

func (s *stressService) flockFree(h uint64, file fileKey, typ int16) bool {
	if s.otherFlock[file] {
		return false
	}
	for o, ot := range s.flock {
		if o != h && s.open[o] == file && (typ == unix.F_WRLCK || ot == unix.F_WRLCK) {
			return false
		}
	}
	return true
}

// run decides c as the service does.
func (s *stressService) run(c *stressCall, r *rand.Rand) lockAnswer {
	file, open := s.open[c.h]
	if c.badFD && c.kind != callRelease {
		return lockAnswer{run: s.runID, errno: unix.EBADFD}
	}
	switch c.kind {
	case callRange, callRetake:
		switch {
		case !open:
			return lockAnswer{run: s.runID, errno: unix.EBADFD}
		case c.typ == unix.F_UNLCK:
			delete(s.posix, c.id)
		case !s.posixFree(c.id, c.typ):
			return s.answer(unix.EAGAIN)
		default:
			rec := s.posix[c.id]
			rec.typ = c.typ
			if !slices.Contains(rec.links, c.h) {
				rec.links = append(slices.Clone(rec.links), c.h)
			}
			s.posix[c.id] = rec
		}
	case callFlock, callFlockRetake:
		switch {
		case !open:
			return lockAnswer{run: s.runID, errno: unix.EBADFD}
		case c.typ == unix.F_UNLCK:
			delete(s.flock, c.h)
		case !s.flockFree(c.h, file, c.typ):
			if held, ok := s.flock[c.h]; ok && held != c.typ {
				delete(s.flock, c.h)
			}
			return s.answer(unix.EAGAIN)
		default:
			s.flock[c.h] = c.typ
		}
	case callRelease:
		if r.IntN(3) == 0 {
			return lockAnswer{run: s.runID, gen: s.gen, errno: unix.EBUSY}
		}
		delete(s.flock, c.h)
		for id, rec := range s.posix {
			if i := slices.Index(rec.links, c.h); i >= 0 {
				rec.links = slices.Delete(slices.Clone(rec.links), i, i+1)
				s.posix[id] = rec
				if len(rec.links) == 0 {
					delete(s.posix, id)
				}
			}
		}
		delete(s.open, c.h)
		if c.badFD {
			return lockAnswer{run: s.runID, gen: s.gen, errno: unix.EBADFD}
		}
	case callOwnerRelease:
		switch {
		case c.refuse:
			return lockAnswer{run: s.runID, errno: unix.ENOLCK}
		case !open:
			return lockAnswer{run: s.runID, errno: unix.EBADFD}
		}
		delete(s.posix, c.id)
	}
	return s.answer(0)
}

type stress struct {
	r          *rand.Rand
	tab        *lockTable
	s          *stressService
	handles    map[uint64]*stressHandle
	closed     []uint64
	calls      []*stressCall
	next       uint64
	recovering bool
	recovery   int
	n          *stressStats
	// k decides whether a call runs at the service. ops numbers the calls,
	// and ghosts are earlier attempts of calls the guest no longer waits
	// on, which g, a source of its own, delivers late, so the schedule of
	// the other steps is that of a seed before ghosts.
	k      *kept
	ops    uint64
	ghosts []stressCall
	g      *rand.Rand
	// o, a source of its own, closes owners and sends pending releases
	// again. pending holds each owner whose close's LockRelease was refused
	// and not answered, flushing each handle whose close waits for its
	// owner's calls out, resenders each owner whose release is sent again.
	o         *rand.Rand
	pending   map[lockID]bool
	flushing  map[uint64]lockID
	resenders map[lockID]bool
	// x, a source of its own, runs the recovery's steps: new service runs,
	// reopen outcomes, fences while a recovery runs or a take is answered,
	// late attempts of Releases answered EBUSY (busyGhosts), and the
	// recovery driver's rounds; idle counts the steps a recovery ran with
	// nothing out.
	x          *rand.Rand
	busyGhosts []stressCall
	// again holds the program calls a newer run than they were begun under
	// answered, having run them: the guest sends each again as a new call.
	again      []*stressCall
	idle, runs int
}

// send numbers c and puts it out, with done-below as the guest computes it:
// the lowest number still out.
func (st *stress) send(c *stressCall) {
	st.ops++
	c.n, c.below, c.svc = st.ops, st.ops, st.s.runID
	for _, o := range st.calls {
		c.below = min(c.below, o.n)
	}
	st.calls = append(st.calls, c)
}

// admit asks the kept table whether attempt of c runs, as the service's
// interceptor does for the lock boot's Lock and Release calls.
func (st *stress) admit(c *stressCall, attempt int, heard string) (*result, bool) {
	refusal := unix.ENOLCK
	if c.kind == callRelease {
		refusal = unix.EBUSY
	}
	op := operation{boot: lockBoot, heard: heard, n: c.n, below: c.below, conn: 1, attempt: attempt}
	return st.k.admit(op, c.n, c.kind == callRelease, c.kind == callRelease, refusal)
}

// late delivers a ghost as a first attempt; it must change nothing at the
// service.
func (st *stress) late() error {
	if len(st.ghosts) == 0 {
		return nil
	}
	i := st.g.IntN(len(st.ghosts))
	c := st.ghosts[i]
	st.ghosts = slices.Delete(st.ghosts, i, i+1)
	st.n.Late++
	posix, flock := maps.Clone(st.s.posix), maps.Clone(st.s.flock)
	if r, run := st.admit(&c, 1, st.k.service); run {
		st.s.run(&c, st.g)
		close(r.done)
	}
	same := func(a, b stressRecord) bool { return a.typ == b.typ && slices.Equal(a.links, b.links) }
	if !maps.EqualFunc(posix, st.s.posix, same) || !maps.Equal(flock, st.s.flock) {
		return fmt.Errorf("a late first attempt of operation %d (call %d on handle %d, type %d) changed the service: ranges %v to %v, flocks %v to %v",
			c.n, c.kind, c.h, c.typ, posix, st.s.posix, flock, st.s.flock)
	}
	return nil
}

func stressRun(seed uint64, steps int, n *stressStats) (err error) {
	st := &stress{
		r:       rand.New(rand.NewPCG(seed, seed)),
		tab:     newLockTable(),
		handles: map[uint64]*stressHandle{},
		n:       n,
		next:    1,
		s: &stressService{
			runID: lockRun, gen: 1, posix: map[lockID]stressRecord{}, flock: map[uint64]int16{}, open: map[uint64]fileKey{},
			otherPosix: map[fileKey]bool{}, otherFlock: map[fileKey]bool{},
		},
		k:         newKept(),
		g:         rand.New(rand.NewPCG(seed, ^seed)),
		o:         rand.New(rand.NewPCG(^seed, seed)),
		pending:   map[lockID]bool{},
		flushing:  map[uint64]lockID{},
		resenders: map[lockID]bool{},
		x:         rand.New(rand.NewPCG(seed^0x9e3779b97f4a7c15, ^seed)),
	}
	st.k.claim(lockBoot)
	st.tab.newRun(lockRun)
	step := 0
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("seed %d step %d: panic: %v", seed, step, p)
		}
	}()
	for ; step < steps; step++ {
		if err := st.step(); err != nil {
			return fmt.Errorf("seed %d step %d: %w", seed, step, err)
		}
		if st.o.IntN(100) < 30 {
			if err := st.owners(); err != nil {
				return fmt.Errorf("seed %d step %d (owners): %w", seed, step, err)
			}
		}
		if st.g.IntN(100) < 5 {
			if err := st.late(); err != nil {
				return fmt.Errorf("seed %d step %d (late): %w", seed, step, err)
			}
		}
		if err := st.extra(); err != nil {
			return fmt.Errorf("seed %d step %d (recovery): %w", seed, step, err)
		}
		if err := st.check(); err != nil {
			return fmt.Errorf("seed %d step %d: %w", seed, step, err)
		}
		if err := st.coverage(); err != nil {
			return fmt.Errorf("seed %d step %d: %w", seed, step, err)
		}
	}
	for ; step < steps+2000; step++ {
		done, err := st.drain()
		if err == nil {
			err = st.check()
		}
		if err != nil {
			return fmt.Errorf("seed %d step %d (draining): %w", seed, step, err)
		}
		if done {
			return st.settled()
		}
	}
	return fmt.Errorf("seed %d: did not settle", seed)
}

func (st *stress) step() error {
	switch n := st.r.IntN(100); {
	case n < 8:
		st.open()
	case n < 38:
		return st.program()
	case n < 58:
		return st.serve()
	case n < 78:
		return st.deliver()
	case n < 81:
		return st.noAnswer()
	case n < 84:
		st.lapse()
	case n < 87:
		st.lost(st.tab.heard(st.s.runID, st.s.seq, st.s.gen))
	case n < 89:
		clear(st.s.otherPosix)
		clear(st.s.otherFlock)
	case n < 91:
		return st.fenceOutside()
	case n < 96:
		return st.recover()
	default:
		return st.recovered()
	}
	return nil
}

func (st *stress) lost(lost, _ bool) {
	st.recovering = st.recovering || lost
}

func (st *stress) open() {
	if len(st.handles) >= 5 {
		return
	}
	file := fileKey{0, uint64(1 + st.r.IntN(2))}
	if st.tab.fencedFile(file) {
		return
	}
	h := st.next
	st.next++
	st.s.open[h] = file
	// The guest hears the run from the Open's reply.
	st.hear()
	st.tab.opened(h, file.share, file.node)
	st.handles[h] = &stressHandle{file: file, kind: st.r.IntN(3)}
}

func (st *stress) pick() (uint64, *stressHandle) {
	var hs []uint64
	for _, h := range slices.Sorted(maps.Keys(st.handles)) {
		if !st.handles[h].busy {
			hs = append(hs, h)
		}
	}
	if len(hs) == 0 {
		return 0, nil
	}
	h := hs[st.r.IntN(len(hs))]
	return h, st.handles[h]
}

// fenceOutside fences the file of an open handle with no recovery running,
// as G2 does for a refused Write; program calls go on.
func (st *stress) fenceOutside() error {
	if st.recovering || len(st.handles) == 0 {
		return nil
	}
	hs := slices.Sorted(maps.Keys(st.handles))
	file := st.handles[hs[st.r.IntN(len(hs))]].file
	st.tab.fence(file)
	st.n.OutsideFences++
	return st.fenced(file)
}

// extra runs x's steps: a new service run, more often while the table
// believes a shared lock held, which the recovery then takes again through
// a handle the new run does not hold; the guest hearing it from a call that
// names no handle; a fence while a recovery runs or while a take's answer
// is out; a late attempt of a Release answered EBUSY; opens and closes of
// handles that never lock during a recovery; then the recovery driver's
// round.
func (st *stress) extra() error {
	var err error
	switch n := st.x.IntN(100); {
	case n < 1:
		st.newRun()
	case n < 6:
		st.hear()
	case n < 9:
		st.fenceDuring()
	case n < 13:
		err = st.fenceTake()
	case n < 16:
		err = st.lateRelease()
	case n < 22:
		st.churn()
	case n < 28 && st.sharedHeld():
		st.newRun()
	}
	if err != nil {
		return err
	}
	if err = st.beginAgain(); err != nil {
		return err
	}
	return st.drive()
}

// sendAgain keeps c, a program call answered stale, to be sent again when
// a newer run than it was begun under ran it: the service may hold less
// than the table believes until it is.
func (st *stress) sendAgain(c *stressCall, stale bool) {
	if stale && c.a.run == st.s.runID && c.a.run != c.c.run {
		st.handles[c.h].busy = true
		st.again = append(st.again, c)
	}
}

// beginAgain begins and sends each call kept to be sent again, once it can
// begin; one through a fenced handle answers EIO.
func (st *stress) beginAgain() error {
	st.forgetEnded()
	var keep []*stressCall
	for _, c := range st.again {
		var err error
		switch c.kind {
		case callRange:
			c.c, err = st.tab.begin(noWait(), c.id, c.h)
		case callFlock:
			c.c, err = st.tab.beginFlock(noWait(), c.h)
		default:
			c.c, err = st.tab.releasingOwner(noWait(), c.id)
		}
		switch {
		case errors.Is(err, errFenced):
			st.handles[c.h].busy = false
		case err != nil:
			keep = append(keep, c)
		case st.recovering:
			return fmt.Errorf("a call sent again began during a recovery: %+v", *c)
		default:
			c.ran = false
			st.send(c)
		}
	}
	st.again = keep
	return nil
}

// closing reports whether each of hs is closed, or closing with its
// Release begun under an older run than the table's: the new run forgot
// that Release out, and what the table believes through the handle may be
// gone until the Release, sent again, ends it.
func (st *stress) closing(hs ...uint64) bool {
	return len(hs) > 0 && !slices.ContainsFunc(hs, func(h uint64) bool {
		sh := st.handles[h]
		return sh != nil && (!sh.closing || sh.released == st.tab.run)
	})
}

// forgetEnded forgets each pending release whose record the table forgot:
// with its file fenced or nothing believed held, it has nothing to end.
func (st *stress) forgetEnded() {
	for id := range st.pending {
		if st.tab.records[id] == nil {
			delete(st.pending, id)
		}
	}
}

// sentAgain reports whether a call of id, or through h, waits to be sent
// again.
func (st *stress) sentAgain(id lockID, h uint64) bool {
	return slices.ContainsFunc(st.again, func(c *stressCall) bool {
		return c.kind == callFlock && c.h == h || c.kind != callFlock && c.id == id
	})
}

// newRun starts a new run of the service: it holds none of the guest's
// handles and locks, keeps nothing of the run before, and no attempt sent
// to that run arrives.
func (st *stress) newRun() {
	st.n.NewRuns++
	st.runs++
	st.s.runID = fmt.Sprintf("run-%d", st.runs)
	st.s.gen, st.s.seq = 1, 0
	clear(st.s.posix)
	clear(st.s.flock)
	clear(st.s.open)
	st.k = newKept()
	st.k.claim(lockBoot)
	st.ghosts, st.busyGhosts = nil, nil
}

// hear makes the guest hear the service's current run, as from a Statfs.
func (st *stress) hear() {
	if st.tab.run == st.s.runID {
		return
	}
	st.recovering = st.tab.newRun(st.s.runID) || st.recovering
	clear(st.pending)
	for _, c := range st.calls {
		if !c.program && !c.resend && !c.orphan {
			c.orphan = true
			st.recovery--
		}
	}
}

// churn opens one to three handles during a recovery and closes each at
// once, as a parallel build does: their Releases, out together with the
// recovery's calls, hold nothing.
func (st *stress) churn() {
	if !st.recovering {
		return
	}
	for range 1 + st.x.IntN(3) {
		file := fileKey{0, uint64(1 + st.x.IntN(2))}
		if st.tab.fencedFile(file) {
			continue
		}
		h := st.next
		st.next++
		st.s.open[h] = file
		st.hear()
		st.tab.opened(h, file.share, file.node)
		c := &stressCall{kind: callRelease, h: h, program: true, free: true}
		c.c = started(st.tab.releasing(noWait(), h))
		st.handles[h] = &stressHandle{file: file, busy: true, closing: true, released: c.c.run}
		st.send(c)
		st.n.Churned++
	}
}

// sharedHeld reports whether the table believes a shared lock held.
func (st *stress) sharedHeld() bool {
	st.tab.mu.Lock()
	defer st.tab.mu.Unlock()
	shared := func(g lockRange) bool { return g.typ == unix.F_RDLCK }
	for _, r := range st.tab.records {
		if slices.ContainsFunc(r.now().ranges, shared) {
			return true
		}
	}
	for _, f := range st.tab.files {
		if slices.ContainsFunc(f.flock.now().ranges, shared) {
			return true
		}
	}
	return false
}

// fenceDuring fences the file of an open handle while a recovery runs.
func (st *stress) fenceDuring() {
	if !st.recovering || len(st.handles) == 0 {
		return
	}
	hs := slices.Sorted(maps.Keys(st.handles))
	st.tab.fence(st.handles[hs[st.x.IntN(len(hs))]].file)
	st.n.FencesDuring++
}

// fenceTake fences the file of a program take the service answered, its
// answer still on the way.
func (st *stress) fenceTake() error {
	var takes []*stressCall
	for _, c := range st.calls {
		if c.program && c.ran && (c.kind == callRange || c.kind == callFlock) && c.typ != unix.F_UNLCK {
			takes = append(takes, c)
		}
	}
	if len(takes) == 0 {
		return nil
	}
	file := st.handles[takes[st.x.IntN(len(takes))].h].file
	st.tab.fence(file)
	return st.fenced(file)
}

// lateRelease delivers a late first attempt of a Release answered EBUSY:
// it runs, as a Release is exempt, and changes nothing at the service but
// what its handle held.
func (st *stress) lateRelease() error {
	if len(st.busyGhosts) == 0 {
		return nil
	}
	i := st.x.IntN(len(st.busyGhosts))
	c := st.busyGhosts[i]
	st.busyGhosts = slices.Delete(st.busyGhosts, i, i+1)
	st.n.BusyGhosts++
	before, beforeFlock := maps.Clone(st.s.posix), maps.Clone(st.s.flock)
	if r, run := st.admit(&c, 1, st.k.service); run {
		st.s.run(&c, st.x)
		close(r.done)
	}
	closed, closedFlock := maps.Clone(before), maps.Clone(beforeFlock)
	delete(closedFlock, c.h)
	for id, rec := range closed {
		rec.links = slices.DeleteFunc(slices.Clone(rec.links), func(h uint64) bool { return h == c.h })
		closed[id] = rec
		if len(rec.links) == 0 {
			delete(closed, id)
		}
	}
	same := func(a, b stressRecord) bool { return a.typ == b.typ && slices.Equal(a.links, b.links) }
	is := func(posix map[lockID]stressRecord, flock map[uint64]int16) bool {
		return maps.EqualFunc(posix, st.s.posix, same) && maps.Equal(flock, st.s.flock)
	}
	if !is(before, beforeFlock) && !is(closed, closedFlock) {
		return fmt.Errorf("a late Release of handle %d changed the service beyond the handle: ranges %v to %v, flocks %v to %v",
			c.h, before, st.s.posix, beforeFlock, st.s.flock)
	}
	return nil
}

// drive runs a round of the recovery driver, as recoverRound does, while a
// recovery runs and nothing is out: recover, its retakes sent, and once
// they are answered, recovered. Every call out the table waits for is one
// the guest sends, and a round with nothing out and nothing to retake ends
// the recovery: it ends at the first round after its calls out were
// answered, whatever Releases of handles that held nothing are out. A
// round runs at least every 8 steps.
func (st *stress) drive() error {
	if !st.recovering || slices.ContainsFunc(st.calls, func(c *stressCall) bool { return !c.free }) {
		st.idle = 0
		return nil
	}
	st.tab.mu.Lock()
	out := st.tab.out()
	st.tab.mu.Unlock()
	if out {
		return errors.New("the table waits for a call that changes no lock, or one nobody sends")
	}
	if st.idle++; st.idle < 8 && st.x.IntN(4) != 0 {
		return nil
	}
	st.idle = 0
	st.n.Rounds++
	if len(st.calls) > 0 {
		st.n.FreeOut++
	}
	if err := st.recover(); err != nil || st.recovery > 0 {
		return err
	}
	if err := st.recovered(); err != nil {
		return err
	}
	if st.recovering {
		return errors.New("a recovery round with nothing out and nothing to retake did not end it")
	}
	return nil
}

// unlocked reports whether the table holds nothing through h.
func (st *stress) unlocked(h uint64) bool {
	st.tab.mu.Lock()
	defer st.tab.mu.Unlock()
	return st.tab.unlocked(h)
}

// program starts one call of a program on a handle with no call of its
// own out: a close, or a lock call its kind allows, which the table refuses
// through a fenced handle, whose program then closes it. A range call's
// owner is one of two per file, so an owner can lock
// through more than one handle.
func (st *stress) program() error {
	h, sh := st.pick()
	if sh == nil {
		return nil
	}
	id := lockID{share: sh.file.share, node: sh.file.node, owner: uint64(1 + st.r.IntN(2))}
	types := []int16{unix.F_RDLCK, unix.F_WRLCK, unix.F_UNLCK}
	c := &stressCall{h: h, id: id, typ: types[st.r.IntN(3)], program: true, badFD: st.o.IntN(20) == 0}
	switch op := st.r.IntN(5); {
	case sh.closing || op == 0:
		c.kind = callRelease
	case sh.kind == flockOnly || (sh.kind == bothKinds && op%2 == 0):
		c.kind = callFlock
	default:
		c.kind = callRange
	}
	fenced := st.tab.fenced(h)
	var err error
	switch c.kind {
	case callFlock:
		c.c, err = st.tab.beginFlock(noWait(), h)
	case callRange:
		c.c, err = st.tab.begin(noWait(), id, h)
		if st.pending[id] {
			if err == nil {
				return fmt.Errorf("a call of owner %d on file %d began while its close's LockRelease was pending", id.owner, id.node)
			}
			st.n.Held++
		}
	}
	switch {
	case c.kind != callRelease && err == nil && fenced:
		return fmt.Errorf("a program lock call began through fenced handle %d: %+v", h, *c)
	case errors.Is(err, errFenced) && !fenced:
		return fmt.Errorf("a program lock call through handle %d was refused as fenced, which it is not", h)
	case errors.Is(err, errFenced):
		// The program got EIO, and closes the handle.
		c.kind = callRelease
	}
	if c.kind == callRelease {
		c.c, err = st.tab.releasing(noWait(), h)
		c.free = st.unlocked(h)
	}
	if err != nil {
		return nil
	}
	if st.recovering && (c.kind != callRelease || !st.unlocked(h)) {
		return fmt.Errorf("a program call began during a recovery: %+v", *c)
	}
	sh.busy, sh.closing = true, c.kind == callRelease
	if sh.closing {
		sh.released = c.c.run
	}
	st.send(c)
	return nil
}

func (st *stress) serve() error {
	var ready []*stressCall
	for _, c := range st.calls {
		if !c.ran {
			ready = append(ready, c)
		}
	}
	if len(ready) == 0 {
		return nil
	}
	c := ready[st.r.IntN(len(ready))]
	r, run := st.admit(c, 1, st.k.service)
	if !run {
		return fmt.Errorf("the service refused operation %d, sent with done-below %d and still out", c.n, c.below)
	}
	c.ran, c.a = true, st.s.run(c, st.r)
	close(r.done)
	return nil
}

func (st *stress) take(i int) *stressCall {
	c := st.calls[i]
	st.calls = append(st.calls[:i], st.calls[i+1:]...)
	switch {
	case c.program:
		st.handles[c.h].busy = false
	case !c.resend && !c.orphan:
		st.recovery--
	}
	return c
}

func (st *stress) deliver() error {
	var ran []int
	for i, c := range st.calls {
		if c.ran {
			ran = append(ran, i)
		}
	}
	if len(ran) == 0 {
		return nil
	}
	c := st.take(ran[st.r.IntN(len(ran))])
	// The answer came to a repeat; the first attempt may still be on its way.
	// A late Release runs: one refused for room closes the handle at the
	// service while the guest's Release, sent again, is out.
	if c.program && (c.kind != callRelease || c.a.errno == 0) && c.svc == st.s.runID && st.g.IntN(2) == 0 {
		st.ghosts = append(st.ghosts, *c)
	}
	if c.kind == callRelease && c.a.errno == unix.EBUSY && c.svc == st.s.runID && st.x.IntN(2) == 0 {
		st.busyGhosts = append(st.busyGhosts, *c)
	}
	// The guest hears a new run from its first reply, before its answer.
	if c.a.run == st.s.runID {
		st.hear()
	}
	if c.kind == callFlockRetake && !c.orphan && st.tab.files[c.h] == nil {
		return fmt.Errorf("the entry of handle %d was gone when its recovery call %d answered", c.h, c.kind)
	}
	switch c.kind {
	case callRange:
		lost, stale := st.tab.ranged(c.c, c.a, c.h, 0, 9, c.typ, 0)
		st.lost(lost, stale)
		st.sendAgain(c, stale)
	case callFlock:
		lost, stale := st.tab.flocked(c.c, c.a, false, c.typ)
		st.lost(lost, stale)
		st.sendAgain(c, stale)
	case callRelease:
		lost, stale := st.tab.released(c.c, c.a)
		st.lost(lost, stale)
		switch {
		case stale:
			// Sent again as a new call, by the program step.
		case c.a.errno == unix.EBUSY:
			// Sent again under the same call, which stays out.
			c.ran = false
			st.handles[c.h].busy = true
			st.send(c)
			st.n.BusyResends++
		case c.a.errno == 0 || c.a.errno == unix.EBADFD:
			delete(st.handles, c.h)
			st.n.Closes++
			st.closed = append(st.closed, c.h)
		}
	case callRetake, callFlockRetake:
		return st.retook(c)
	case callOwnerRelease:
		lost, stale := st.tab.ownerReleased(c.c, c.a)
		st.lost(lost, stale)
		if stale {
			if !c.resend {
				st.sendAgain(c, stale)
			}
			break
		}
		if err := st.ownerAnswered(c); err != nil {
			return err
		}
	}
	if c.a.errno == unix.EBADFD {
		st.n.BadFD++
	}
	if c.a.errno != 0 {
		st.n.Refused++
	}
	return st.fencedTake(c)
}

// fencedTake checks that a program's take answered after its file was
// fenced is told EIO and leaves nothing believed.
func (st *stress) fencedTake(c *stressCall) error {
	if !c.program || c.kind != callRange && c.kind != callFlock || c.typ == unix.F_UNLCK || !st.tab.fencedCall(c.c) {
		return nil
	}
	st.n.FencedTakes++
	if c.kind == callRange && st.tab.owned(c.id) && heldOf(st.tab, c.id) != nil {
		return fmt.Errorf("owner %d's take answered on a fenced call is believed: %v", c.id.owner, heldOf(st.tab, c.id))
	}
	if f := st.tab.files[c.h]; c.kind == callFlock && f != nil && len(f.flock.now().ranges) > 0 {
		return fmt.Errorf("handle %d's flock take answered on a fenced call is believed: %v", c.h, f.flock.now().ranges)
	}
	return nil
}

// retook ends a retake through the recovery driver's decision; a handle the
// service does not hold is reopened, with each outcome x picks, and a retake
// begun again is sent again.
func (st *stress) retook(c *stressCall) error {
	file := fileKey{c.rt.id.share, c.rt.id.node}
	again, why := st.tab.retook(&c.rt, c.a, false, func() syscall.Errno {
		switch st.x.IntN(3) {
		case 0:
			if _, ok := st.s.open[c.h]; !ok {
				st.s.open[c.h] = file
			}
			st.n.Reopened++
			return 0
		case 1:
			st.n.ReopenedElsewhere++
			return unix.ESTALE
		}
		st.n.NotReopened++
		return unix.EIO
	})
	switch {
	case again:
		c.c, c.ran = c.rt.c, false
		st.send(c)
		st.recovery++
	case why != "":
		st.n.RetakesFenced++
		if c.a.errno == 0 {
			return fmt.Errorf("a retake answered 0 fenced its file: %s", why)
		}
		return st.fenced(file)
	case c.a.errno != 0 && c.a.errno != unix.EBADFD && c.a.run == c.c.run && c.a.run == st.tab.run && !st.tab.fencedCall(c.c):
		return fmt.Errorf("a retake refused %v did not fence its file", c.a.errno)
	}
	return nil
}

// fenced checks that, after file was fenced, no later call of an owner
// whose close's release is pending waits to begin through a handle of it.
func (st *stress) fenced(file fileKey) error {
	if st.recovering {
		return nil
	}
	for id := range st.pending {
		if (fileKey{id.share, id.node}) != file {
			continue
		}
		for h, sh := range st.handles {
			if sh.file != file || st.tab.files[h] == nil {
				continue
			}
			if _, err := st.tab.begin(noWait(), id, h); !errors.Is(err, errFenced) {
				return fmt.Errorf("a call of owner %d through handle %d of fenced file %d, whose release is pending, = %v, want it refused as fenced", id.owner, h, file.node, err)
			}
		}
	}
	return nil
}

// noAnswer ends a call that will get no answer, whether or not the service
// ran it. Releases are sent until answered.
func (st *stress) noAnswer() error {
	var some []int
	for i, c := range st.calls {
		if c.kind != callRelease {
			some = append(some, i)
		}
	}
	if len(some) == 0 {
		return nil
	}
	c := st.take(some[st.r.IntN(len(some))])
	st.n.NoAnswers++
	// A repeat the service refused as lost ends the operation, as when the
	// guest heard another run before its first attempt.
	if !c.ran {
		if r, run := st.admit(c, 2, "an-earlier-run"); r != nil || run {
			return fmt.Errorf("the service did not refuse the repeat of operation %d, which it never ran", c.n)
		}
	}
	if c.svc == st.s.runID {
		st.ghosts = append(st.ghosts, *c)
	}
	switch {
	case c.kind == callOwnerRelease:
		delete(st.pending, c.id)
		st.recovering = st.tab.lostOwnerRelease(c.c) || st.recovering
	case c.kind == callFlock && c.typ == unix.F_UNLCK:
		st.recovering = st.tab.lostFlockUnlock(c.c) || st.recovering
	case c.kind == callRange && c.typ == unix.F_UNLCK:
		st.recovering = st.tab.lostUnlock(c.c, 0, 9) || st.recovering
	default:
		st.recovering = st.tab.failed(c.c) || st.recovering
	}
	return nil
}

// owners runs one step of the second source: a close of an owner, the end
// of a close whose release is pending, or a pending release sent again.
func (st *stress) owners() error {
	switch st.o.IntN(3) {
	case 0:
		return st.closeOwner()
	case 1:
		return st.quiet()
	}
	return st.resend()
}

// closeOwner closes a descriptor of a file through an idle handle: its
// FLUSH sends the LockRelease of an owner the table has a record of.
func (st *stress) closeOwner() error {
	var hs []uint64
	for _, h := range slices.Sorted(maps.Keys(st.handles)) {
		if sh := st.handles[h]; !sh.busy && !sh.closing {
			hs = append(hs, h)
		}
	}
	if len(hs) == 0 {
		return nil
	}
	h := hs[st.o.IntN(len(hs))]
	sh := st.handles[h]
	var ids []lockID
	for owner := uint64(1); owner <= 2; owner++ {
		if id := (lockID{share: sh.file.share, node: sh.file.node, owner: owner}); st.tab.owned(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	id := ids[st.o.IntN(len(ids))]
	c := &stressCall{kind: callOwnerRelease, h: h, id: id, program: true, refuse: st.o.IntN(2) == 0}
	var err error
	if c.c, err = st.tab.releasingOwner(noWait(), id); err != nil {
		return nil
	}
	if st.recovering {
		return fmt.Errorf("a close began during a recovery: %+v", *c)
	}
	sh.busy = true
	st.send(c)
	st.n.OwnerReleases++
	return nil
}

// ownerAnswered follows a LockRelease's answer: refused, the release is
// pending and the close waits for the owner's calls out; answered, after
// being sent again, the table believes nothing of the owner, whose later
// calls were all held.
func (st *stress) ownerAnswered(c *stressCall) error {
	switch {
	case c.a.errno == unix.ENOLCK || c.a.errno == unix.EBADFD && st.pending[c.id]:
		// A record the table forgot holds nothing to end (check).
		st.pending[c.id] = st.tab.records[c.id] != nil
		st.n.Pending++
		if !c.resend {
			st.flushing[c.h] = c.id
			st.handles[c.h].busy = true
		}
	default:
		if c.resend && c.a.errno == 0 && st.pending[c.id] {
			st.n.ResendsAnswered++
			if r := st.tab.records[c.id]; r != nil && len(r.now().ranges) > 0 {
				return fmt.Errorf("owner %d's pending release was answered, and the table believes %v held by a later process with its id that took nothing", c.id.owner, r.now().ranges)
			}
		}
		delete(st.pending, c.id)
	}
	return nil
}

// quiet returns each close whose release is pending once no call of its
// owner on the file is out.
func (st *stress) quiet() error {
	for _, h := range slices.Sorted(maps.Keys(st.flushing)) {
		id := st.flushing[h]
		resend, err := st.tab.quiet(noWait(), id)
		if err != nil {
			continue
		}
		for _, c := range st.calls {
			if r := st.tab.records[id]; r != nil && r.pending && c.id == id && c.kind != callFlock && c.kind != callRelease && c.c.run == st.tab.run {
				return fmt.Errorf("the close of owner %d on file %d returned with its call of kind %d out", id.owner, id.node, c.kind)
			}
		}
		delete(st.flushing, h)
		st.handles[h].busy = false
		if resend {
			st.resenders[id] = true
		}
	}
	return nil
}

// resend sends each pending release again whose sender is idle.
func (st *stress) resend() error {
	for _, id := range slices.SortedFunc(maps.Keys(st.resenders), func(a, b lockID) int {
		return cmp.Or(cmp.Compare(a.node, b.node), cmp.Compare(a.owner, b.owner))
	}) {
		c, h, err := st.tab.resending(noWait(), id)
		switch {
		case err != nil:
			continue
		case c == nil:
			delete(st.resenders, id)
			if st.pending[id] {
				delete(st.pending, id)
				st.n.EndedUnsent++
			}
			continue
		}
		if st.recovering {
			return fmt.Errorf("owner %d's release was sent again during a recovery", id.owner)
		}
		st.send(&stressCall{kind: callOwnerRelease, c: c, h: h, id: id, resend: true, refuse: st.o.IntN(2) == 0})
		st.n.Resends++
	}
	return nil
}

func (st *stress) lapse() {
	st.s.gen++
	st.n.Lapses++
	clear(st.s.posix)
	clear(st.s.flock)
	file := fileKey{0, uint64(1 + st.r.IntN(2))}
	if st.r.IntN(2) == 0 {
		st.s.otherPosix[file] = true
	} else {
		st.s.otherFlock[file] = true
	}
}

func (st *stress) recover() error {
	if !st.recovering || st.recovery > 0 {
		return nil
	}
	_, retakes, err := st.tab.recover(noWait())
	if err != nil {
		return nil
	}
	var add []*stressCall
	for _, rt := range retakes {
		if !rt.flock && st.pending[rt.id] {
			return fmt.Errorf("the recovery takes owner %d's lock on file %d again, whose close's LockRelease is pending", rt.id.owner, rt.id.node)
		}
		c := &stressCall{kind: callRetake, c: rt.c, h: rt.h, id: rt.id, typ: unix.F_RDLCK, rt: rt}
		if rt.flock {
			c.kind = callFlockRetake
		}
		add = append(add, c)
	}
	// The table decides in map order; the schedule must not depend on it.
	slices.SortFunc(add, func(a, b *stressCall) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.h, b.h), cmp.Compare(a.id.node, b.id.node), cmp.Compare(a.id.owner, b.id.owner))
	})
	for _, c := range add {
		st.send(c)
	}
	st.recovery += len(add)
	st.n.Retakes += len(add)
	return nil
}

func (st *stress) recovered() error {
	if !st.recovering {
		return nil
	}
	ended := st.tab.recovered()
	if ended && st.recovery > 0 {
		return fmt.Errorf("recovered ended the recovery with %d of its calls out", st.recovery)
	}
	st.recovering = !ended
	if ended {
		st.n.Recoveries++
	}
	return nil
}

// check tests what holds after every step.
func (st *stress) check() error {
	t := st.tab
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := st.overHeld(); err != nil {
		return err
	}
	st.forgetEnded()
	for _, h := range st.closed {
		if t.files[h] != nil {
			return fmt.Errorf("handle %d has an entry after its Release ran", h)
		}
		for id, r := range t.records {
			if slices.Contains(r.now().links, h) {
				return fmt.Errorf("owner %d's record is linked to handle %d after its Release ran", id.owner, h)
			}
		}
		if _, ok := st.s.flock[h]; ok {
			return fmt.Errorf("the service holds the flock of handle %d after its Release ran", h)
		}
		for id, rec := range st.s.posix {
			if slices.Contains(rec.links, h) {
				return fmt.Errorf("the service holds owner %d's lock through handle %d after its Release ran", id.owner, h)
			}
		}
	}
	if st.recovering || t.gen != st.s.gen || t.run != st.s.runID {
		return nil
	}
	for id, r := range t.records {
		if len(r.out) > 0 || r.lost || r.pending || st.sentAgain(id, 0) || st.closing(r.now().links...) {
			continue
		}
		for _, g := range r.now().ranges {
			st.n.Compared++
			rec, ok := st.s.posix[id]
			if !ok {
				return fmt.Errorf("owner %d believes it holds %d, the service holds nothing", id.owner, g.typ)
			}
			if rec.typ != g.typ {
				return fmt.Errorf("owner %d believes it holds %d, the service holds %d", id.owner, g.typ, rec.typ)
			}
		}
	}
	for h, f := range t.files {
		if len(f.flock.out) > 0 || f.flock.lost || f.fenced || st.sentAgain(lockID{}, h) || st.closing(h) {
			continue
		}
		for _, g := range f.flock.now().ranges {
			st.n.Compared++
			typ, ok := st.s.flock[h]
			if !ok {
				return fmt.Errorf("handle %d believes it holds flock %d, the service holds none", h, g.typ)
			}
			if typ != g.typ {
				return fmt.Errorf("handle %d believes it holds flock %d, the service holds %d", h, g.typ, typ)
			}
		}
	}
	return nil
}

// coverage checks that, for each lock the table believes held and has
// settled (no call out, nothing lost, not fenced), it reports exclusive
// coverage, which makes the guest write pages back before a call that
// gives it up, exactly where the service holds a write lock or an
// exclusive flock.
func (st *stress) coverage() error {
	t := st.tab
	if st.recovering || t.gen != st.s.gen || t.run != st.s.runID {
		return nil
	}
	t.mu.Lock()
	var ids []lockID
	for id, r := range t.records {
		if len(r.out) == 0 && !r.lost && !r.pending && len(r.now().ranges) > 0 && !t.fencedLocked(fileKey{id.share, id.node}) && !st.sentAgain(id, 0) && !st.closing(r.now().links...) {
			ids = append(ids, id)
		}
	}
	var hs []uint64
	for h, f := range t.files {
		if len(f.flock.out) == 0 && !f.flock.lost && len(f.flock.now().ranges) > 0 && !f.fenced && !st.sentAgain(lockID{}, h) && !st.closing(h) {
			hs = append(hs, h)
		}
	}
	t.mu.Unlock()
	for _, id := range ids {
		if want := st.s.posix[id].typ == unix.F_WRLCK; t.exclusive(id, 0, 9) != want {
			return fmt.Errorf("owner %d: exclusive = %v, the service holds %d", id.owner, !want, st.s.posix[id].typ)
		}
		st.n.Coverage++
	}
	for _, h := range hs {
		typ, ok := st.s.flock[h]
		if want := ok && typ == unix.F_WRLCK; t.flockExclusive(h) != want {
			return fmt.Errorf("handle %d: flock exclusive = %v, the service holds %d", h, !want, typ)
		}
		st.n.Coverage++
	}
	return nil
}

// overHeld checks the bound of what the service holds of the guest beyond
// what the table believes, or on a fenced file: it is held through a handle
// still open, so it ends at that handle's Release. t.mu is held.
func (st *stress) overHeld() error {
	t := st.tab
	for id, rec := range st.s.posix {
		r := t.records[id]
		if t.fencedLocked(fileKey{id.share, id.node}) || r == nil || len(r.now().ranges) == 0 {
			st.n.OverHeld++
		}
		if !slices.ContainsFunc(rec.links, func(h uint64) bool { _, open := st.s.open[h]; return open && !slices.Contains(st.closed, h) }) {
			return fmt.Errorf("the service holds owner %d's lock on file %d with no open handle linked", id.owner, id.node)
		}
	}
	for h := range st.s.flock {
		f := t.files[h]
		if f == nil || f.fenced || len(f.flock.now().ranges) == 0 {
			st.n.OverHeld++
		}
		if _, open := st.s.open[h]; !open || slices.Contains(st.closed, h) {
			return fmt.Errorf("the service holds the flock of handle %d, which is closed", h)
		}
	}
	return nil
}

// drain answers every call, ends the recovery and closes every handle;
// done once nothing is open or out.
func (st *stress) drain() (bool, error) {
	if len(st.calls) > 0 {
		if st.r.IntN(2) == 0 {
			return false, st.serve()
		}
		return false, st.deliver()
	}
	if len(st.flushing) > 0 {
		return false, st.quiet()
	}
	if st.recovering {
		if err := st.recover(); err != nil {
			return false, err
		}
		return false, st.recovered()
	}
	if len(st.resenders) > 0 {
		return false, st.resend()
	}
	if len(st.again) > 0 {
		return false, st.beginAgain()
	}
	if len(st.handles) == 0 {
		if len(st.busyGhosts) > 0 {
			return false, st.lateRelease()
		}
		return len(st.ghosts) == 0, st.late()
	}
	h := slices.Min(slices.Collect(maps.Keys(st.handles)))
	sh := st.handles[h]
	sh.closing = true
	c := &stressCall{kind: callRelease, h: h, program: true}
	var err error
	if c.c, err = st.tab.releasing(noWait(), h); err != nil {
		return false, fmt.Errorf("a Release waited with no recovery running: %w", err)
	}
	sh.busy, sh.released = true, c.c.run
	st.send(c)
	return false, nil
}

// settled checks that the guest holds nothing once every handle closed.
func (st *stress) settled() error {
	if len(st.s.posix) > 0 || len(st.s.flock) > 0 {
		return fmt.Errorf("the service still holds %v and flocks %v after every handle closed", st.s.posix, st.s.flock)
	}
	if st.tab.holding() {
		return fmt.Errorf("the table holds a lock after every handle closed")
	}
	return nil
}
