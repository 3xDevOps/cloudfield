package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// The simulated host is sized like the production one that filled three
// times in a day: a 629 GB data filesystem and 70 to 80 launches a day, with
// the sizes per session measured there.
const (
	simGiB          = uint64(1) << 30
	simDiskBytes    = 586 * simGiB
	simLaunchesADay = 75
	simLoadDays     = 3
	simQuietDays    = 3
	// simBallast is what no session owns: images, the database, homes.
	simBallast     = 150 * simGiB
	simRootDisk    = 64 << 20
	simCache       = 1400 << 20
	simScratch     = 550 << 20
	simMemory      = 716 << 20
	simScratchDisk = 32 * simGiB
	// simWriteRate is what a busy agent writes between two disk guard checks.
	simWriteRate = 2 * simGiB
	// simFinishedAfter is how long a subsession that reported success keeps
	// its sandbox with nobody using it.
	simFinishedAfter = DefaultRunReleaseAfter
)

// simDisk is the data filesystem: its free space is its size less what the
// sparse files under dir hold, so writing and unlinking a fixture file moves
// it. A write that does not fit fills the filesystem and fails.
type simDisk struct {
	dir     string
	reserve uint64
	day     func() float64

	mu sync.Mutex
	// used is what the files hold: a write adds what it wrote, and an unlink
	// takes what a walk of the unlinked files finds.
	used uint64
	// below counts the writes that left less than the reserve free.
	below  int
	lowest simWrite
}

type simWrite struct {
	path string
	free uint64
	day  float64
}

func (d *simDisk) usage() disk.Usage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return disk.Usage{TotalBytes: simDiskBytes, UsedBytes: d.used, FreeBytes: simDiskBytes - d.used}
}

