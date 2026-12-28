package home

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// TestLockCallWriteBackStress is TestLockTableStress's sibling for the lock
// calls above the table: with the same seeds (LOCKTABLE_STRESS_SEED,
// LOCKTABLE_STRESS_SEEDS), writers each hold a write lock or an exclusive
// flock on a file, some files with up to three more owners holding write
// locks on other ranges, and give it up (unlock, downgrade, the first step
// of a blocking conversion) while the fake service answers their
// writeback's Write at once, at a later step, only at the end, or with
// ENOSPC; meanwhile reads and writes the service holds, a program's own
// write of a file in its writeback that fails, waiting lock requests and
// their interrupts, and stats and lock calls of the same and other files;
// on half the seeds every writer starts at once with every other-call slot
// taken by held reads, and on half the cap of writebacks is 1 to 4. After
// every step, once each call is either answered or held by the service, it
// checks that a lock call giving up exclusive coverage reached the service
// only after a writeback that began after the take had ended, never after
// that writeback's Write or another writeback Write of the file answered
// within it failed, that no more writebacks waited than the cap, that each
// writer returned 0, ENOSPC or ENOLCK, and that whatever the step released
// returned. At the end every call must return, each writer having sent its
// lock call or kept its lock.
func TestLockCallWriteBackStress(t *testing.T) {
	first, seeds := stressSeeds(t)
	var n wbStats
	// A seed of its own per subtest, so that its mount is closed after it.
	for seed := first; seed < first+seeds; seed++ {
		if !t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			if err := writeBackRun(t, seed, &n); err != nil {
				t.Fatal(err)
			}
		}) {
			break
		}
	}
	t.Logf("%d seeds from %d: %+v", seeds, first, n)
}

// wbStats counts what the seeds exercised: seeds with every slot taken and
// with a lowered cap, writers and those sharing a file, writebacks and
// their Writes answered ENOSPC and only at the end, programs' own writes
// failed during a writeback, lock calls refused for the cap, interrupts of
// waiting requests, probes, the most writebacks waiting at once, writebacks
// that began while another of the same file was waiting, and the most of
// one file waiting at once.
type wbStats struct {
	SlotsFull, Capped, Writers, Sharing, Writebacks, Failed, Late, OwnFailed, CapRefused, Interrupted, Probes, MostWaiting, SameFile, MostSameFile int
}

// wbBound bounds a step: the calls it released return within it, and each
// other call is held by the service within it.
const wbBound = 5 * time.Second

// heldCall is a call the fake service holds until the run answers it: a
// Read, a Write (launder: a writeback's) or a waiting lock slice. key names
// the caller of a Read or a plain Write, and the writer of a launder;
// owner that of a slice.
type heldCall struct {
	method  string
	node    uint64
	launder bool
	key     uint64
	owner   uint64
	answer  chan syscall.Errno
}

// wbWriter holds a lock through f, its fcntl owner f's handle id, and
// other is a second handle of its file.
type wbWriter struct {
	f, other *file
	flock    bool
	reduce   func(ctx context.Context) syscall.Errno
	ctx      context.Context
	stop     func()
	// taken is the clock once the take returned, started before reduce ran;
	// errno is reduce's result once done is closed, and checked once it was
	// looked at.
	taken   uint64
	started uint64
	errno   syscall.Errno
	done    chan struct{}
	checked bool
}

func (wr *wbWriter) key() uint64  { return wr.f.handle.GetId() }
func (wr *wbWriter) host() uint64 { return wr.f.handle.GetNode() }

// wbBack is one writeback of a writer: the clock at its start, when its
// Write was answered and at its end, and the Write's errno.
type wbBack struct {
	start, answered, end uint64
	errno                syscall.Errno
}

type wbWaiter struct {
	stop    func()
	granted bool
	stopped bool
	done    chan struct{}
}

