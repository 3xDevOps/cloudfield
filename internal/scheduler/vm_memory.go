package scheduler

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

const (
	vmMemoryCheck = 5 * time.Second
	// memoryStallLimit and memoryStallFor are systemd-oomd's defaults: the
	// host's every task stalled on memory for 60% of ten seconds, for 30
	// seconds on end, is where it starts killing.
	memoryStallLimit = 60.0
	memoryStallFor   = 30 * time.Second
	// memorySaveRetry is how long a save that failed keeps its VM out of
	// the guard's reach, the VMs' default sleep delay.
	memorySaveRetry = 5 * time.Minute
	// saveRefusedRetry is how long the sleep sweep leaves a VM whose save
	// bookSave refused, or its sleep delay when that is shorter. Nothing
	// was detached or written, and the room can be back when a write under
	// way ends.
	saveRefusedRetry = time.Minute
	// memorySaveHold is the longest one VM's save holds up the guard's
	// saves of the others. A frozen VM's save took about a second on a
	// 29 GiB host.
	memorySaveHold = 30 * time.Second
	// asleepHold is how long a VM asleep in memory is left until the host
	// is short of memory: most wakes of a sleeping session come within it.
	asleepHold = time.Hour
)

const (
	memorySavedWorkingNote = "Saved to disk while it worked: the server was running out of memory. It wakes on its own once memory is free again, with every process where it was."
	memorySavedFrozenNote  = "Saved to disk: the server was running out of memory. It wakes on its own once memory is free again, with every process where it was."
	memorySavedIdleNote    = "Saved to disk early: the server was running out of memory. It wakes on its next use, with every process where it was."
)

func (s *Scheduler) watchVMMemory(ctx context.Context) {
	if _, ok := s.cfg.Runtime.(runtime.SaveRuntime); !ok {
		return
	}
	tick := time.NewTicker(vmMemoryCheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.capacityGate <- struct{}{}
			s.claimedMemory(ctx)
			<-s.capacityGate
			s.guardVMMemory(ctx)
		}
	}
}

// guardVMMemory saves session VMs to disk before the host's OOM killer ends
// one, and never stops one. It starts once available memory falls below
// admission's floor, or the host has stalled on memory as systemd-oomd
// measures it, and stops once twice the floor is free and the stall has
// eased. Until then it saves one VM a check while less than twice the floor
// is free, and one more each time a stall lasts again. Before any of that,
// while less than three tenths of the host's memory are free, it unloads
// the VMs asleep in memory for asleepHold, the longest asleep first, until
// those being unloaded hold what is missing, and while a VM it saved while
// it worked does not fit it saves one of them a check as it stands.
// After it, it wakes the VMs it saved while they worked, one at a time, each once its memory
// fits above twice the floor. The wake runs on its own, outside vmMemoryMu:
// its admission may save idle VMs, and a wake that hangs must not keep the
// guard from saving the other VMs.
func (s *Scheduler) guardVMMemory(ctx context.Context) {
	if room, calm := s.checkVMMemory(ctx); calm {
		s.wakeSavedForMemory(ctx, room)
	}
}