func (d *simDisk) write(name string, n uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	path := filepath.Join(d.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	wrote := min(n, simDiskBytes-d.used)
	info, err := f.Stat()
	if err == nil {
		err = f.Truncate(info.Size() + int64(wrote))
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	d.used += wrote
	left := simWrite{path: name, free: simDiskBytes - d.used, day: d.day()}
	if wrote > 0 && left.free < d.reserve {
		if d.below == 0 || left.free < d.lowest.free {
			d.lowest = left
		}
		d.below++
	}
	if wrote < n {
		return fmt.Errorf("write %s: %w", name, syscall.ENOSPC)
	}
	return nil
}

func (d *simDisk) unlink(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	path := filepath.Join(d.dir, name)
	err := filepath.WalkDir(path, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			d.used -= uint64(info.Size())
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("simulated filesystem: %w", err)
	}
	return os.RemoveAll(path)
}

func (d *simDisk) writesBelow() (n int, lowest simWrite) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.below, d.lowest
}

func (d *simDisk) size(name string) uint64 {
	info, err := os.Stat(filepath.Join(d.dir, name))
	if err != nil {
		return 0
	}
	return uint64(info.Size())
}

// ladderRead is one measurement of the filesystem by the reclaim ladder: the
// free space, how many runtime calls and writes outside it had changed the
// host by then, whether it followed a step, which a closure measures, and
// whether the pass is the disk guard's lossless one.
type ladderRead struct {
	at      time.Time
	free    uint64
	changes int
	step    bool
	guard   bool
}

// diskVMs is checkoutVMs with each VM's disks and saved memory as files on
// the simulated filesystem, which a destroy, a stop or a restore unlinks. It
// records what the reclaim ladder measured and called.
type diskVMs struct {
	*checkoutVMs
	disk *simDisk
	git  *fakeGit
	now  func() time.Time

	mu      sync.Mutex
	changes int
	reads   []ladderRead
	// ran are the runtime calls the reclaim ladder made that are no release,
	// published its captures and publishes, and released its releases.
	ran, published []string
	released       int
	held           []runtime.ID
	// lost are the sandboxes destroyed with work never committed and published.
	lost []string
}

func vmFile(id runtime.ID, file string) string { return filepath.Join("vms", string(id), file) }

// called is a runtime call. One the reclaim ladder makes is no change to
// the host: what a pass frees is what it changed.
func (r *diskVMs) called(call string, id runtime.ID, release bool) {
	calls := &r.ran
	if release {
		calls = nil
	}
	if !r.byReclaimLadder(calls, fmt.Sprintf("%s of %s", call, id)) {
		r.mu.Lock()
		r.changes++
		r.mu.Unlock()
	}
}

// byReclaimLadder adds a call the ladder made to calls, or to its releases.
func (r *diskVMs) byReclaimLadder(calls *[]string, call string) bool {
	ladder, _, _ := underReclaimLadder()
	if !ladder {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if calls == nil {
		r.released++
	} else {
		*calls = append(*calls, call)
	}
	return true
}

func underReclaimLadder() (ladder, closure, guard bool) {
	pcs := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pcs[:goruntime.Callers(2, pcs)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, ".reclaimDiskLocked") {
			caller, _ := frames.Next()
			return true, closure, strings.HasSuffix(caller.Function, ".guardVMDisks")
		}
		closure = closure || strings.Contains(frame.Function, ".reclaimDiskLocked.func")
		if !more {
			return false, false, false
		}
	}
}

func (r *diskVMs) usage(string) (disk.Usage, error) {
	u := r.disk.usage()
	if ladder, step, guard := underReclaimLadder(); ladder {
		r.mu.Lock()
		r.reads = append(r.reads, ladderRead{at: r.now(), free: u.FreeBytes, changes: r.changes, step: step, guard: guard})
		r.mu.Unlock()
	}
	return u, nil
}

// ladder reads the measurements as passes, each a measurement and those
// after its steps. asked is how often the ladder measured again within
// reclaimSweepEvery of the start of a pass that freed nothing, with nothing
// changed and no more free, and repeats are the passes it then started. A
// pass after the disk guard's goes past where the guard's stops, so it
// repeats none.
func (r *diskVMs) ladder(began time.Time) (passes, asked int, repeats []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var start, prev ladderRead
	var after uint64
	spent := func(read ladderRead) bool {
		return passes > 0 && (read.guard || !start.guard) && after <= start.free && read.changes == start.changes && read.free <= start.free && read.at.Sub(start.at) < reclaimSweepEvery
	}
	for _, read := range r.reads {
		switch {
		case !read.step:
			if spent(read) {
				asked++
			}
		case prev.step:
			after = read.free
		default:
			if spent(prev) {
				repeats = append(repeats, fmt.Sprintf("day %.2f: a pass started with %d free bytes, %s after one that started with %d and freed nothing, with no session launched, closed, slept, woken, stopped or removed and no guest write between them",
					prev.at.Sub(began).Hours()/24, prev.free, prev.at.Sub(start.at), start.free))
			}
			start, after = prev, read.free
			passes++
		}
		prev = read
	}
	return passes, asked, repeats
}

type ladderGit struct {
	*vmCheckoutGit
	vms *diskVMs
}

func (g ladderGit) PublishRunBranch(ctx context.Context, run domain.RunID) (string, error) {
	g.vms.byReclaimLadder(&g.vms.published, "publish of the branch of "+string(run))
	return g.vmCheckoutGit.PublishRunBranch(ctx, run)
}

// ladderEvidence records the ladder's captures of evidence not stored yet.
type ladderEvidence struct {
	*schedulerEvidenceCapture
	vms *diskVMs
}

func (f ladderEvidence) record(req evidence.Request) {
	f.mu.Lock()
	stored := f.durable[req.IdempotencyKey]
	f.mu.Unlock()
	if !stored {
		f.vms.byReclaimLadder(&f.vms.published, "evidence capture "+req.IdempotencyKey)
	}
}

func (f ladderEvidence) Capture(ctx context.Context, req evidence.Request) (protocol.EvidencePacket, error) {
	f.record(req)
	return f.schedulerEvidenceCapture.Capture(ctx, req)
}

func (f ladderEvidence) CaptureBeforeCleanup(ctx context.Context, req evidence.Request, cleanup func(context.Context) error) (protocol.EvidencePacket, error) {
	f.record(req)
	return f.schedulerEvidenceCapture.CaptureBeforeCleanup(ctx, req, cleanup)
}

func (r *diskVMs) Create(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	id, err := r.checkoutVMs.Create(ctx, spec)
	if err != nil {
		return "", err
	}
	r.called("create", id, false)
	if err = r.disk.write(vmFile(id, "root.img"), simRootDisk); err != nil {
		return "", errors.Join(err, r.checkoutVMs.Destroy(ctx, id), r.disk.unlink(vmFile(id, "")))
	}
	return id, nil
}

func (r *diskVMs) Start(ctx context.Context, id runtime.ID) error {
	r.called("start", id, false)
	if err := r.checkoutVMs.Start(ctx, id); err != nil {
		return err
	}
	r.setDown(id, false)
	return nil
}

func (r *diskVMs) Commit(ctx context.Context, id runtime.ID, tag string, labels map[string]string) error {
	r.called("commit to an image", id, false)
	return r.checkoutVMs.Commit(ctx, id, tag, labels)
}

func (r *diskVMs) Save(ctx context.Context, id runtime.ID) error {
	r.called("save", id, false)
	err := r.disk.write(vmFile(id, "memory"), simMemory)
	if err == nil {
		err = r.checkoutVMs.Save(ctx, id)
	}
	if err != nil {
		return errors.Join(err, r.disk.unlink(vmFile(id, "memory")))
	}
	return nil
}

func (r *diskVMs) Restore(ctx context.Context, id runtime.ID) error {
	r.called("restore", id, false)
	if err := r.checkoutVMs.Restore(ctx, id); err != nil {
		return err
	}
	return r.disk.unlink(vmFile(id, "memory"))
}

func (r *diskVMs) BootForCapture(ctx context.Context, id runtime.ID) error {
	r.called("boot for capture", id, false)
	if err := r.checkoutVMs.BootForCapture(ctx, id); err != nil {
		return err
	}
	return r.disk.unlink(vmFile(id, "memory"))
}

func (r *diskVMs) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	r.called("stop", id, true)
	if err := r.checkoutVMs.Stop(ctx, id, grace); err != nil {
		return err
	}
	return r.disk.unlink(vmFile(id, "memory"))
}