type wbRun struct {
	t     *testing.T
	r     *rand.Rand
	clock atomic.Uint64
	seq   atomic.Uint64

	// backs are each writer's writebacks, fileBacks each file's, and
	// sameFile counts each file's writebacks waiting.
	mu        sync.Mutex
	held      []*heldCall
	backs     map[uint64][]*wbBack
	fileBacks map[uint64][]*wbBack
	sameFile  map[uint64]int
	reduced   map[uint64]int
	violation string
	waiting   int

	f       *file
	files   []*file
	writers map[uint64]*wbWriter
	order   []*wbWriter
	waiters map[uint64]*wbWaiter
	plain   map[uint64]chan struct{}
	stats   *wbStats
}

func (w *wbRun) fail(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.violation == "" {
		w.violation = fmt.Sprintf(format, args...)
	}
}

func (w *wbRun) hold(c *heldCall) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = append(w.held, c)
}

// answer is the fake service: Reads, Writes and waiting lock slices are
// held for the run; every other call is answered at once.
func (w *wbRun) answer(ctx context.Context, c fakeCall) (proto.Message, error) {
	switch req := c.req.(type) {
	case *guestpb.HomeReadRequest:
		h := &heldCall{method: "Read", node: req.GetHandle().GetNode(), key: uint64(req.GetOffset()), answer: make(chan syscall.Errno, 1)}
		w.hold(h)
		return &guestpb.HomeReadReply{Errno: int32(<-h.answer), Data: []byte("data")}, nil
	case *guestpb.HomeWriteRequest:
		if string(req.GetData()) == "own" {
			return &guestpb.HomeWriteReply{Errno: int32(unix.EFBIG)}, nil
		}
		h := &heldCall{method: "Write", node: req.GetHandle().GetNode(), key: uint64(req.GetOffset()),
			launder: string(req.GetData()) == "launder", answer: make(chan syscall.Errno, 1)}
		w.hold(h)
		return &guestpb.HomeWriteReply{Errno: int32(<-h.answer), Written: uint32(len(req.GetData()))}, nil
	case *guestpb.HomeNodeRequest:
		return &guestpb.HomeEntryReply{Attr: &guestpb.HomeAttr{Node: req.GetHandle().GetNode(), Mode: syscall.S_IFREG}}, nil
	case *guestpb.HomeLockRequest:
		switch {
		case c.method == "Getlk":
			return &guestpb.HomeLockReply{Type: unix.F_UNLCK, LockGen: 1}, nil
		case req.GetWait() && c.attempt > 1:
			return errnoReply(unix.EAGAIN, w.seq.Add(1)), nil
		case req.GetWait():
			h := &heldCall{method: "slice", node: req.GetHandle().GetNode(), owner: req.GetOwner(), answer: make(chan syscall.Errno, 1)}
			w.hold(h)
			select {
			case errno := <-h.answer:
				return errnoReply(errno, w.seq.Add(1)), nil
			case <-ctx.Done():
				w.mu.Lock()
				w.held = slices.DeleteFunc(w.held, func(c *heldCall) bool { return c == h })
				w.mu.Unlock()
				return nil, status.FromContextError(ctx.Err()).Err()
			}
		}
		w.sent(req)
		return errnoReply(0, w.seq.Add(1)), nil
	}
	return nil, fmt.Errorf("unexpected %s", c.method)
}

// sent checks a writer's lock call that gives up exclusive coverage: a
// writeback of the writer began after the take, the last one ended before
// the call, and neither its Write nor another writeback Write of the file
// answered within it failed.
func (w *wbRun) sent(req *guestpb.HomeLockRequest) {
	key := req.GetOwner()
	if req.GetFlock() {
		key = req.GetHandle().GetId()
	}
	wr := w.writers[key]
	if wr == nil || wr.flock != req.GetFlock() || req.GetType() == unix.F_WRLCK {
		return
	}
	now := w.clock.Add(1)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reduced[key]++
	backs := w.backs[key]
	if !slices.ContainsFunc(backs, func(b *wbBack) bool { return b.start > wr.taken }) {
		w.violate("writer %d: a lock call giving up exclusive coverage was sent with no writeback since the take", key)
		return
	}
	last := backs[len(backs)-1]
	switch {
	case last.end == 0 || last.end > now:
		w.violate("writer %d: a lock call giving up exclusive coverage was sent before its writeback ended", key)
	case last.errno != 0:
		w.violate("writer %d: a lock call giving up exclusive coverage was sent after its writeback's Write failed (%v)", key, last.errno)
	case slices.ContainsFunc(w.fileBacks[wr.host()], func(b *wbBack) bool { return b.errno != 0 && b.answered > last.start && b.end < last.end }):
		w.violate("writer %d: a lock call giving up exclusive coverage was sent after a writeback Write of its file failed during its writeback", key)
	}
}

