package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/bits"
	"slices"
	"sort"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// reclaimStartUsed and reclaimTargetUsed are the percentages of a filesystem
// in use at which the tight sweep starts and down to which it frees, at most
// every reclaimSweepEvery. A pass that left the filesystem short is not
// repeated sooner either, unless what it read of the sessions changed.
const (
	reclaimStartUsed  = 85
	reclaimTargetUsed = 80
	reclaimSweepEvery = 5 * time.Minute
)

// reclaimRun is what the ladder below the reclaim line reads of one session: its
// sandbox, whether a pass may free its saved memory, and whether diskShares
// lets a pass take that memory or its sleeping sandbox.
type reclaimRun struct {
	sandbox  runtime.ID
	saved    bool
	eligible bool
}

// reclaimPass is what the ladder below the floor reads as a pass starts:
// every session, the running environment terminals and the member whose
// terminal the pass keeps. Two passes that read the same have the same
// things to free. at is when a pass that left the filesystem short ended,
// releasing marks one that ended by marking a sandbox due for release, and
// lossless one that stopped where a lossless pass does.
type reclaimPass struct {
	runs      map[domain.RunID]reclaimRun
	terminals map[domain.MemberID]runtime.ID
	keep      domain.MemberID
	at        time.Time
	releasing bool
	lossless  bool
}

// reclaimDisk waits for any running pass, then runs one unless a pass
// already found nothing more to free. keep names a member whose kept
// terminal is being opened, which the pass must not remove.
func (s *Scheduler) reclaimDisk(ctx context.Context, keep domain.MemberID) {
	s.reclaimMu.Lock()
	defer s.reclaimMu.Unlock()
	s.reclaimDiskLocked(ctx, keep, false)
}

