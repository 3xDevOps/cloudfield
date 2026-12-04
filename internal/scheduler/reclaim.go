package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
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
// sandbox, and whether a pass may free that sandbox, its saved memory or
// its checkout.
type reclaimRun struct {
	sandbox                 runtime.ID
	closed, saved, finished bool
}

// reclaimPass is what the ladder below the floor reads as a pass starts:
// every session, the running environment terminals and the member whose
// terminal the pass keeps. Two passes that read the same have the same
// things to free. at is when a pass that left the filesystem short ended.
type reclaimPass struct {
	runs      map[domain.RunID]reclaimRun
	terminals map[domain.MemberID]runtime.ID
	keep      domain.MemberID
	at        time.Time
}

// reclaimDisk waits for any running pass, then runs one unless a pass
// already found nothing more to free. keep names a member whose kept
// terminal is being opened, which the pass must not remove.
func (s *Scheduler) reclaimDisk(ctx context.Context, keep domain.MemberID) {
	s.reclaimMu.Lock()
	defer s.reclaimMu.Unlock()
	s.reclaimDiskLocked(ctx, keep)
}

// reclaimDiskLocked starts once a measured filesystem is reclaimStartUsed
// full or below its reclaim line (disk.Lines). Its tight sweep frees what
// nobody loses, unused images, caches past their budget or age and scratch,
// then the checkout disks kept for the next launch, then closed sessions'
// sandboxes, until every filesystem is down to reclaimTargetUsed. Below the
// reclaim line it then frees what open sessions and members would lose, and
// every cache, and stops as soon as the filesystem is back at that line. The
// tight sweep only removes: it saves, boots and captures nothing, so freeing
// space there needs none. The caller holds reclaimMu.
//
// A pass that reached the end of that ladder with the filesystem still short
// is spent: a request that reads what it read returns at once, so refused
// launches and wakes share one pass instead of each running their own.
func (s *Scheduler) reclaimDiskLocked(ctx context.Context, keep domain.MemberID) {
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
	because := "disk space was low"
	if !level.low {
		because = fmt.Sprintf("the server's disk was over %d%% full", reclaimStartUsed)
	}
	// Short of the reclaim line, spares go before anything a member's session
	// holds, a closed session's sandbox included.
	if level.low && s.dropSpares(ctx, true, nil) && recovered("spare sessions", 100) {
		return
	}
	swept := false
	if now := s.cfg.Now(); now.Sub(s.reclaimSweptAt) >= reclaimSweepEvery {
		s.reclaimSweptAt, swept = now, true
		tight := func(step string) bool { return recovered(step, reclaimTargetUsed) }
		s.sweepCaches(ctx, false)
		s.sweepScratch(ctx)
		if tight("unused images, old caches and scratch") || s.reclaimClosed(ctx, because, &level, tight) {
			return
		}
	}
	if !level.low {
		return
	}
	s.mu.Lock()
	pass := reclaimPass{
		runs:      make(map[domain.RunID]reclaimRun, len(s.runs)),
		terminals: make(map[domain.MemberID]runtime.ID, len(s.terminals)),
		keep:      keep,
	}
	for id, e := range s.runs {
		pass.runs[id] = reclaimRun{sandbox: e.containerID, closed: s.closedRetainedLocked(e), saved: s.savedLocked(e), finished: e.status.Terminal()}
	}
	for member, terminal := range s.terminals {
		pass.terminals[member] = terminal.containerID
	}
	s.mu.Unlock()
	// The spent pass found what this one would unless it had a terminal to
	// keep that this one may remove, or a cache, a scratch directory or a
	// failed cleanup has had time to come due.
	if spent := s.reclaimSpent; s.cfg.Now().Sub(spent.at) < reclaimSweepEvery && (spent.keep == "" || spent.keep == keep) &&
		maps.Equal(spent.runs, pass.runs) && maps.Equal(spent.terminals, pass.terminals) {
		return
	}
	// A used share of 100 leaves only the reclaim line.
	floor := func(step string) bool { return recovered(step, 100) }
	// The tight sweep of this pass has just taken them otherwise.
	if !swept {
		if level, ok = s.reclaimLevel(ctx, 100); !ok || !level.short || s.reclaimClosed(ctx, because, &level, floor) {
			return
		}
	}
	if s.reclaimSessions(ctx, keep, floor) {
		return
	}
	if s.reclaimReplacedTerminals(ctx, floor) {
		return
	}
	s.sweepCaches(ctx, true)
	if floor("caches and images") {
		return
	}
	s.sweepScratch(ctx)
	if !floor("scratch") {
		pass.at = s.cfg.Now()
		s.reclaimSpent = pass
	}
}

// reclaimState is what a disk refusal says disk reclaim is doing about it.
func (s *Scheduler) reclaimState() string {
	if !s.reclaimMu.TryLock() {
		return "disk cleanup is running now"
	}
	defer s.reclaimMu.Unlock()
	if at := s.reclaimSpent.at; !at.IsZero() && s.cfg.Now().Sub(at) < reclaimSweepEvery {
		return fmt.Sprintf("disk cleanup found nothing more to free at %s, and runs again when a session closes, sleeps, wakes or is deleted, or %s after that",
			at.UTC().Format(time.RFC3339), reclaimSweepEvery)
	}
	return fmt.Sprintf("disk cleanup runs again within %s", s.cfg.PollInterval)
}