// violate is fail with w.mu held.
func (w *wbRun) violate(format string, args ...any) {
	if w.violation == "" {
		w.violation = fmt.Sprintf(format, args...)
	}
}

// writeBack stands for NotifyContent: the kernel writes the dirty page
// back through a writable handle, as a writeback Write request of its own,
// and waits for its answer; a failed Write does not fail it. The fake runs
// writebacks of one file side by side, where the kernel would make each
// wait for the pages another is writing.
func (w *wbRun) writeBack(f *file) syscall.Errno {
	key, host := f.handle.GetId(), f.handle.GetNode()
	b := &wbBack{}
	w.mu.Lock()
	b.start = w.clock.Add(1)
	w.backs[key] = append(w.backs[key], b)
	w.fileBacks[host] = append(w.fileBacks[host], b)
	w.waiting++
	if w.waiting > cap(w.f.fsys.writingBack) {
		w.violate("%d writebacks waiting at once, past the cap of %d", w.waiting, cap(w.f.fsys.writingBack))
	}
	w.stats.Writebacks++
	w.stats.MostWaiting = max(w.stats.MostWaiting, w.waiting)
	if w.sameFile[host] > 0 {
		w.stats.SameFile++
	}
	w.sameFile[host]++
	w.stats.MostSameFile = max(w.stats.MostSameFile, w.sameFile[host])
	w.mu.Unlock()
	errno := writeBackWrite(f, []byte("launder"), int64(key))
	w.mu.Lock()
	b.end, b.errno = w.clock.Add(1), errno
	w.waiting--
	w.sameFile[host]--
	w.mu.Unlock()
	return 0
}

func (w *wbRun) handle(n *node, id uint64) *file {
	f := &file{handle: &guestpb.HomeHandle{Id: id, Node: n.opened.node}, inode: n.EmbeddedInode(), fsys: w.f.fsys}
	if errno := f.opened(w.t.Context()); errno != 0 {
		w.t.Fatal(errno)
	}
	return f
}

// newWriter adds a file, a writer that holds it exclusive, and a second
// handle of the file for other calls; on half the files with an fcntl
// writer, one to three more writers, each with a handle of its own,
// holding write locks on other ranges.
func (w *wbRun) newWriter(i int) {
	host := uint64(100 + i)
	_, parent := w.f.inode.Parent()
	n := &node{fsys: w.f.fsys, share: 0, opened: version{node: host}}
	parent.AddChild("w"+strconv.Itoa(i), parent.NewPersistentInode(w.t.Context(), n, fs.StableAttr{Mode: syscall.S_IFREG, Ino: ino(0, host)}), false)
	other := w.handle(n, 1000+host)
	w.files = append(w.files, other)
	if w.r.IntN(2) == 0 {
		f := w.handle(n, host)
		wr := &wbWriter{f: f, other: other, flock: true, done: make(chan struct{})}
		wr.ctx, wr.stop = fuseCtx()
		typ := []uint32{unix.F_RDLCK, unix.F_UNLCK}[w.r.IntN(2)]
		wr.reduce = func(ctx context.Context) syscall.Errno { return f.Setlkw(ctx, 0, flockOf(typ), fuse.FUSE_LK_FLOCK) }
		w.add(wr, f.Setlk(wr.ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK))
		return
	}
	more := 0
	if w.r.IntN(2) == 0 {
		more = 1 + w.r.IntN(3)
	}
	for k := range uint64(1 + more) {
		f := w.handle(n, host+10000*k)
		owner, b := f.handle.GetId(), 1000*k
		wr := &wbWriter{f: f, other: other, done: make(chan struct{})}
		wr.ctx, wr.stop = fuseCtx()
		lk := []*fuse.FileLock{unlock(b, b+99), unlock(b+50, b+59), read(b, b+99), read(b+10, b+10)}[w.r.IntN(4)]
		wait := w.r.IntN(2) == 0 && lk.Typ == unix.F_UNLCK
		wr.reduce = func(ctx context.Context) syscall.Errno {
			if wait {
				return f.Setlkw(ctx, owner, lk, 0)
			}
			return f.Setlk(ctx, owner, lk, 0)
		}
		w.add(wr, f.Setlk(wr.ctx, owner, write(b, b+99), 0))
		if k > 0 {
			w.stats.Sharing++
		}
	}
}