// reclaimDiskLocked starts once a measured filesystem is reclaimStartUsed
// full or below its reclaim line (disk.Lines). Its tight sweep frees what
// nobody loses, unused images, caches past their budget or age and scratch,
// then the checkout disks kept for the next launch, until every filesystem
// is down to reclaimTargetUsed. Below the reclaim line it then frees every
// cache, then what open sessions and members would lose, and stops as soon
// as the filesystem is back at that line. Still short, it marks one
// sleeping sandbox due for release, which saves its session's work and
// removes it off the pass. The tight sweep only removes: it saves, boots
// and captures nothing, so freeing space there needs none. The caller holds
// reclaimMu.
//
// A pass that reached the end of that ladder with the filesystem still short
// is spent: a request that reads what it read returns at once, so refused
// launches and wakes share one pass instead of each running their own, and
// sandboxes are released one at a time.
//
// A lossless pass, the disk guard's, stops before the first step a session
// or member loses by: it frees spares, what the tight sweep frees, the kept
// checkout disks and the ends that can run. Its spent pass spends only
// lossless ones.
func (s *Scheduler) reclaimDiskLocked(ctx context.Context, keep domain.MemberID, lossless bool) {
	if s.cfg.MinFreeBytes < 0 || ctx.Err() != nil {
		return
	}
	level, ok := s.reclaimLevel(ctx, reclaimStartUsed)
	if !ok || !level.short {
		return
	}
	// recovered re-measures after a step against used and logs the change.
	recovered := func(step string, used uint64) bool {
		after, measured := s.reclaimLevel(ctx, used)
		slog.Info("scheduler: disk reclaim", "step", step, "free_before", level.free, "free_after", after.free)
		level = after
		return !measured || !level.short || ctx.Err() != nil
	}
	// Short of the reclaim line, spares go before anything a member's session
	// holds.
	if level.low && s.dropSpares(ctx, true, nil) && recovered("spare sessions", 100) {
		return
	}
	swept := false
	if now := s.cfg.Now(); now.Sub(s.reclaimSweptAt) >= reclaimSweepEvery {
		s.reclaimSweptAt, swept = now, true
		tight := func(step string) bool { return recovered(step, reclaimTargetUsed) }
		s.sweepCaches(ctx, false)
		s.sweepScratch(ctx)
		if tight("unused images, old caches and scratch") || s.reclaimKeptDisks(level, tight) {
			return
		}
	}
	if !level.low {
		return
	}
	s.mu.Lock()
	shares := s.diskSharesLocked()
	pass := reclaimPass{
		runs:      make(map[domain.RunID]reclaimRun, len(s.runs)),
		terminals: make(map[domain.MemberID]runtime.ID, len(s.terminals)),
		keep:      keep,
	}
	now, ends := s.cfg.Now(), false
	for id, e := range s.runs {
		saved := s.savedLocked(e)
		pass.runs[id] = reclaimRun{sandbox: e.containerID, saved: saved, eligible: (saved || e.containerID != "" && e.asleep()) && shares.rank[id] >= 0}
		ends = ends || e.end != nil && e.containerID != "" && e.end.RemoveError == "" && !now.Before(e.end.RetryAt)
	}
	for member, terminal := range s.terminals {
		pass.terminals[member] = terminal.containerID
	}
	s.mu.Unlock()
	// The spent pass found what this one would unless it had a terminal to
	// keep that this one may remove, or a cache, a scratch directory or a
	// failed cleanup has had time to come due.
	if spent := s.reclaimSpent; (lossless || !spent.lossless) && s.cfg.Now().Sub(spent.at) < reclaimSweepEvery && (spent.keep == "" || spent.keep == keep) &&
		maps.Equal(spent.runs, pass.runs) && maps.Equal(spent.terminals, pass.terminals) {
		return
	}
	// A used share of 100 leaves only the reclaim line.
	floor := func(step string) bool { return recovered(step, 100) }
	// The tight sweep of this pass has just taken them otherwise.
	if !swept {
		if level, ok = s.reclaimLevel(ctx, 100); !ok || !level.short || s.reclaimKeptDisks(level, floor) {
			return
		}
	}
	// An end saves its session's work before it removes the sandbox, so
	// sandboxes whose ends can run go before anything open sessions or
	// members lose. A failed removal, or a boot that backs off, holds
	// nothing here.
	if ends {
		s.drainOne(ctx)
		return
	}
	if lossless {
		pass.at, pass.lossless = s.cfg.Now(), true
		s.reclaimSpent = pass
		return
	}
	s.sweepCaches(ctx, true)
	if floor("caches and images") {
		return
	}
	s.sweepScratch(ctx)
	if floor("scratch") {
		return
	}
	enough, stopped, skippedSaved := s.reclaimSessions(ctx, keep, shares.rank, floor)
	if enough {
		return
	}
	enough, replaced := s.reclaimReplacedTerminals(ctx, floor)
	if enough {
		return
	}
	// A removed terminal no longer holds the image it was created from.
	if stopped || replaced {
		s.sweepCaches(ctx, true)
		if floor("images of removed terminals") {
			return
		}
	}
	releasing, skippedRelease := s.reclaimRelease(ctx, level, shares.rank)
	if skippedSaved || skippedRelease {
		var heaviest domain.MemberID
		for member, n := range shares.use {
			if n > shares.use[heaviest] || n == shares.use[heaviest] && member < heaviest {
				heaviest = member
			}
		}
		slog.Warn("scheduler: disk reclaim: disk cleanup left the sandboxes of members below the average use alone",
			"heaviest_member", heaviest, "heaviest_use_bytes", shares.use[heaviest])
	}
	pass.releasing = releasing
	pass.at = s.cfg.Now()
	s.reclaimSpent = pass
}

// reclaimState is what a disk refusal says disk reclaim is doing about it.
func (s *Scheduler) reclaimState() string {
	if !s.reclaimMu.TryLock() {
		return "disk cleanup is running now"
	}
	defer s.reclaimMu.Unlock()
	if at := s.reclaimSpent.at; !at.IsZero() && !s.reclaimSpent.lossless && s.cfg.Now().Sub(at) < reclaimSweepEvery {
		if s.reclaimSpent.releasing {
			return "disk cleanup is saving the work of a sleeping session and removing its sandbox"
		}
		return fmt.Sprintf("disk cleanup found nothing more to free at %s, and runs again when a session closes, sleeps, wakes or is deleted, or %s after that",
			at.UTC().Format(time.RFC3339), reclaimSweepEvery)
	}
	return fmt.Sprintf("disk cleanup runs again within %s", s.cfg.PollInterval)
}