func (r *diskVMs) Destroy(ctx context.Context, id runtime.ID) error {
	r.called("destroy", id, true)
	if c, err := r.get(id); err == nil {
		run := domain.RunID(c.spec.Name)
		if len(r.git.commitsFor(run)) == 0 || r.git.publishedCount(run) == 0 {
			r.mu.Lock()
			r.lost = append(r.lost, fmt.Sprintf("the sandbox of %s, holding %d bytes", run, r.diskBytes(id)))
			r.mu.Unlock()
		}
	}
	if err := r.checkoutVMs.Destroy(ctx, id); err != nil {
		return err
	}
	return r.disk.unlink(vmFile(id, ""))
}

func (r *diskVMs) SavedMemory(_ context.Context, id runtime.ID) (uint64, error) {
	return r.disk.size(vmFile(id, "memory")), nil
}

func (r *diskVMs) MemoryUse(context.Context) (map[runtime.ID]uint64, error) {
	r.fakeRuntime.mu.Lock()
	defer r.fakeRuntime.mu.Unlock()
	use := map[runtime.ID]uint64{}
	for id, c := range r.containers {
		if state := c.currentState(); state == "running" || state == "paused" {
			use[id] = simMemory
		}
	}
	return use, nil
}

func (r *diskVMs) diskBytes(id runtime.ID) uint64 {
	return r.disk.size(vmFile(id, "root.img")) + r.disk.size(vmFile(id, "cache.img")) + r.disk.size(vmFile(id, "scratch.img"))
}

func (r *diskVMs) DiskUse(context.Context) (map[runtime.ID]runtime.DiskParts, error) {
	r.fakeRuntime.mu.Lock()
	defer r.fakeRuntime.mu.Unlock()
	use := map[runtime.ID]runtime.DiskParts{}
	for id := range r.containers {
		use[id] = runtime.DiskParts{Data: int64(r.diskBytes(id))}
	}
	return use, nil
}

func (r *diskVMs) HoldDisks(_ context.Context, id runtime.ID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held = append(r.held, id)
	return nil
}

func (r *diskVMs) takeHeld() []runtime.ID {
	r.mu.Lock()
	defer r.mu.Unlock()
	held := r.held
	r.held = nil
	return held
}

func (r *diskVMs) recorded() (released int, ran, published, lost []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.released, slices.Clone(r.ran), slices.Clone(r.published), slices.Clone(r.lost)
}

func (r *diskVMs) SweepImages() error { return nil }

func (r *diskVMs) DropKeptCheckoutDisks() error { return r.disk.unlink("kept-checkouts") }

// write is an agent's write to its VM's disk, or growth no session owns.
func (r *diskVMs) write(name string, n uint64) error {
	r.mu.Lock()
	r.changes++
	r.mu.Unlock()
	return r.disk.write(name, n)
}

type simSession struct {
	run domain.RunID
	cid runtime.ID
	// scratch is what the agent wrote to its scratch disk, reported when a
	// subsession reported success, and used when its agent last worked, on
	// the scenario's clock.
	scratch  uint64
	reported time.Time
	used     time.Time
}