func (w *wbRun) add(wr *wbWriter, take syscall.Errno) {
	if take != 0 {
		w.t.Fatalf("writer %d's take = %v", wr.key(), take)
	}
	wr.taken = w.clock.Add(1)
	w.writers[wr.key()] = wr
	w.order = append(w.order, wr)
	w.files = append(w.files, wr.f)
	w.stats.Writers++
}

func (w *wbRun) start(wr *wbWriter) {
	wr.started = w.clock.Add(1)
	go func() {
		wr.errno = wr.reduce(wr.ctx)
		close(wr.done)
	}()
}

// pick takes a random held call out, or returns nil. The calls are sorted
// first, so that a seed picks the same call whatever order they came in.
func (w *wbRun) pick() *heldCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.held) == 0 {
		return nil
	}
	slices.SortFunc(w.held, func(a, b *heldCall) int {
		return cmp.Or(cmp.Compare(a.method, b.method), cmp.Compare(a.node, b.node), cmp.Compare(a.key, b.key), cmp.Compare(a.owner, b.owner))
	})
	c := w.held[w.r.IntN(len(w.held))]
	w.held = slices.DeleteFunc(w.held, func(h *heldCall) bool { return h == c })
	return c
}

// out counts the calls not returned: plain Reads and Writes, started
// writers and waiters.
func (w *wbRun) out() int {
	n := 0
	count := func(done <-chan struct{}) {
		select {
		case <-done:
		default:
			n++
		}
	}
	for _, d := range w.plain {
		count(d)
	}
	for _, wr := range w.order {
		if wr.started != 0 {
			count(wr.done)
		}
	}
	for _, wt := range w.waiters {
		count(wt.done)
	}
	return n
}

// quiet waits until every call out is held by the service, or every
// other-call slot is taken by a held call: each call left then waits for
// a slot. A call that is neither within the bound is stuck.
func (w *wbRun) quiet() error {
	for deadline, spin := time.Now().Add(wbBound), 0; ; spin++ {
		w.mu.Lock()
		others, sliced := 0, 0
		for _, c := range w.held {
			switch {
			case c.method != "slice":
				others++
			case !w.waiters[c.owner].stopped:
				// An interrupted waiter's slice is about to end.
				sliced++
			}
		}
		w.mu.Unlock()
		// A waiting request needs no other-call slot until a slice took
		// its lock.
		waiting := 0
		for _, wt := range w.waiters {
			if !wt.granted && !closed(wt.done) {
				waiting++
			}
		}
		out := w.out()
		full := others == otherCalls && len(w.f.fsys.others) == otherCalls
		if sliced == waiting && (others+sliced == out || full) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %v, %d calls out, %d held by the service, %d other-call slots taken", wbBound, out, others+sliced, len(w.f.fsys.others))
		}
		runtime.Gosched()
		if spin > 100 {
			time.Sleep(50 * time.Microsecond)
		}
	}
}

func (w *wbRun) randomFile() *file { return w.files[w.r.IntN(len(w.files))] }