// checkVMMemory is guardVMMemory's measure and save. It reports the room
// above twice the floor once memory is back.
func (s *Scheduler) checkVMMemory(ctx context.Context) (uint64, bool) {
	s.vmMemoryMu.Lock()
	defer s.vmMemoryMu.Unlock()
	stall, lasting := s.memoryStall(time.Now())
	total, available, err := s.hostMemoryTotal()
	if err != nil {
		slog.Warn("scheduler: memory guard: measure host memory", "error", err)
		return 0, false
	}
	floor := memoryFloor(total)
	// Spares go before any member's session is saved, and before one the
	// guard saved waits longer; the next check measures what that freed.
	// As after a save, only a stall that lasts again calls for more.
	if (available < 2*floor || lasting || s.savedWaits(0)) && s.dropSpares(ctx, false, nil) {
		s.vmMemoryStallSince = time.Time{}
		return 0, false
	}
	calm := available >= 2*floor && stall < memoryStallLimit
	switch {
	case (available < floor || lasting) && !s.vmMemoryLow:
		slog.Warn("scheduler: memory guard: the host is short of memory; saving session VMs to disk", "available", available, "floor", floor, "stall", stall)
		s.vmMemoryLow = true
	case calm && s.vmMemoryLow:
		slog.Info("scheduler: memory guard: the host has memory again", "available", available)
		s.vmMemoryLow = false
	}
	if s.vmMemoryLow {
		// A save restarts the stall's clock: its average takes seconds to
		// fall, so only a stall that lasts again calls for another. A stall
		// with twice the floor free may come from outside the VMs, so it
		// saves only VMs that are not working.
		if (available < 2*floor || lasting) && s.saveForMemory(ctx, available < 2*floor) {
			s.vmMemoryStallSince = time.Time{}
		}
		return 0, false
	}
	// On a host of 20 GiB or more the line is three times the floor, two
	// floors above the brake's. A smaller one's is the line spares are made
	// at: below it sleeping VMs would take the spares' memory, then the
	// floor's. A session the guard has yet to wake is waited on, so room
	// is made for it at once, and above the line too, one save a check.
	line := max(total/10*3, 2*floor+spareMemoryBytes)
	waits := s.savedWaits(available - min(available, 2*floor))
	switch {
	case available < line:
		s.unloadAsleep(ctx, line-available, waits)
	case waits:
		s.unloadAsleep(ctx, 1, true)
	}
	if !calm {
		return 0, false
	}
	return available - 2*floor, true
}

// hostMemory is the host's available memory, read from /proc/meminfo with
// no daemon in the way, and admission's floor.
func (s *Scheduler) hostMemory() (available, floor uint64, err error) {
	total, available, err := s.hostMemoryTotal()
	return available, memoryFloor(total), err
}

// hostMemoryTotal is the host's whole and available memory.
func (s *Scheduler) hostMemoryTotal() (total, available uint64, err error) {
	read := s.cfg.hostMemory
	if read == nil {
		read = func() (uint64, uint64, error) { return sysstats.HostMemory(procRoot) }
	}
	total, available, err = read()
	if err == nil && (total == 0 || available > total) {
		err = errors.New("the host memory measurement is invalid")
	}
	return total, available, err
}

// memoryStall is the host's memory stall now, as systemd-oomd reads it, and
// whether it has stayed at memoryStallLimit or above for memoryStallFor.
// Caller holds vmMemoryMu.
func (s *Scheduler) memoryStall(now time.Time) (float64, bool) {
	stall, err := sysstats.HostMemoryStall(procRoot)
	if err != nil {
		slog.Warn("scheduler: memory guard: read the host's memory pressure", "error", err)
	}
	if stall == nil || *stall < memoryStallLimit {
		s.vmMemoryStallSince = time.Time{}
		if stall == nil {
			return 0, false
		}
		return *stall, false
	}
	if s.vmMemoryStallSince.IsZero() {
		s.vmMemoryStallSince = now
	}
	return *stall, now.Sub(s.vmMemoryStallSince) >= memoryStallFor
}

// reserveWithSaves is admission's one pass for claim when memory refused
// it: it saves session VMs nobody is using and tries once more. It holds
// vmMemoryMu from its own measure to the admission, so each of a burst of
// starts counts the room the saves before it freed and what the starts
// admitted before it have yet to take. refused is what it returns when no
// VM can be saved.
func (s *Scheduler) reserveWithSaves(ctx context.Context, claim *memoryClaim, refused error) (func(), error) {
	if _, ok := s.cfg.Runtime.(runtime.SaveRuntime); !ok {
		return nil, refused
	}
	s.vmMemoryMu.Lock()
	defer s.vmMemoryMu.Unlock()
	release, err := s.tryReserveCapacity(ctx, claim)
	var short *memoryShortage
	if !errors.As(err, &short) || !s.saveIdleVMs(ctx, short.need+short.claimed) {
		return release, err
	}
	return s.tryReserveCapacity(ctx, claim)
}