// reclaimKeptDisks frees the checkout disks kept for the next launch, which
// rebuilds them, when a short filesystem holds VM disks, and reports whether
// recovered said that was enough.
func (s *Scheduler) reclaimKeptDisks(level diskLevel, recovered func(step string) bool) bool {
	vms, ok := s.cfg.Runtime.(vmImageSweeper)
	if !ok || !level.vms {
		return false
	}
	if err := vms.DropKeptCheckoutDisks(); err != nil {
		slog.Warn("scheduler: disk reclaim: drop kept checkout disks", "error", err)
	}
	return recovered("kept checkout disks")
}

// reclaimSessions frees, in order, sleeping VMs' saved memory, by
// fairOrder of rank, and members' stopped terminals, and reports whether
// recovered said that was enough, whether it removed a terminal and whether
// fairOrder left saved memory out.
func (s *Scheduler) reclaimSessions(ctx context.Context, keep domain.MemberID, rank map[domain.RunID]int64, recovered func(step string) bool) (enough, removed, skipped bool) {
	saved, skipped := fairOrder(s.savedByAge(), func(e *supervised) domain.RunID { return e.runID }, rank)
	for _, entry := range saved {
		note, err := s.dropSavedState(ctx, entry)
		if err != nil {
			slog.Warn("scheduler: disk reclaim: drop a saved session state", "run", entry.runID, "error", err)
			continue
		}
		if note == "" {
			continue
		}
		s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, note)
		if recovered("saved session state") {
			return true, false, skipped
		}
	}

	if members, err := s.cfg.Store.ListMembers(ctx); err != nil {
		slog.Warn("scheduler: disk reclaim: list members", "error", err)
	} else {
		for _, member := range members {
			if member.ID == keep {
				continue
			}
			destroyed, err := s.DestroyStoppedTerminal(ctx, member.ID)
			if err != nil {
				slog.Warn("scheduler: disk reclaim: destroy stopped terminal", "member", member.ID, "error", err)
				continue
			}
			removed = removed || destroyed
			if destroyed && recovered("stopped terminal") {
				return true, true, skipped
			}
		}
	}
	return false, removed, skipped
}

// reclaimRelease marks the largest sleeping sandbox on a short filesystem
// that releaseHold lets go due for release, by fairOrder of rank, and
// reports whether it marked one and whether fairOrder left one out.
// Sandboxes the runtime does not measure go longest asleep first. None
// is marked while the disk guard holds a session that filled the disk: the
// guard alone pauses with no person, and its hold, not another session's
// sandbox, answers that session's writes. Nor is one marked while a marked
// one still sleeps, whatever holds it or its filesystem: that release is
// this shortage's, so a change of rank does not mark a second sandbox.
func (s *Scheduler) reclaimRelease(ctx context.Context, level diskLevel, rank map[domain.RunID]int64) (marked, skipped bool) {
	var size map[runtime.ID]runtime.DiskParts
	if vms, ok := s.cfg.Runtime.(runtime.DiskUseRuntime); ok {
		var err error
		if size, err = vms.DiskUse(ctx); err != nil {
			slog.Warn("scheduler: disk reclaim: measure the sleeping sandboxes", "error", err)
		}
	}
	type asleep struct {
		entry *supervised
		cid   runtime.ID
		since time.Time
	}
	var sandboxes []asleep
	due := false
	s.mu.Lock()
	for _, e := range s.runs {
		if e.paused && !e.personPaused && e.asleepSince.IsZero() && !e.finalizing && !e.status.Terminal() {
			s.mu.Unlock()
			return false, false
		}
		due = due || e.releaseDue != "" && !e.asleepSince.IsZero() && !e.gone && e.end == nil
		if e.containerID != "" && e.asleep() {
			sandboxes = append(sandboxes, asleep{e, e.containerID, e.asleepSince})
		}
	}
	s.mu.Unlock()
	if due {
		return true, false
	}
	sandboxes = slices.DeleteFunc(sandboxes, func(a asleep) bool {
		_, vm := s.saver(a.cid)
		return vm && !level.vms || !vm && !level.containers || s.releaseHold(a.entry) != "" || s.keptForParent(ctx, a.entry.runID) != nil
	})
	slices.SortFunc(sandboxes, func(a, b asleep) int {
		return cmp.Or(cmp.Compare(size[b.cid].Total(), size[a.cid].Total()), a.since.Compare(b.since))
	})
	sandboxes, skipped = fairOrder(sandboxes, func(a asleep) domain.RunID { return a.entry.runID }, rank)
	if len(sandboxes) == 0 {
		return false, skipped
	}
	s.markReleaseDue(sandboxes[0].entry, "disk space was low")
	return true, skipped
}