// ordinary starts a Read or a plain Write the service holds, at an offset
// of its own.
func (w *wbRun) ordinary() {
	f, key := w.randomFile(), uint64(len(w.plain)+1)*4096
	done := make(chan struct{})
	w.plain[key] = done
	read := w.r.IntN(2) == 0
	go func() {
		defer close(done)
		ctx, _ := fuseCtx()
		if read {
			_, _ = f.Read(ctx, make([]byte, 4), int64(key))
		} else {
			_, _ = f.Write(ctx, []byte("plain"), int64(key))
		}
	}()
}

// waiter starts a blocking read lock request of an owner of its own, which
// drops the lock once it has it.
func (w *wbRun) waiter(i int) {
	f, owner, b := w.randomFile(), uint64(5000+i), uint64(200+i)
	ctx, stop := fuseCtx()
	wt := &wbWaiter{stop: stop, done: make(chan struct{})}
	w.waiters[owner] = wt
	go func() {
		defer close(wt.done)
		if f.Setlkw(ctx, owner, read(b, b), 0) == 0 {
			bg, _ := fuseCtx()
			_ = f.Setlk(bg, owner, unlock(b, b), 0)
		}
	}()
}

// probe runs, on a random file and on a random writer's, a stat, a Getlk,
// and a read lock taken and dropped by an owner of its own: none of them
// waits for the service.
func (w *wbRun) probe(i int) error {
	w.stats.Probes++
	files := []*file{w.randomFile(), w.order[w.r.IntN(len(w.order))].f}
	done := make(chan syscall.Errno, 1)
	go func() {
		ctx, _ := fuseCtx()
		owner := uint64(9000 + i)
		for _, f := range files {
			var attr fuse.AttrOut
			var out fuse.FileLock
			for _, errno := range []syscall.Errno{
				f.inode.Operations().(*node).Getattr(ctx, nil, &attr),
				f.Getlk(ctx, owner, read(300, 309), 0, &out),
				f.Setlk(ctx, owner, read(300, 309), 0),
				f.Setlk(ctx, owner, unlock(300, 309), 0),
			} {
				if errno != 0 {
					done <- errno
					return
				}
			}
		}
		done <- 0
	}()
	select {
	case errno := <-done:
		if errno != 0 {
			return fmt.Errorf("a stat or lock call needing nothing held = %v", errno)
		}
	case <-time.After(wbBound):
		return fmt.Errorf("a stat or lock call needing nothing held did not return within %v", wbBound)
	}
	return nil
}