// fullDiskHost drives the scheduler as its supervisor loop, its disk guard
// and its hourly sweeps do, on a clock only the scenario moves. Nobody
// closes, deletes, resumes or relaunches a session to make room.
type fullDiskHost struct {
	t       *testing.T
	e       *testEnv
	vms     *diskVMs
	disk    *simDisk
	git     *vmCheckoutGit
	capture *schedulerEvidenceCapture
	now     func() time.Time
	advance func(time.Duration)
	began   time.Time
	reserve uint64

	sessions []*simSession
	asleep   map[domain.RunID]time.Time
	checks   int
	launched int
	refused  []string
	// pausedForReleasable are the guard's holds while subsessions that
	// reported success simFinishedAfter before still held sandboxes.
	pausedForReleasable []string
	holds               int
	scratchLost         []string

	stuck      *simSession
	stuckCause error

	mu         sync.Mutex
	busy       map[runtime.ID]bool
	stuckNotes []string
}

func newFullDiskHost(t *testing.T) *fullDiskHost {
	t.Helper()
	clock, advance := movableClock()
	h := &fullDiskHost{t: t, now: clock, advance: advance, began: clock(), asleep: map[domain.RunID]time.Time{}, busy: map[runtime.ID]bool{}}
	h.reserve = disk.Reserve(simDiskBytes, 0)
	h.disk = &simDisk{dir: t.TempDir(), reserve: h.reserve, day: h.day}
	for file, n := range map[string]uint64{"ballast": simBallast, "kept-checkouts/a.img": simGiB, "kept-checkouts/b.img": simGiB} {
		if err := h.disk.write(file, n); err != nil {
			t.Fatal(err)
		}
	}
	h.e, _, h.git, h.capture = newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		cfg.sleepAnyAgent = true
		cfg.RunReleaseAfter = DefaultRunReleaseAfter
		git := cfg.Git.(*vmCheckoutGit)
		h.vms = &diskVMs{checkoutVMs: cfg.Runtime.(*checkoutVMs), disk: h.disk, git: git.fakeGit, now: clock}
		cfg.Runtime, cfg.Git, cfg.filesystemCapacity = h.vms, ladderGit{git, h.vms}, h.vms.usage
	})
	h.e.sched.UseEvidence(ladderEvidence{h.capture, h.vms})
	// A server with session VMs keeps at least disk.SaveBand's 4 GiB above
	// the reserve for saving their memory: the disk guard pauses a session
	// filling the disk at that growth line, not at the reserve.
	useLedger(h.e.sched, 4<<30)
	h.e.rt.mu.Lock()
	h.e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if slices.Contains(argv, guestCPUScript) && h.busy[id] {
			return 0, "150\n", nil
		}
		return 0, "0\n", nil
	}
	h.e.rt.mu.Unlock()
	return h
}

func (h *fullDiskHost) day() float64 { return h.now().Sub(h.began).Hours() / 24 }

func (h *fullDiskHost) free() uint64 { return h.disk.usage().FreeBytes }

func (h *fullDiskHost) setBusy(id runtime.ID, busy bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy[id] = busy
}

// launch starts a session, as a subsession of parent when there is one, and
// waits for its task's turn. One admission refuses for disk starts nothing.
func (h *fullDiskHost) launch(parent *simSession, task string) *simSession {
	h.t.Helper()
	ctx := h.t.Context()
	h.launched++
	var opts domain.LaunchOptions
	if parent != nil {
		key := fmt.Sprintf("subsession %d", h.launched)
		reserved, _, err := h.e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: parent.run, RootRunID: parent.run, TreeKey: string(parent.run), WorkspaceID: h.e.ws.ID,
			OwnerID: h.e.member.ID, AccountID: h.e.member.ID, Harness: "fake", Mode: domain.LaunchACP,
			Purpose: key, Task: task, IdempotencyKey: key, RequestHash: key,
		})
		if err != nil {
			h.t.Fatal(err)
		}
		opts.ReservedRunID = reserved.RunID
	}
	run, err := h.e.sched.LaunchWithOptions(ctx, h.e.ws.ID, h.e.member.ID, h.e.member.ID, task, "fake", domain.LaunchACP, opts)
	if errors.Is(err, ErrDiskFull) {
		h.refused = append(h.refused, fmt.Sprintf("launch %d on day %.2f with %d free bytes: %v", h.launched, h.day(), h.free(), err))
		return nil
	}
	if err != nil {
		h.t.Fatalf("launch %d on day %.2f with %d free bytes: %v", h.launched, h.day(), h.free(), err)
	}
	h.e.opened(h.t, run.ID)
	waitItems(h.t, h.e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	s := &simSession{run: run.ID, cid: h.e.cid(h.t, run.ID), used: h.now()}
	h.sessions = append(h.sessions, s)
	return s
}