// saveIdleVMs saves session VMs nobody is using, the longest idle first,
// until twice the floor and need, the bytes an admission must find above
// the floor, are free or none is left, and none when all of them together
// hold too little to admit it. It reports whether it saved any, or left a
// save going, which ends the pass as it ends a guard check. Caller holds
// vmMemoryMu.
func (s *Scheduler) saveIdleVMs(ctx context.Context, need uint64) bool {
	candidates := s.memoryCandidates(ctx)
	var idle uint64
	for _, c := range candidates {
		if c.idle {
			idle += c.memory
		}
	}
	if available, floor, err := s.hostMemory(); err != nil || available+idle < floor+need {
		return false
	}
	saved := false
	for _, c := range candidates {
		if available, floor, err := s.hostMemory(); err != nil || available >= 2*floor+need || !c.idle || ctx.Err() != nil {
			break
		}
		if !s.saveFits(c) {
			continue
		}
		done, held := s.heldSave(c, false)
		if held {
			return true
		}
		saved = saved || done
	}
	return saved
}

// heldSave is saveCandidate, waited for at most memorySaveHold: a save that
// takes longer goes on alone, holding its run's lifecycle lock, and reports
// held. Only a shutdown ends the save's context, not a caller that gave up
// on it.
func (s *Scheduler) heldSave(c memoryCandidate, working bool) (saved, held bool) {
	done := make(chan bool, 1)
	saving := s.markSaving(c.e)
	s.goMove(func() {
		available, floor, _ := s.hostMemory()
		saved := s.saveCandidate(s.superCtx, c, working)
		if saved && !c.room {
			s.countSave(c, available, floor)
		}
		saving()
		done <- saved
	})
	select {
	case saved := <-done:
		return saved, false
	case <-s.superCtx.Done():
	case <-time.After(memorySaveHold):
	}
	return false, true
}

// markSaving keeps entry's VM, which is being saved, out of
// memoryCandidates until the returned func runs.
func (s *Scheduler) markSaving(entry *supervised) func() {
	s.mu.Lock()
	entry.memorySaving++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		entry.memorySaving--
		s.mu.Unlock()
	}
}

// memoryCandidate is a running session VM a save under memory pressure may
// take. asleep is one of a run recorded asleep, which this server holds
// nothing in. idle is false while its agent works, since is its last
// activity and memory is what it holds of the host's. room is set on one
// saved before the host is short of memory, which is neither noted on its
// timeline nor counted.
type memoryCandidate struct {
	e      *supervised
	cid    runtime.ID
	closed bool
	asleep bool
	idle   bool
	room   bool
	since  time.Time
	memory uint64
}

func (c memoryCandidate) rank() int {
	switch {
	case c.closed || c.asleep:
		return 0
	case c.idle:
		return 1
	}
	return 2
}

// memoryCandidates lists the running session VMs in the order a save takes
// them: closed ones and those of runs recorded asleep, the longest asleep
// first, then open ones whose agent is idle, the longest idle first, then
// the rest, the one holding the most memory first. A run that must stay
// awake whatever the host is short of, a Background one, one being saved,
// one whose capture job runs and one whose save failed within
// memorySaveRetry are left out.
func (s *Scheduler) memoryCandidates(ctx context.Context) (out []memoryCandidate) {
	type open struct {
		e        *supervised
		cid      runtime.ID
		facts    idleFacts
		enhanced bool
	}
	memory := s.vmMemoryUse(ctx)
	now := time.Now().UTC()
	var opens []open
	s.mu.Lock()
	for _, e := range s.runs {
		enhanced := e.acp && e.launchMode == domain.LaunchACP
		_, saving := s.saver(e.containerID)
		if !saving || e.sleeping || e.memorySaving > 0 || !enhanced && e.launchMode != domain.LaunchTUI || now.Sub(e.saveFailedAt) < memorySaveRetry || s.captureJobRunningLocked(e.runID) {
			continue
		}
		switch {
		case !e.asleepSince.IsZero():
			if !e.asleepSaved && memory[e.containerID] > 0 {
				out = append(out, memoryCandidate{e: e, cid: e.containerID, closed: e.retained, asleep: true, idle: true, since: e.asleepSince, memory: memory[e.containerID]})
			}
		case e.retained && e.paused && !e.destroyPending && !e.evidencePending && e.retainedUntil != nil:
			out = append(out, memoryCandidate{e: e, cid: e.containerID, closed: true, idle: true, memory: memory[e.containerID]})
		case heldAwakeLocked(e) == "":
			opens = append(opens, open{e: e, cid: e.containerID, facts: s.liveFactsLocked(e), enhanced: enhanced})
		}
	}
	s.mu.Unlock()
	for _, o := range opens {
		if o.enhanced {
			sess := s.acp.session(o.e.runID)
			if sess == nil || len(sess.State().Pending) > 0 {
				continue
			}
		}
		since, idle := idleSince(s.sessionFacts(o.e.runID, o.enhanced, true, o.facts))
		out = append(out, memoryCandidate{e: o.e, cid: o.cid, idle: idle, since: since, memory: memory[o.cid]})
	}
	slices.SortStableFunc(out, func(a, b memoryCandidate) int {
		if a.rank() == 2 && b.rank() == 2 {
			return cmp.Compare(b.memory, a.memory)
		}
		return cmp.Or(cmp.Compare(a.rank(), b.rank()), a.since.Compare(b.since))
	})
	return out
}