func closed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// withinBound reports whether ok holds within the bound.
func withinBound(ok func() bool) bool {
	for deadline := time.Now().Add(wbBound); !ok(); time.Sleep(10 * time.Microsecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// answerHeld answers a random held call; check, run once the calls are
// quiet, tells whether what it released returned within the bound.
func (w *wbRun) answerHeld() (check func() error) {
	c := w.pick()
	switch {
	case c == nil:
	case c.method == "slice":
		errno := []syscall.Errno{unix.EAGAIN, 0}[w.r.IntN(2)]
		if errno == 0 {
			w.waiters[c.owner].granted = true
		}
		c.answer <- errno
	case c.launder:
		errno := []syscall.Errno{0, 0, unix.ENOSPC}[w.r.IntN(3)]
		if errno != 0 {
			w.stats.Failed++
		}
		b := w.answerLaunder(c, errno)
		return func() error {
			if !withinBound(func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return b.end != 0
			}) {
				return fmt.Errorf("writer %d: the writeback did not end within %v of its Write's answer", c.key, wbBound)
			}
			return nil
		}
	default:
		c.answer <- 0
		return func() error {
			if !withinBound(func() bool { return closed(w.plain[c.key]) }) {
				return fmt.Errorf("a %s the service answered did not return within %v", c.method, wbBound)
			}
			return nil
		}
	}
	return nil
}

// answerLaunder answers a writeback's Write and returns the writeback.
func (w *wbRun) answerLaunder(c *heldCall, errno syscall.Errno) *wbBack {
	w.mu.Lock()
	b := w.backs[c.key][len(w.backs[c.key])-1]
	b.answered = w.clock.Add(1)
	w.mu.Unlock()
	c.answer <- errno
	return b
}

// ownWrite has a program write a file in its writeback through another
// handle, a write(2) the service answers EFBIG at once, once it has a slot.
func (w *wbRun) ownWrite() {
	var backing []*wbWriter
	w.mu.Lock()
	for _, wr := range w.order {
		if bs := w.backs[wr.key()]; len(bs) > 0 && bs[len(bs)-1].end == 0 {
			backing = append(backing, wr)
		}
	}
	w.mu.Unlock()
	if len(backing) == 0 {
		return
	}
	w.stats.OwnFailed++
	f, done := backing[w.r.IntN(len(backing))].other, make(chan struct{})
	w.plain[uint64(len(w.plain)+1)*4096] = done
	go func() {
		defer close(done)
		ctx, _ := fuseCtx()
		if _, errno := f.Write(ctx, []byte("own"), 1<<50); errno != unix.EFBIG {
			w.fail("a program's own write = %v, want EFBIG", errno)
		}
	}()
}

// returned checks each writer that returned since the last look: 0, the
// ENOSPC of a failed writeback Write, or ENOLCK past the cap.
func (w *wbRun) returned() error {
	for _, wr := range w.order {
		if wr.started == 0 || wr.checked || !closed(wr.done) {
			continue
		}
		wr.checked = true
		switch wr.errno {
		case unix.ENOLCK:
			w.stats.CapRefused++
		case 0, unix.ENOSPC:
		default:
			return fmt.Errorf("writer %d: the lock call = %v, want 0, ENOSPC or ENOLCK", wr.key(), wr.errno)
		}
	}
	return nil
}

// interrupt interrupts a waiting request, which must then return unless a
// slice took its lock, or a writer, which changes nothing: neither its
// writeback nor its lock call waits for an interrupt.
func (w *wbRun) interrupt() (check func() error) {
	var waiting []*wbWaiter
	for _, owner := range slices.Sorted(maps.Keys(w.waiters)) {
		if !closed(w.waiters[owner].done) {
			waiting = append(waiting, w.waiters[owner])
		}
	}
	if len(waiting) == 0 || w.r.IntN(3) == 0 {
		w.order[w.r.IntN(len(w.order))].stop()
		return nil
	}
	wt := waiting[w.r.IntN(len(waiting))]
	wt.stop()
	wt.stopped = true
	w.stats.Interrupted++
	return func() error {
		if !wt.granted && !withinBound(func() bool { return closed(wt.done) }) {
			return fmt.Errorf("an interrupted waiting lock request did not return within %v", wbBound)
		}
		return nil
	}
}

func (w *wbRun) step(i int) error {
	var idle []*wbWriter
	for _, wr := range w.order {
		if wr.started == 0 {
			idle = append(idle, wr)
		}
	}
	var check func() error
	switch a := w.r.IntN(11); {
	case a < 2 && len(idle) > 0:
		w.start(idle[w.r.IntN(len(idle))])
	case a < 5:
		check = w.answerHeld()
	case a < 7:
		w.ordinary()
	case a < 8:
		w.waiter(i)
	case a < 9:
		check = w.interrupt()
	case a < 10:
		w.ownWrite()
	case w.out() <= otherCalls-5:
		if err := w.probe(i); err != nil {
			return err
		}
	}
	if err := w.quiet(); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return w.returned()
}

func writeBackRun(t *testing.T, seed uint64, stats *wbStats) (err error) {
	w := &wbRun{t: t, r: rand.New(rand.NewPCG(seed, seed)), backs: map[uint64][]*wbBack{}, fileBacks: map[uint64][]*wbBack{},
		sameFile: map[uint64]int{}, reduced: map[uint64]int{},
		writers: map[uint64]*wbWriter{}, waiters: map[uint64]*wbWaiter{}, plain: map[uint64]chan struct{}{}, stats: stats}
	w.f, _ = lockMount(t, w.answer)
	w.f.fsys.writeBack = w.writeBack
	if w.r.IntN(2) == 0 {
		stats.Capped++
		w.f.fsys.writingBack = make(chan struct{}, 1+w.r.IntN(4))
	}
	w.files = []*file{w.f}
	step := 0
	defer func() {
		if err != nil {
			err = fmt.Errorf("seed %d step %d: %w", seed, step, err)
		}
	}()
	for i := range 2 + w.r.IntN(19) {
		w.newWriter(i)
	}
	if w.r.IntN(2) == 0 {
		stats.SlotsFull++
		for range otherCalls {
			w.ordinary()
		}
		for _, wr := range w.order {
			w.start(wr)
		}
	}
	for step = 1; step <= 100; step++ {
		if err = w.step(step); err != nil {
			return err
		}
		w.mu.Lock()
		v := w.violation
		w.mu.Unlock()
		if v != "" {
			return fmt.Errorf("%s", v)
		}
	}
	return w.drain()
}

// drain starts every writer and answers every held call with success
// until every call returned, then checks each writer's result.
func (w *wbRun) drain() error {
	for _, wr := range w.order {
		if wr.started == 0 {
			w.start(wr)
		}
	}
	if err := w.quiet(); err != nil {
		return fmt.Errorf("drain: %w", err)
	}
	for w.out() > 0 {
		c := w.pick()
		if c == nil {
			return fmt.Errorf("drain: %d calls out, none held by the service", w.out())
		}
		switch {
		case c.launder:
			w.stats.Late++
			w.answerLaunder(c, 0)
		case c.method == "slice":
			w.waiters[c.owner].granted = true
			c.answer <- 0
		default:
			c.answer <- 0
		}
		if err := w.quiet(); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
	}
	if err := w.returned(); err != nil {
		return fmt.Errorf("drain: %w", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.violation != "" {
		return fmt.Errorf("drain: %s", w.violation)
	}
	for _, wr := range w.order {
		if err := w.ended(wr); err != nil {
			return fmt.Errorf("drain: writer %d: %w", wr.key(), err)
		}
	}
	return nil
}

// ended checks a writer that returned: past the cap it had no writeback
// and kept its lock; with a failed writeback Write of its file during its
// writeback it kept its lock; else it sent one lock call after one
// writeback.
func (w *wbRun) ended(wr *wbWriter) error {
	key := wr.key()
	backs := w.backs[key]
	held := wr.f.believesFlock()
	if !wr.flock {
		held = wr.f.believes(key)
	}
	exclusive := slices.ContainsFunc(held, func(g lockRange) bool { return g.typ == unix.F_WRLCK })
	switch {
	case wr.errno == unix.ENOLCK:
		if len(backs) != 0 || w.reduced[key] != 0 || !exclusive {
			return fmt.Errorf("refused past the cap after %d writebacks, %d sent, exclusive held %v; want none, none, held", len(backs), w.reduced[key], exclusive)
		}
		return nil
	case len(backs) != 1:
		return fmt.Errorf("the lock call = %v after %d writebacks, want one", wr.errno, len(backs))
	}
	own := backs[0]
	failed := slices.ContainsFunc(w.fileBacks[wr.host()], func(b *wbBack) bool { return b.errno != 0 && b.end > wr.started })
	switch {
	case own.errno != 0 && wr.errno != unix.ENOSPC:
		return fmt.Errorf("its writeback's Write failed, the lock call = %v; want ENOSPC", wr.errno)
	case wr.errno == unix.ENOSPC && (!failed || w.reduced[key] != 0 || !exclusive):
		return fmt.Errorf("the lock call = ENOSPC, a writeback Write of the file failed during it %v, %d sent, exclusive held %v; want true, none sent, held", failed, w.reduced[key], exclusive)
	case wr.errno == 0 && w.reduced[key] != 1:
		return fmt.Errorf("the lock call = 0, %d sent, want one", w.reduced[key])
	}
	return nil
}