// work is the session's agent writing at simWriteRate until it is done, its
// scratch disk is full, the host refuses a write or the disk guard pauses it.
func (h *fullDiskHost) work(s *simSession, cache, scratch uint64) {
	h.t.Helper()
	h.setBusy(s.cid, true)
	defer func() {
		h.setBusy(s.cid, false)
		s.used = h.now()
	}()
	scratch = min(scratch, simScratchDisk-s.scratch)
	for cache+scratch > 0 && containerState(h.e.container(h.t, s.run)) == "running" {
		c := min(cache, simWriteRate)
		d := min(scratch, simWriteRate-c)
		err := errors.Join(h.vms.write(vmFile(s.cid, "cache.img"), c), h.vms.write(vmFile(s.cid, "scratch.img"), d))
		s.scratch = h.disk.size(vmFile(s.cid, "scratch.img"))
		if err != nil {
			if !errors.Is(err, syscall.ENOSPC) {
				h.t.Fatal(err)
			}
			break
		}
		cache, scratch = cache-c, scratch-d
		h.check()
	}
}

// check is one disk guard check, and every sixth a supervisor loop turn.
func (h *fullDiskHost) check() {
	h.t.Helper()
	h.advance(vmDiskCheck)
	h.guard()
	if h.checks++; h.checks%6 == 0 {
		h.sweep()
	}
}

func (h *fullDiskHost) guard() {
	h.t.Helper()
	h.e.sched.guardVMDisks(h.t.Context())
	for _, id := range h.vms.takeHeld() {
		h.holds++
		// Sleeping sessions' saved memory is not the guard's to take: the
		// session filling the disk is paused before another loses its
		// processes.
		_, finished := h.releasable()
		if finished == 0 {
			continue
		}
		free := h.free()
		h.pausedForReleasable = append(h.pausedForReleasable, fmt.Sprintf(
			"day %.2f: paused the session in %s with %d free bytes (reserve %d) while sandboxes of subsessions that reported success over %s before held %d bytes",
			h.day(), id, free, h.reserve, simFinishedAfter, finished))
	}
}

// releasable is what the server may release with nobody losing work: a
// sleeping session's saved memory, and the sandbox of a subsession whose
// reported success is simFinishedAfter old.
func (h *fullDiskHost) releasable() (memory, finished uint64) {
	s := h.e.sched
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range h.sessions {
		e := s.runs[sess.run]
		if e == nil || sess == h.stuck {
			continue
		}
		saved, _ := h.vms.SavedMemory(context.Background(), sess.cid)
		memory += saved
		if !sess.reported.IsZero() && h.now().Sub(sess.reported) >= simFinishedAfter {
			finished += h.vms.diskBytes(sess.cid)
		}
	}
	return memory, finished
}

// sweep is the supervisor loop's turns until the scenario's next: a reclaim
// pass, then the release passes, again for as long as one released a
// sandbox.
func (h *fullDiskHost) sweep() {
	h.t.Helper()
	s, ctx := h.e.sched, h.t.Context()
	h.sleepIdle()
	s.finishOverdueReports()
	s.sweepRetained(ctx)
	for released := true; released; released = h.release() {
		if s.reclaimMu.TryLock() {
			s.reclaimDiskLocked(ctx, "", false)
			s.reclaimMu.Unlock()
		}
	}
}

// release runs release passes, each release to its end, until one starts
// none, and reports whether one released a sandbox. Each session's last use,
// which the scheduler takes from the wall clock, is as long ago as on the
// scenario's clock; a busy agent's is now.
func (h *fullDiskHost) release() (released bool) {
	h.t.Helper()
	s := h.e.sched
	for {
		wall := time.Now().UTC()
		var job *supervised
		s.mu.Lock()
		h.mu.Lock()
		for _, sess := range h.sessions {
			if h.busy[sess.cid] {
				sess.used = h.now()
			}
			if e := s.runs[sess.run]; e != nil {
				e.lastUsed = wall.Add(-h.now().Sub(sess.used))
			}
		}
		h.mu.Unlock()
		s.mu.Unlock()
		s.releaseIdle(h.t.Context())
		s.mu.Lock()
		for _, e := range s.runs {
			if e.releasingLocked() && e.endDone != nil {
				job = e
			}
		}
		s.mu.Unlock()
		if job == nil {
			return released
		}
		waitFor(h.t, "the release to end", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return job.endDone == nil
		})
		s.mu.Lock()
		gone := job.gone
		s.mu.Unlock()
		if !gone {
			return released
		}
		released = true
	}
}