// saveForMemory saves one awake session VM, the first memoryCandidates
// gives whose memory saveFits admits; with
// working, one whose agent works too. A guest still busy on its CPU, or a
// working agent, is marked to wake again once memory is back. It reports
// whether it saved one or left its save going on alone, which ends the
// check: memory is measured again before another save.
func (s *Scheduler) saveForMemory(ctx context.Context, working bool) bool {
	for _, c := range s.memoryCandidates(ctx) {
		if !working && !c.idle {
			break
		}
		if !s.saveFits(c) {
			continue
		}
		if saved, held := s.heldSave(c, working); saved || held {
			return true
		}
	}
	return false
}

// unloadAsleep frees need bytes of the host's memory, less what the unloads
// under way will free, from the VMs asleep in memory for asleepHold, the
// longest asleep first. It unloads each as --vm-unload-after does, on its
// own and all at once: the guest syncs and drops its page cache first, so
// its wake claims no more memory than after that timer. With asItStands,
// and for a VM a server before this one left running, it saves each as it
// stands and waits for it: a session the guard has yet to wake waits on
// that room. One asleep for less than asleepHold is left, as is one the
// guard has yet to wake: it holds the memory of a session that was working.
func (s *Scheduler) unloadAsleep(ctx context.Context, need uint64, asItStands bool) {
	s.mu.Lock()
	freeing := s.vmUnloading
	s.mu.Unlock()
	for _, c := range s.memoryCandidates(ctx) {
		if freeing >= need {
			return
		}
		s.mu.Lock()
		wakes, held := c.e.memorySaved > 0, c.e.asleepRunning
		s.mu.Unlock()
		if !c.asleep || wakes || time.Since(c.since) < asleepHold || !s.saveFits(c) {
			continue
		}
		if held && !asItStands {
			s.mu.Lock()
			s.vmUnloading += c.memory
			s.mu.Unlock()
			s.goSleep(c.e, func(ctx context.Context, e *supervised) error {
				defer func() {
					s.mu.Lock()
					s.vmUnloading -= c.memory
					s.mu.Unlock()
				}()
				return s.unloadIdle(ctx, e)
			})
			freeing += c.memory
			continue
		}
		c.room = true
		saved, waited := s.heldSave(c, false)
		if waited {
			return
		}
		if saved {
			freeing += c.memory
		}
	}
}

// saveFits reports whether the ledger admits c's saved memory on the data
// filesystem, which holds the VMs' disks: above its reserve, in the room
// kept for memory saves, less what the writes under way have booked. The
// save books it again as it starts. A VM whose memory is unknown does not
// fit: its save could write anything. A closed one always does, as it is
// stopped and writes nothing.
func (s *Scheduler) saveFits(c memoryCandidate) bool {
	if c.closed {
		return true
	}
	if c.memory == 0 {
		return false
	}
	release, err := s.bookSave(c.memory)
	if err != nil {
		slog.Warn("scheduler: memory guard: skip a session VM", "run", c.e.runID, "memory", c.memory, "error", err)
		return false
	}
	release()
	return true
}

// recoveredSaveFits is saveFits for the VM of entry, a run recorded asleep
// that still runs. The returned func ends the mark markSaving set.
func (s *Scheduler) recoveredSaveFits(ctx context.Context, entry *supervised) (func(), bool) {
	s.vmMemoryMu.Lock()
	defer s.vmMemoryMu.Unlock()
	candidates := s.memoryCandidates(ctx)
	i := slices.IndexFunc(candidates, func(c memoryCandidate) bool { return c.e == entry })
	if i < 0 || !s.saveFits(candidates[i]) {
		return nil, false
	}
	return s.markSaving(entry), true
}