// reclaimClosed frees the checkout disks kept for the next launch, which
// rebuilds them, then closed sessions' sandboxes, the soonest to expire
// first, and reports whether recovered said that was enough. A closed
// session's work is on its branch, so its sandbox goes before anything an
// open one holds. Each goes only for a short filesystem that holds it, which
// level says as of the last measurement. because is the reason each
// session's timeline gives.
func (s *Scheduler) reclaimClosed(ctx context.Context, because string, level *diskLevel, recovered func(step string) bool) bool {
	if vms, ok := s.cfg.Runtime.(vmImageSweeper); ok && level.vms {
		if err := vms.DropKeptCheckoutDisks(); err != nil {
			slog.Warn("scheduler: disk reclaim: drop kept checkout disks", "error", err)
		}
		if recovered("kept checkout disks") {
			return true
		}
	}
	for _, entry := range s.closedRetainedByAge() {
		if _, vm := s.entrySaver(entry); vm && !level.vms || !vm && !level.containers {
			continue
		}
		removed, err := s.reclaimRetained(ctx, entry)
		if err != nil {
			slog.Warn("scheduler: disk reclaim: remove retained container", "run", entry.runID, "error", err)
			continue
		}
		if !removed {
			continue
		}
		s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote,
			"Removed this closed session's container early because "+because+"; the session can no longer be reopened, and its branch and history are kept")
		if recovered("closed session container") {
			return true
		}
	}
	return false
}

// reclaimSessions frees, in order, sleeping VMs' saved memory, finished
// checkouts and members' stopped terminals, and reports whether recovered
// said that was enough.
func (s *Scheduler) reclaimSessions(ctx context.Context, keep domain.MemberID, recovered func(step string) bool) bool {
	for _, entry := range s.savedByAge() {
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
			return true
		}
	}

	// A negative --checkout-ttl means the operator keeps checkouts.
	if s.cfg.CheckoutTTL > 0 {
		s.sweepCheckouts(ctx, time.Now().UTC())
		if recovered("finished checkouts") {
			return true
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
			if destroyed && recovered("stopped terminal") {
				return true
			}
		}
	}
	return false
}

// reclaimReplacedTerminals removes the stopped Docker containers VMs replaced
// as members' terminals, and reports whether recovered said that was enough.
// It is the last step anyone loses by: each holds what its member installed
// and never saved, for a server switched back to the Docker runtime. The
// image a container was created from goes in the image sweep after it.
func (s *Scheduler) reclaimReplacedTerminals(ctx context.Context, recovered func(step string) bool) bool {
	kept, ok := s.cfg.Runtime.(replacedContainerRemover)
	if !ok {
		return false
	}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		slog.Warn("scheduler: disk reclaim: list members", "error", err)
		return false
	}
	for _, member := range members {
		removed, err := kept.RemoveReplacedContainer(ctx, terminalCreationKey(member.ID), true)
		if err != nil {
			slog.Warn("scheduler: disk reclaim: remove the terminal container a VM replaced", "member", member.ID, "error", err)
			continue
		}
		if removed && recovered("terminal container a VM replaced") {
			return true
		}
	}
	return false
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
// its disks, if it is still asleep and can start again from its disk, and
// returns the timeline note that says so. A session that cannot, such as a
// Standard one, keeps its state: without it the session could never wake.
// A run being woken is left, and so is one whose lifecycle lock is held: a
// wake holds it while its capacity reservation waits for this reclaim.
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
	if refusal, err := s.coldStartRefusal(ctx, entry); refusal != "" || err != nil {
		return "", nil
	}
	if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil {
		return "", err
	}
	if err := s.recordSaved(entry, false); err != nil {
		return "", err
	}
	s.publishSleep(entry)
	return "Deleted this sleeping session's saved memory because disk space was low; it starts again from its disk when it next wakes, and restores its conversation", nil
}

// closedRetainedByAge returns closed runs that still hold a container a pass
// may remove, the one expiring soonest first.
func (s *Scheduler) closedRetainedByAge() []*supervised {
	s.mu.Lock()
	defer s.mu.Unlock()
	var entries []*supervised
	for _, entry := range s.runs {
		if s.closedRetainedLocked(entry) {
			entries = append(entries, entry)
		}
	}
	until := func(e *supervised) time.Time {
		if e.retainedUntil == nil {
			return time.Unix(math.MaxInt32, 0)
		}
		return *e.retainedUntil
	}
	sort.Slice(entries, func(i, j int) bool { return until(entries[i]).Before(until(entries[j])) })
	return entries
}

// closedRetainedLocked leaves out a run whose evidence capture is still to
// make, backing off or given up, or whose sandbox was kept without it: its
// sandbox cannot go yet, and a capture can boot its VM, which only the
// capture's own schedule does.
func (s *Scheduler) closedRetainedLocked(entry *supervised) bool {
	return entry.retained && entry.status.Terminal() && entry.relaunching == 0 && !entry.captureHeld()
}

// reclaimRetained expires entry's container only if it is still a closed
// run's retained container, checked under the lifecycle lock that reopen
// also holds, and reports whether it did.
func (s *Scheduler) reclaimRetained(ctx context.Context, entry *supervised) (bool, error) {
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	closed := s.runs[entry.runID] == entry && s.closedRetainedLocked(entry)
	entry.reclaimed = closed
	s.mu.Unlock()
	if !closed {
		return false, nil
	}
	err := s.expireRetainedLocked(ctx, entry, "")
	if err == nil {
		return true, nil
	}
	s.mu.Lock()
	retry := s.runs[entry.runID] == entry && entry.retained && entry.destroyPending
	if !retry {
		entry.reclaimed = false
	}
	s.mu.Unlock()
	if retry {
		s.startRetainedWaitAfterDestroyFailure(ctx, entry)
	}
	return false, err
}