// sleepIdle runs the sleep sweep until every idle open session that has a
// sandbox is asleep or had its save fail, then puts each new sleep's time,
// which the scheduler takes from the wall clock, on the scenario's clock.
func (h *fullDiskHost) sleepIdle() {
	h.t.Helper()
	s := h.e.sched
	waitFor(h.t, "every idle session asleep", func() bool {
		began := time.Now().UTC()
		s.sleepIdle(h.t.Context())
		for wait := time.Now().Add(100 * time.Millisecond); ; time.Sleep(time.Millisecond) {
			if h.sleepsSettled(began) {
				return true
			}
			if !time.Now().Before(wait) {
				break
			}
		}
		// A sleep that still runs ends before the next sweep starts another.
		s.mu.Lock()
		entries := slices.Collect(maps.Values(s.runs))
		s.mu.Unlock()
		for _, e := range entries {
			e.lifecycleMu.Lock()
			e.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
		}
		return false
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.runs {
		switch {
		case e.asleepSince.IsZero():
			delete(h.asleep, id)
		case !e.asleepSince.Equal(h.asleep[id]):
			e.asleepSince = h.now().UTC()
			h.asleep[id] = e.asleepSince
		}
	}
}

func (h *fullDiskHost) sleepsSettled(since time.Time) bool {
	s := h.e.sched
	s.mu.Lock()
	defer s.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sess := range h.sessions {
		e := s.runs[sess.run]
		if e == nil {
			continue
		}
		// A sleep of a busy session ends at the CPU probe, before it is marked
		// asleep, so one still running holds no check up.
		if h.busy[sess.cid] {
			continue
		}
		if e.sleeping {
			return false
		}
		if e.status.Terminal() || e.paused || e.gone {
			continue
		}
		if e.asleepSince.IsZero() && e.saveFailedAt.Before(since) && e.saveRefusedAt.Before(since) {
			return false
		}
	}
	return true
}

// idle lets d pass with no agent writing.
func (h *fullDiskHost) idle(d, every time.Duration) {
	h.t.Helper()
	for end := h.now().Add(d); h.now().Before(end); {
		h.advance(min(every, end.Sub(h.now())))
		h.guard()
		h.sweep()
	}
}

func (h *fullDiskHost) reportSuccess(s *simSession) {
	h.t.Helper()
	if err := h.e.sched.FinishReported(h.t.Context(), s.run, "success-"+string(s.run), domain.RunCompleted, time.Now()); err != nil {
		h.t.Fatal(err)
	}
	waitFor(h.t, "the reported success shown", func() bool {
		row, err := h.e.db.GetRun(h.t.Context(), s.run)
		return err == nil && row.Activity == domain.ActivityFinished
	})
	s.reported = h.now()
}

func (h *fullDiskHost) closeAsOwner(s *simSession) {
	h.t.Helper()
	if err := h.e.sched.CloseRun(h.t.Context(), s.run, h.e.member.ID, domain.RunMerged); err != nil {
		h.t.Fatalf("close of %s on day %.2f with %d free bytes: %v", s.run, h.day(), h.free(), err)
	}
}

// closeUncapturable closes a session whose evidence capture always fails.
func (h *fullDiskHost) closeUncapturable(s *simSession) {
	h.t.Helper()
	h.stuck = s
	h.stuckCause = errors.New("evidence: retain git state: gitengine: capture evidence tree for session " + string(s.run) + ": guest: stage: read-only file system")
	h.capture.mu.Lock()
	h.capture.gitErr = func(run domain.RunID) error {
		if run == s.run {
			return h.stuckCause
		}
		return h.git.evidenceErr(run)
	}
	h.capture.mu.Unlock()
	sub, err := h.e.bus.Subscribe(h.t.Context(), events.SubscribeOptions{Filter: events.Filter{Workspace: h.e.ws.ID, Run: s.run}})
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = sub.Close() })
	go func() {
		for ev := range sub.Events() {
			if p, ok := ev.Payload.(events.TimelinePayload); ok && p.Kind == events.TimelineNote {
				h.mu.Lock()
				h.stuckNotes = append(h.stuckNotes, p.Message)
				h.mu.Unlock()
			}
		}
	}()
	if err = h.e.sched.CloseRun(h.t.Context(), s.run, h.e.member.ID, domain.RunMerged); err != nil {
		h.t.Fatalf("close of the session whose capture fails: %v", err)
	}
}