// diskShares is what a pass reads of the members' use of the disk as it
// starts. use is each member's sum of the disk guard's last measure of
// the sandboxes of the sessions they launched, saved memory in and the
// prepared checkout base left out, and of the last measure of their
// Assistant's directory; a member with neither is absent. Sums hold at
// math.MaxInt64. rank is, for a session with a measured sandbox, its
// member's use when that is at least the average over use and -1, left
// alone, when it is below, unless the member's Assistant directory held
// too many files to measure in full. A session with no measured sandbox
// ranks 0, so with no measure at all every one does.
type diskShares struct {
	use  map[domain.MemberID]int64
	rank map[domain.RunID]int64
}

// diskSharesLocked reads diskShares. The caller holds s.mu.
func (s *Scheduler) diskSharesLocked() diskShares {
	shares := diskShares{use: map[domain.MemberID]int64{}, rank: map[domain.RunID]int64{}}
	var total int64
	for _, e := range s.runs {
		if e.containerID != "" && !e.disk.at.IsZero() {
			n := e.disk.parts.Total() - e.disk.parts.Base
			shares.use[e.memberID] = addCapped(shares.use[e.memberID], n)
			total = addCapped(total, n)
		}
	}
	partial := map[domain.MemberID]bool{}
	for member, d := range s.assistantDisks {
		shares.use[member] = addCapped(shares.use[member], d.TotalBytes)
		total = addCapped(total, d.TotalBytes)
		partial[member] = d.Uncounted
	}
	for id, e := range s.runs {
		if e.containerID != "" && !e.disk.at.IsZero() {
			n := shares.use[e.memberID]
			shares.rank[id] = n
			hi, lo := bits.Mul64(uint64(n), uint64(len(shares.use)))
			if hi == 0 && lo < uint64(total) && !partial[e.memberID] {
				shares.rank[id] = -1
			}
		}
	}
	return shares
}

// fairOrder keeps the candidates, given in a step's own order, that rank
// does not leave alone, the highest rank first and equal ranks in the
// given order, and reports whether it left one out.
func fairOrder[T any](candidates []T, run func(T) domain.RunID, rank map[domain.RunID]int64) (fair []T, skipped bool) {
	for _, c := range candidates {
		if rank[run(c)] < 0 {
			skipped = true
		} else {
			fair = append(fair, c)
		}
	}
	slices.SortStableFunc(fair, func(a, b T) int { return cmp.Compare(rank[run(b)], rank[run(a)]) })
	return fair, skipped
}

