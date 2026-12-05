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

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// TestLockCallWriteBackStress is TestLockTableStress's sibling for the lock
// calls above the table: with the same seeds (LOCKTABLE_STRESS_SEED,
// LOCKTABLE_STRESS_SEEDS), writers each hold a write lock or an exclusive
// flock on a file of their own and give it up (unlock, downgrade, the
// first step of a blocking conversion) while the fake service answers
// their writeback's Write at once, at a later step, only at the end, or
// with ENOSPC; meanwhile reads and writes the service holds, waiting lock
// requests and their interrupts, and stats and lock calls of the same and
// other files; on half the seeds every writer starts at once with every
// other-call slot taken by held reads. After every step, once each call is
// either answered or held by the service, it checks that a lock call
// giving up exclusive coverage reached the service only after a writeback
// that began after the take had ended, never after that writeback's Write
// failed, and that whatever the step released returned. At the end every
// call must return, each writer with 0 or the Write's errno.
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

// wbStats counts what the seeds exercised: seeds with every slot taken,
// writers, writeback Writes answered ENOSPC and only at the end, interrupts
// of waiting requests, probes, and the most writebacks waiting at once.
type wbStats struct {
	SlotsFull, Writers, Failed, Late, Interrupted, Probes, MostWaiting int
}

// wbBound bounds a step: the calls it released return within it, and each
// other call is held by the service within it.
const wbBound = 5 * time.Second

// heldCall is a call the fake service holds until the run answers it: a
// Read, a Write (launder: a writeback's) or a waiting lock slice. key names
// the caller of a Read or a plain Write, owner that of a slice.
type heldCall struct {
	method  string
	node    uint64
	launder bool
	key     uint64
	owner   uint64
	answer  chan syscall.Errno
}

type wbWriter struct {
	f      *file
	flock  bool
	reduce func(ctx context.Context) syscall.Errno
	ctx    context.Context
	stop   func()
	// taken is the clock once the take returned; errno is reduce's result
	// once done is closed.
	taken   uint64
	started bool
	errno   syscall.Errno
	done    chan struct{}
}