// openScratchKept records the open sessions that lost scratch with their
// sandbox kept: a release takes both.
func (h *fullDiskHost) openScratchKept() {
	h.t.Helper()
	for _, s := range h.sessions {
		row, err := h.e.db.GetRun(h.t.Context(), s.run)
		if err != nil {
			h.t.Fatal(err)
		}
		if got := h.disk.size(vmFile(s.cid, "scratch.img")); row.Status.Live() && row.SandboxReleasedAt == nil && got != s.scratch {
			h.scratchLost = append(h.scratchLost, fmt.Sprintf("day %.2f: open session %s wrote %d bytes of scratch and holds %d", h.day(), s.run, s.scratch, got))
		}
	}
}

// load is simLoadDays of the incident's launches: mostly a lead's
// subsessions, which report success and are left open.
func (h *fullDiskHost) load() {
	h.t.Helper()
	slot := 24 * time.Hour / simLaunchesADay
	var lead *simSession
	for day := range simLoadDays {
		for n := range simLaunchesADay {
			began := h.now()
			switch {
			case n == 0:
				if s := h.launch(nil, "lead"); s != nil {
					lead = s
					h.work(s, simCache, simScratch)
				}
			case day == 0 && n == 10:
				s := h.launch(nil, "guest disk goes read-only")
				h.work(s, simCache, simScratch)
				h.closeUncapturable(s)
			case day == 2 && n == 20:
				if s := h.launch(nil, "write scratch until refused"); s != nil {
					h.work(s, 0, simScratchDisk)
				}
			case n%8 == 3:
				if s := h.launch(nil, "closed by its owner"); s != nil {
					h.work(s, simCache, simScratch)
					h.closeAsOwner(s)
				}
			case n == 30 || n == 60:
				if s := h.launch(nil, "large cache and scratch"); s != nil {
					h.work(s, 8*simGiB, 4*simGiB)
				}
			case n == 40 || n == 50:
				if s := h.launch(nil, "keeps working"); s != nil {
					h.work(s, simCache, simScratch)
					h.setBusy(s.cid, true)
				}
			default:
				if s := h.launch(lead, "subsession"); s != nil {
					h.work(s, simCache, simScratch)
					h.reportSuccess(s)
				}
			}
			h.idle(slot-h.now().Sub(began), slot)
		}
		h.openScratchKept()
		h.log(fmt.Sprintf("day %d", day+1))
	}
}

// quiet is simQuietDays in which only the clock moves.
func (h *fullDiskHost) quiet() {
	h.t.Helper()
	h.mu.Lock()
	clear(h.busy)
	h.mu.Unlock()
	h.idle(simQuietDays*24*time.Hour, 6*time.Hour)
	h.openScratchKept()
	h.log(fmt.Sprintf("%d days after the last launch", simQuietDays))
}

// pinned is what no session owns growing into the floor's headroom, then a
// supervisor loop turn, until a turn frees nothing, then two more turns.
func (h *fullDiskHost) pinned() {
	h.t.Helper()
	turn := h.e.sched.cfg.PollInterval
	for freed := true; freed; {
		free, floor := h.free(), h.reserve+disk.ReclaimHeadroom/2
		if free > floor {
			if err := h.vms.write("ballast", free-floor); err != nil {
				h.t.Fatal(err)
			}
		}
		h.idle(turn, turn)
		freed = h.free() > min(free, floor)
	}
	h.idle(2*turn, turn)
	h.openScratchKept()
	h.log("with the host at its floor")
}

func (h *fullDiskHost) log(when string) {
	h.t.Helper()
	passes, asked, _ := h.vms.ladder(h.began)
	below, lowest := h.disk.writesBelow()
	h.t.Logf("%s: %d free bytes, %d launches of which %d refused for disk, %d ladder passes and %d more asked of a spent one, %d guard holds, %d writes below the reserve to %d free bytes",
		when, h.free(), h.launched, len(h.refused), passes, asked, h.holds, below, lowest.free)
}

func few(what []string) string {
	return fmt.Sprintf("%d, the first:\n%s", len(what), strings.Join(what[:min(len(what), 3)], "\n"))
}