// reclaimReplacedTerminals removes the stopped Docker containers VMs replaced
// as members' terminals, and reports whether recovered said that was enough
// and whether it removed one. It is the last step anyone loses by: each holds
// what its member installed and never saved, for a server switched back to
// the Docker runtime.
func (s *Scheduler) reclaimReplacedTerminals(ctx context.Context, recovered func(step string) bool) (enough, removed bool) {
	kept, ok := s.cfg.Runtime.(replacedContainerRemover)
	if !ok {
		return false, false
	}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		slog.Warn("scheduler: disk reclaim: list members", "error", err)
		return false, false
	}
	for _, member := range members {
		one, err := kept.RemoveReplacedContainer(ctx, terminalCreationKey(member.ID), true)
		if err != nil {
			slog.Warn("scheduler: disk reclaim: remove the terminal container a VM replaced", "member", member.ID, "error", err)
			continue
		}
		removed = removed || one
		if one && recovered("terminal container a VM replaced") {
			return true, true
		}
	}
	return false, removed
}

// diskLevel is one measurement of the filesystems against a used share.
// short reports one more than that share full or below its reclaim line
// (disk.Lines), low one below that line. free is the
// lowest free bytes among the short ones, or among all when none is. vms
// and containers report a short one that holds such a sandbox's disks.
type diskLevel struct {
	free            uint64
	short, low      bool
	vms, containers bool
}

// reclaimLevel measures the filesystems against used percent. ok is false
// when a measurement failed.
func (s *Scheduler) reclaimLevel(ctx context.Context, used uint64) (level diskLevel, ok bool) {
	probeCtx, cancel := context.WithTimeout(ctx, capacityProbeTimeout)
	defer cancel()
	filesystems, err := s.measureCapacity(probeCtx)
	if err != nil {
		slog.Warn("scheduler: disk reclaim: measure filesystems", "error", err)
		return diskLevel{}, false
	}
	level.free = math.MaxUint64
	lowShort := uint64(math.MaxUint64)
	for _, fs := range filesystems {
		level.free = min(level.free, fs.FreeBytes)
		target := fs.TotalBytes / 100 * (100 - used)
		// A floor the filesystem cannot hold is never met, so evicting
		// toward it would only destroy reopenable runs and unsaved state.
		if floor := s.cfg.Ledger.Lines(fs.Name, fs.TotalBytes).Reclaim; floor < fs.TotalBytes {
			target = max(target, floor)
			level.low = level.low || fs.FreeBytes < floor
		}
		if fs.FreeBytes < target {
			level.short = true
			level.vms = level.vms || fs.Holds != runtime.ContainerStorage
			level.containers = level.containers || fs.Holds != runtime.VMStorage
			lowShort = min(lowShort, fs.FreeBytes)
		}
	}
	if level.short {
		level.free = lowShort
	}
	return level, true
}

// savedByAge returns the runs asleep in a saved VM, the longest asleep
// first. One the memory guard saved while it worked is left out: its saved
// memory holds work in flight, not an idle session.
func (s *Scheduler) savedByAge() []*supervised {
	s.mu.Lock()
	defer s.mu.Unlock()
	var entries []*supervised
	for _, entry := range s.runs {
		if s.savedLocked(entry) {
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].asleepSince.Before(entries[j].asleepSince) })
	return entries
}

func (s *Scheduler) savedLocked(entry *supervised) bool {
	_, saving := s.saver(entry.containerID)
	return saving && entry.asleepSaved && !entry.sleeping && entry.memorySaved == 0
}

// dropSavedState stops entry's saved VM, which deletes its memory and keeps
// its disks, if it is still asleep, and returns the timeline note that says
// so. A run being woken is left, and so is one whose lifecycle lock is
// held: a wake holds it while its capacity reservation waits for this
// reclaim.
func (s *Scheduler) dropSavedState(ctx context.Context, entry *supervised) (string, error) {
	if !entry.lifecycleMu.TryLock() {
		return "", nil
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	asleep := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero() && entry.asleepSaved && entry.waking == nil
	cid := entry.containerID
	s.mu.Unlock()
	if !asleep {
		return "", nil
	}
	if err := s.stopSandbox(ctx, entry, cid); err != nil {
		return "", err
	}
	if err := s.recordSaved(entry, false, nil); err != nil {
		return "", err
	}
	s.publishSleep(entry)
	return "Deleted this sleeping session's saved memory because disk space was low: the processes it ran have stopped, and it starts again from its disk when it next wakes", nil
}