// saveCandidate saves c unless its run is busy with another lifecycle change,
// such as a wake waiting on admission while it holds the lock. A run it
// saves while it works carries its wake mark, the memory it holds, in the
// sidecar before the save starts, so a server that stops mid-save still
// wakes it.
func (s *Scheduler) saveCandidate(ctx context.Context, c memoryCandidate, working bool) bool {
	if !c.e.lifecycleMu.TryLock() {
		return false
	}
	defer c.e.lifecycleMu.Unlock()
	// A capture job takes no lifecycle lock, and may have started since
	// memoryCandidates listed c.
	s.mu.Lock()
	capturing := s.captureJobRunningLocked(c.e.runID)
	s.mu.Unlock()
	if capturing {
		return false
	}
	if c.asleep {
		s.mu.Lock()
		closed := s.runs[c.e.runID] == c.e && c.e.retained && !c.e.asleepSince.IsZero()
		note := memorySavedIdleNote
		switch {
		case c.room:
			note = ""
		case c.e.memorySaved > 0:
			note = memorySavedFrozenNote
		}
		s.mu.Unlock()
		// A closed session keeps no memory: its VM is stopped instead. One
		// already stopped lingers for its checkout until the runtime powers
		// it off, and a stop frees nothing more.
		if closed {
			if info, err := s.cfg.Runtime.Inspect(ctx, c.cid); err == nil && info.Exited {
				return false
			}
			err := s.stopLeftoverAsleep(ctx, c.e)
			if err != nil {
				s.mu.Lock()
				c.e.saveFailedAt = time.Now().UTC()
				s.mu.Unlock()
			}
			return s.savedForMemory(ctx, c.e, err, "")
		}
		return s.savedForMemory(ctx, c.e, s.saveAsleepRunning(ctx, c.e), note)
	}
	if c.closed {
		return s.savedForMemory(ctx, c.e, s.sleepClosedLocked(ctx, c.e), "")
	}
	s.mu.Lock()
	cid := c.e.containerID
	saver, saving := s.saver(cid)
	if !saving || s.runs[c.e.runID] != c.e || c.e.sleeping || !c.e.asleepSince.IsZero() || heldAwakeLocked(c.e) != "" || s.guestsNeeded[cid] > 0 {
		s.mu.Unlock()
		return false
	}
	c.e.sleeping = true
	c.e.sleepDone = make(chan struct{})
	since := time.Now().UTC()
	s.mu.Unlock()
	defer s.endFrozenSave(c.e, cid)
	frozen := s.vmFrozen(cid) && s.freezeToSave(c.e, cid)
	wake := !c.idle
	if c.idle && !frozen {
		busy, err := s.guestBusy(ctx, cid)
		wake = busy || err != nil
	}
	if wake && !working {
		s.endSleep(c.e, false)
		return false
	}
	// A guest the brake froze cannot say whether it is busy: it is saved
	// as it stands, and wakes again as one that was.
	unasked := frozen && c.idle
	if frozen {
		wake, working = true, true
	}
	if err := s.markAsleep(c.e, since); err != nil {
		s.endSleep(c.e, false)
		slog.Warn("scheduler: memory guard: save a session VM", "run", c.e.runID, "error", err)
		return false
	}
	// Read once a working VM is frozen: the agent's state can be slow to
	// read, and the freeze must not wait for it.
	var tasks bool
	defer func() { s.countBackgroundSave(c.e, causeMemory, tasks) }()
	if !working {
		tasks = s.agentTasksAlive(c.e.runID)
		return s.savedForMemory(ctx, c.e, s.saveLive(ctx, c.e, saver), memorySavedIdleNote)
	}
	if !frozen {
		frozen = s.freezeToSave(c.e, cid)
	}
	tasks = s.agentTasksAlive(c.e.runID)
	// A turn the agent started since the candidates were listed carries on
	// after the wake.
	note := memorySavedIdleNote
	if wake || s.agentWorking(c.e) {
		note = memorySavedWorkingNote
		if unasked && !s.agentWorking(c.e) {
			note = memorySavedFrozenNote
		}
		s.mu.Lock()
		c.e.memorySaved = c.memory
		err := s.writeSidecar(c.e.sidecar())
		s.mu.Unlock()
		if err != nil {
			slog.Warn("scheduler: memory guard: record the wake of a session VM", "run", c.e.runID, "error", errors.Join(err, s.unmarkAsleep(c.e)))
			return false
		}
	}
	return s.savedForMemory(ctx, c.e, s.saveMarked(ctx, c.e, saver, frozen), note)
}