// The host's disk stays clean with nobody acting, through the days a
// production host filled three times. Each subtest is one rule.
func TestAFullDiskRecoversWithNobodyActing(t *testing.T) {
	t.Parallel()
	h := newFullDiskHost(t)
	h.load()
	loaded := h.free()
	h.quiet()
	rested := h.disk.usage()
	memory, finished := h.releasable()
	_, _, published, _ := h.vms.recorded()
	h.pinned()
	floorMemory, floorFinished := h.releasable()
	passes, asked, repeats := h.vms.ladder(h.began)
	released, ran, _, lost := h.vms.recorded()
	below, lowest := h.disk.writesBelow()

	t.Run("free space never goes below the reserve", func(t *testing.T) {
		if below > 0 {
			t.Fatalf("free space never goes below the reserve of %d bytes: %d writes did; the lowest, %s on day %.2f, left %d free bytes", h.reserve, below, lowest.path, lowest.day, lowest.free)
		}
	})

	t.Run("no launch is refused for disk", func(t *testing.T) {
		if len(h.refused) > 0 {
			t.Fatalf("no launch is refused for disk: of %d launches, %s", h.launched, few(h.refused))
		}
	})

	t.Run("the disk guard pauses no working session while a finished subsession keeps its sandbox", func(t *testing.T) {
		if len(h.pausedForReleasable) > 0 {
			t.Fatalf("the disk guard pauses no working session while a subsession that reported success over %s before keeps its sandbox: of %d holds, %s", simFinishedAfter, h.holds, few(h.pausedForReleasable))
		}
	})

	t.Run("the reclaim ladder never repeats a pass that freed nothing", func(t *testing.T) {
		if asked == 0 {
			t.Fatalf("the reclaim ladder was never asked within %s of a pass that freed nothing, with nothing changed, in %d passes, so no pass could have repeated one", reclaimSweepEvery, passes)
		}
		if len(repeats) > 0 {
			t.Fatalf("the reclaim ladder never runs two passes in a row that free nothing without a change or %s between them: of %d passes, asked %d times after one that freed nothing, %s", reclaimSweepEvery, passes, asked, few(repeats))
		}
	})

	t.Run("no release step saves, boots or copies a sandbox", func(t *testing.T) {
		if released == 0 {
			t.Fatalf("the reclaim ladder released nothing in %d passes, so its releases were not checked", passes)
		}
		if len(ran) > 0 {
			t.Fatalf("a release only stops or removes, so it needs no disk, no boot and no person: the reclaim ladder's %d passes and %d releases made runtime calls that are no release: %s",
				passes, released, few(ran))
		}
	})

	t.Run("the host at its floor holds nothing the server could release", func(t *testing.T) {
		if floorMemory+floorFinished > 0 {
			t.Fatalf("at its floor the reclaim ladder releases all it may: with %d free bytes (reserve %d) the server still holds %d bytes of sleeping sessions' saved memory and %d in sandboxes of subsessions that reported success over %s before",
				h.free(), h.reserve, floorMemory, floorFinished, simFinishedAfter)
		}
	})

	t.Run("no release step above the floor captures or publishes", func(t *testing.T) {
		if len(published) > 0 {
			t.Fatalf("a release above the floor's headroom publishes nothing, so it needs no disk: until %d days after the last launch the reclaim ladder captured evidence that was not stored yet or published a branch: %s",
				simQuietDays, few(published))
		}
	})

	t.Run("the host frees space under its tight mark once the load stops", func(t *testing.T) {
		if finished > 0 || rested.FreeBytes <= loaded {
			t.Fatalf("after the load stops no subsession that reported success over %s before keeps its sandbox, and the host gains free space: %d days after the last launch %d bytes are free, against %d at the last launch, and such subsessions' sandboxes hold %d bytes",
				simFinishedAfter, simQuietDays, rested.FreeBytes, loaded, finished)
		}
		if mark := rested.TotalBytes / 100 * reclaimStartUsed; rested.UsedBytes >= mark {
			t.Fatalf("after the load stops the host is under its tight mark of %d%% used by itself: %d days after the last launch %d of %d bytes are used, %d over the mark, with %d bytes left of saved memory and %d in finished subsessions' sandboxes",
				reclaimStartUsed, simQuietDays, rested.UsedBytes, rested.TotalBytes, rested.UsedBytes-mark, memory, finished)
		}
	})

	t.Run("nothing irreplaceable is destroyed", func(t *testing.T) {
		if len(lost) > 0 {
			t.Errorf("committed work is never destroyed: the server removed sandboxes whose work was not committed and published: %s", few(lost))
		}
		if len(h.scratchLost) > 0 {
			t.Errorf("the scratch of an open session that keeps its sandbox is never taken: %s", few(h.scratchLost))
		}
		if h.e.rt.byName(string(h.stuck.run)) != nil {
			t.Errorf("a session that cannot be captured does not keep its sandbox: the VM of %s is still there", h.stuck.run)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if !slices.ContainsFunc(h.stuckNotes, func(note string) bool { return strings.Contains(note, h.stuckCause.Error()) }) {
			t.Errorf("the session that cannot be captured is marked with its real error %q; its notes: %q", h.stuckCause, h.stuckNotes)
		}
	})
}