// wbBack is one writeback of a writer's file: the clock at its start and
// end, and its Write's errno.
type wbBack struct {
	start, end uint64
	errno      syscall.Errno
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

	mu        sync.Mutex
	held      []*heldCall
	backs     map[uint64][]wbBack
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
// writeback of its file began after the take, and the last one ended
// before the call and its Write did not fail.
func (w *wbRun) sent(req *guestpb.HomeLockRequest) {
	host := req.GetHandle().GetNode()
	wr := w.writers[host]
	if wr == nil || req.GetType() == unix.F_WRLCK || !req.GetFlock() && req.GetOwner() != host {
		return
	}
	now := w.clock.Add(1)
	w.mu.Lock()
	w.reduced[host]++
	backs := slices.Clone(w.backs[host])
	w.mu.Unlock()
	switch {
	case !slices.ContainsFunc(backs, func(b wbBack) bool { return b.start > wr.taken }):
		w.fail("file %d: a lock call giving up exclusive coverage was sent with no writeback since the take", host)
	case backs[len(backs)-1].end == 0 || backs[len(backs)-1].end > now:
		w.fail("file %d: a lock call giving up exclusive coverage was sent before its writeback ended", host)
	case backs[len(backs)-1].errno != 0:
		w.fail("file %d: a lock call giving up exclusive coverage was sent after its writeback's Write failed (%v)", host, backs[len(backs)-1].errno)
	}
}

// writeBack stands for NotifyContent: the kernel writes the dirty page
// back through a writable handle, as a Write request of its own, and waits
// for its answer; a failed Write does not fail it.
func (w *wbRun) writeBack(i *fs.Inode) syscall.Errno {
	n := i.Operations().(*node)
	n.mu.Lock()
	host := n.opened.node
	n.mu.Unlock()
	w.mu.Lock()
	k := len(w.backs[host])
	w.backs[host] = append(w.backs[host], wbBack{start: w.clock.Add(1)})
	w.waiting++
	w.stats.MostWaiting = max(w.stats.MostWaiting, w.waiting)
	w.mu.Unlock()
	done := make(chan syscall.Errno, 1)
	go func() {
		ctx, _ := fuseCtx()
		_, errno := w.writers[host].f.Write(ctx, []byte("launder"), 0)
		done <- errno
	}()
	errno := <-done
	w.mu.Lock()
	w.backs[host][k].end, w.backs[host][k].errno = w.clock.Add(1), errno
	w.waiting--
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

// newWriter adds a file and a writer that holds it exclusive, and a
// second handle of the file for other calls.
func (w *wbRun) newWriter(i int) {
	host := uint64(100 + i)
	_, parent := w.f.inode.Parent()
	n := &node{fsys: w.f.fsys, share: 0, opened: version{node: host}}
	parent.AddChild("w"+strconv.Itoa(i), parent.NewPersistentInode(w.t.Context(), n, fs.StableAttr{Mode: syscall.S_IFREG, Ino: ino(0, host)}), false)
	f := w.handle(n, host)
	wr := &wbWriter{f: f, flock: w.r.IntN(2) == 0, done: make(chan struct{})}
	wr.ctx, wr.stop = fuseCtx()
	var take syscall.Errno
	if wr.flock {
		take = f.Setlk(wr.ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK)
		typ := []uint32{unix.F_RDLCK, unix.F_UNLCK}[w.r.IntN(2)]
		wr.reduce = func(ctx context.Context) syscall.Errno { return f.Setlkw(ctx, 0, flockOf(typ), fuse.FUSE_LK_FLOCK) }
	} else {
		take = f.Setlk(wr.ctx, host, write(0, 99), 0)
		lk := []*fuse.FileLock{unlock(0, 99), unlock(50, 59), read(0, 99), read(10, 10)}[w.r.IntN(4)]
		wait := w.r.IntN(2) == 0 && lk.Typ == unix.F_UNLCK
		wr.reduce = func(ctx context.Context) syscall.Errno {
			if wait {
				return f.Setlkw(ctx, host, lk, 0)
			}
			return f.Setlk(ctx, host, lk, 0)
		}
	}
	if take != 0 {
		w.t.Fatalf("writer %d's take = %v", i, take)
	}
	wr.taken = w.clock.Add(1)
	w.writers[host] = wr
	w.order = append(w.order, wr)
	w.files = append(w.files, f, w.handle(n, 1000+host))
	w.stats.Writers++
}

func (w *wbRun) start(wr *wbWriter) {
	wr.started = true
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
		if wr.started {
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
		c.answer <- errno
		return func() error {
			if !withinBound(func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return w.backs[c.node][len(w.backs[c.node])-1].end != 0
			}) {
				return fmt.Errorf("file %d: the writeback did not end within %v of its Write's answer", c.node, wbBound)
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
		if !wr.started {
			idle = append(idle, wr)
		}
	}
	var check func() error
	switch a := w.r.IntN(10); {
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
	case w.out() <= otherCalls-5:
		if err := w.probe(i); err != nil {
			return err
		}
	}
	if err := w.quiet(); err != nil {
		return err
	}
	if check != nil {
		return check()
	}
	return nil
}

func writeBackRun(t *testing.T, seed uint64, stats *wbStats) (err error) {
	w := &wbRun{t: t, r: rand.New(rand.NewPCG(seed, seed)), backs: map[uint64][]wbBack{}, reduced: map[uint64]int{},
		writers: map[uint64]*wbWriter{}, waiters: map[uint64]*wbWaiter{}, plain: map[uint64]chan struct{}{}, stats: stats}
	w.f, _ = lockMount(t, w.answer)
	w.f.fsys.writeBack = w.writeBack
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
		if !wr.started {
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
		case c.method == "slice":
			w.waiters[c.owner].granted = true
		}
		c.answer <- 0
		if err := w.quiet(); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.violation != "" {
		return fmt.Errorf("drain: %s", w.violation)
	}
	for _, wr := range w.order {
		host := wr.f.handle.GetNode()
		backs := w.backs[host]
		failed := len(backs) > 0 && backs[len(backs)-1].errno != 0
		held := wr.f.believesFlock()
		if !wr.flock {
			held = wr.f.believes(host)
		}
		exclusive := slices.ContainsFunc(held, func(g lockRange) bool { return g.typ == unix.F_WRLCK })
		switch {
		case failed && (wr.errno != unix.ENOSPC || w.reduced[host] != 0 || !exclusive):
			return fmt.Errorf("drain: file %d: its writeback's Write failed, the lock call = %v, %d sent, exclusive held %v; want ENOSPC, none sent, held", host, wr.errno, w.reduced[host], exclusive)
		case !failed && (wr.errno != 0 || w.reduced[host] != 1 || len(backs) == 0):
			return fmt.Errorf("drain: file %d: the lock call = %v, %d sent, %d writebacks; want 0, one sent after a writeback", host, wr.errno, w.reduced[host], len(backs))
		}
	}
	return nil
}