// savedForMemory logs a save under memory pressure, or a closed session's
// stop, and publishes its timeline note, if any.
func (s *Scheduler) savedForMemory(ctx context.Context, e *supervised, err error, note string) bool {
	s.mu.Lock()
	saved := !e.asleepSince.IsZero() && (e.asleepSaved || e.retained && err == nil)
	wakeAt := e.memorySaved
	if saved && note != "" {
		e.memorySavedAt = time.Now()
	}
	cid := e.containerID
	s.mu.Unlock()
	if saved {
		s.thawedVM(cid)
	}
	if err != nil && !errors.Is(err, errStayAwake) {
		slog.Warn("scheduler: memory guard: save a session VM", "run", e.runID, "error", err)
	}
	if saved {
		slog.Info("scheduler: memory guard: saved a session VM", "run", e.runID, "wakes_at", wakeAt)
	}
	if saved && note != "" {
		s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, note)
	}
	return saved
}

// vmMemoryUse is the host memory each running VM holds, by container.
func (s *Scheduler) vmMemoryUse(ctx context.Context) map[runtime.ID]uint64 {
	source, ok := s.cfg.Runtime.(runtime.MemoryUseRuntime)
	if !ok {
		return nil
	}
	use, err := source.MemoryUse(ctx)
	if err != nil {
		slog.Warn("scheduler: memory guard: measure VM memory", "error", err)
	}
	return use
}

// wakeSavedForMemory starts waking the sleeping session VM the guard saved
// while it worked that has slept longest of those whose memory fits in
// room, unless a wake it started still runs; one never saved, and not being
// saved, holds its memory already. A wake that admission refuses, or that a
// server shutdown cuts off, keeps its mark for the next check. Any other
// failure drops it, so the guard never retries one forever, and says so on
// the timeline: the next use wakes it as any sleeping session.
func (s *Scheduler) wakeSavedForMemory(ctx context.Context, room uint64) {
	s.mu.Lock()
	var next *supervised
	for _, e := range s.runs {
		ending := e.retained || e.status.Terminal() || e.killRequested || e.finalizing || e.destroyPending
		fits := !e.asleepSaved && !e.sleeping && !e.frozenSave || e.memorySaved <= room
		if e.memorySaved > 0 && !e.asleepSince.IsZero() && !ending && fits && (next == nil || e.asleepSince.Before(next.asleepSince)) {
			next = e
		}
	}
	if next == nil || s.vmMemoryWaking || s.superCtx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.vmMemoryWaking = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.vmMemoryWaking = false
			s.mu.Unlock()
			s.wg.Done()
		}()
		err := s.WakeRun(context.WithValue(ctx, autoWake{}, true), next.runID, "")
		switch {
		case err == nil:
			slog.Info("scheduler: memory guard: woke a session VM it saved", "run", next.runID)
		case ctx.Err() != nil || s.superCtx.Err() != nil || errors.Is(err, ErrMemoryPressure) || errors.Is(err, ErrDiskFull) || errors.Is(err, ErrCapacityUnknown):
			slog.Info("scheduler: memory guard: the wake of a session VM it saved did not go ahead; trying again next check", "run", next.runID, "error", err)
		default:
			slog.Warn("scheduler: memory guard: wake a session VM it saved", "run", next.runID, "error", err)
			s.mu.Lock()
			next.memorySaved = 0
			if s.runs[next.runID] == next {
				if werr := s.writeSidecar(next.sidecar()); werr != nil {
					slog.Warn("scheduler: memory guard: forget a session VM it saved", "run", next.runID, "error", werr)
				}
			}
			s.mu.Unlock()
			s.publishTimeline(ctx, next.workspaceID, next.runID, "", events.TimelineNote, "Could not wake on its own once memory was free again: "+err.Error()+". It wakes on its next use.")
		}
	}()
}
