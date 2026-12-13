package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	vmDiskCheck = 5 * time.Second
	// vmDiskGrowth is what a VM's disks must grow in one check to count as
	// filling the disk: every running agent writes a little.
	vmDiskGrowth = 64 << 20
	// vmDiskRehold is how soon after the guard resumed a session a second
	// hold leaves it for its member to resume, so one writer cannot drain
	// everyone's reclaimable data in steps.
	vmDiskRehold = 10 * time.Minute
)

const (
	diskHeldNote     = "Paused: the server is low on disk, and this session's disks were filling it. It resumes on its own once there is space again."
	diskReheldNote   = "Paused again: the server is still low on disk, and this session's disks filled it again soon after it resumed. Resume it yourself once there is space."
	diskReleasedNote = "Resumed: the server has disk space again."
	diskRetryNote    = "Could not resume this session now that the server has disk space again. Cloudfield tries again, less often each time, and you can resume it yourself. Error: %s"
	diskLeftNote     = "Stopped trying to resume this session, which the server paused while it was low on disk. Resume it yourself. Error: %s"
)

func (s *Scheduler) watchVMDisks(ctx context.Context) {
	if _, ok := s.cfg.Runtime.(runtime.DiskUseRuntime); !ok && s.cfg.SessionDisks == nil {
		return
	}
	tick := time.NewTicker(vmDiskCheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.guardVMDisks(ctx)
		}
	}
}

// guardVMDisks holds every session's sandbox to the disk limit
// (limitDisks), and keeps session VMs, whose sparse disks grow as their
// guests write, from taking the room the data filesystem keeps for saving
// VM memory. Only a session whose disks grew is ever paused, and only the
// guard's own pauses are resumed. The baseline it measures growth against is
// taken when the filesystem first falls below its growth line (disk.Lines)
// and kept until it is back at its reclaim line, so a session filling the
// disk slowly is caught once it has grown enough in total, not only in one
// check.
func (s *Scheduler) guardVMDisks(ctx context.Context) {
	s.vmDiskMu.Lock()
	defer s.vmDiskMu.Unlock()
	s.limitDisks(ctx)
	vms, ok := s.cfg.Runtime.(runtime.DiskUseRuntime)
	if !ok {
		return
	}
	data, err := s.dataFilesystem()
	if err != nil {
		slog.Warn("scheduler: disk guard: measure the data filesystem", "error", err)
		return
	}
	lines := s.cfg.Ledger.Lines(disk.DataFilesystem, data.TotalBytes)
	// Disk reclaim frees what nobody loses before a guest's writes reach
	// the growth line, where the session filling the disk is paused.
	if data.FreeBytes < lines.Reclaim && s.reclaimMu.TryLock() {
		s.reclaimDiskLocked(ctx, "", true)
		s.reclaimMu.Unlock()
		if data, err = s.dataFilesystem(); err != nil {
			slog.Warn("scheduler: disk guard: measure the data filesystem", "error", err)
			return
		}
	}
	recovered := s.cfg.MinFreeBytes < 0 || data.FreeBytes >= lines.Reclaim || lines.Reclaim >= data.TotalBytes
	if recovered {
		s.releaseHeldVMs(ctx)
		s.vmDiskLow, s.vmDiskBase = false, nil
		return
	}
	if data.FreeBytes >= lines.Growth {
		// Between the two lines: hold the baseline, neither pause nor
		// resume, so the two thresholds do not flap.
		return
	}
	// Spares go before any session is paused; the next check measures what
	// that freed.
	if s.dropSpares(ctx, false, nil) {
		return
	}
	parts, err := vms.DiskUse(ctx)
	if err != nil {
		slog.Warn("scheduler: disk guard: measure VM disks", "error", err)
		return
	}
	use := make(map[runtime.ID]int64, len(parts))
	for id, p := range parts {
		// The hold follows the guest's writes; a save, or a base another
		// session let go, moves the rest.
		use[id] = p.Total() - p.Memory - p.Base
	}
	if !s.vmDiskLow {
		s.vmDiskLow, s.vmDiskBase = true, use
		return
	}
	s.holdGrowingVMs(ctx, vms, use, s.vmDiskBase)
}

func (s *Scheduler) holdGrowingVMs(ctx context.Context, vms runtime.DiskUseRuntime, use, last map[runtime.ID]int64) {
	grew := map[runtime.ID]int64{}
	for id, n := range use {
		if before, seen := last[id]; seen && n-before >= vmDiskGrowth {
			grew[id] = n - before
		}
	}
	growing := slices.SortedFunc(maps.Keys(grew), func(a, b runtime.ID) int { return cmp.Compare(grew[b], grew[a]) })
	s.mu.Lock()
	sessions := map[runtime.ID]*supervised{}
	for _, e := range s.runs {
		if e.containerID != "" && e.asleepSince.IsZero() && !e.finalizing && !e.status.Terminal() {
			sessions[e.containerID] = e
		}
	}
	s.mu.Unlock()
	for _, id := range growing {
		e, ok := sessions[id]
		if !ok {
			slog.Warn("scheduler: disk guard: a VM that is not a session is filling the data filesystem", "vm", id, "grew_bytes", grew[id])
			continue
		}
		s.holdForDisk(ctx, vms, e)
	}
}

// holdForDisk pauses a session as its member would, recording the hold in
// the same sidecar write, then stops its whole VM. A session its member
// paused that still grows only has its VM stopped.
func (s *Scheduler) holdForDisk(ctx context.Context, vms runtime.DiskUseRuntime, e *supervised) {
	s.mu.Lock()
	paused, rehold := e.paused, time.Since(e.diskReleasedAt) < vmDiskRehold
	if !paused {
		e.diskHeld = !rehold
		e.diskRetries, e.diskRetryAt = 0, time.Time{}
	}
	s.mu.Unlock()
	if !paused {
		if err := s.Pause(ctx, e.runID, ""); err != nil {
			s.mu.Lock()
			e.diskHeld = false
			s.mu.Unlock()
			slog.Warn("scheduler: disk guard: pause a session filling the disk", "run", e.runID, "error", err)
			return
		}
		note := diskHeldNote
		if rehold {
			note = diskReheldNote
		}
		s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, note)
	}
	if err := vms.HoldDisks(ctx, e.containerID); err != nil {
		slog.Warn("scheduler: disk guard: stop the VM of a session filling the disk", "run", e.runID, "error", err)
	}
}

// releaseHeldVMs resumes the sessions the guard paused. One a member closed,
// woke or already resumed, or whose sandbox is gone, is no longer the
// guard's to resume: its hold is
// just dropped, so the guard never fights the member or retries forever. A
// resume that fails is tried again after a wait that doubles from one check,
// and the timeline says why the first time. Once that wait would reach
// vmDiskRehold the session is its member's to resume, as one held twice is.
// A resume a shutdown cut short changes nothing.
func (s *Scheduler) releaseHeldVMs(ctx context.Context) {
	s.mu.Lock()
	var held []*supervised
	for _, e := range s.runs {
		if e.diskHeld {
			held = append(held, e)
		}
	}
	s.mu.Unlock()
	for _, e := range held {
		s.mu.Lock()
		resumable := e.paused && e.asleepSince.IsZero() && !e.finalizing && !e.status.Terminal() && !e.noSandbox()
		waiting := s.cfg.Now().Before(e.diskRetryAt)
		s.mu.Unlock()
		if !resumable {
			s.setDiskHeld(e, false)
			continue
		}
		if waiting {
			continue
		}
		// Not Resume, which a person asks for: that starts a stopped agent
		// in place of the shell its terminal runs.
		err := s.thaw(ctx, e, "")
		s.mu.Lock()
		// The thaw also fails after it resumed the session, when it could
		// not recover the session's terminals.
		resumed := err == nil || !e.paused
		wait := vmDiskCheck << e.diskRetries
		if resumed {
			e.diskReleasedAt = time.Now()
		} else if ctx.Err() == nil {
			e.diskRetries++
			e.diskRetryAt = s.cfg.Now().Add(wait)
		}
		s.mu.Unlock()
		if err != nil {
			slog.Warn("scheduler: disk guard: resume a session", "run", e.runID, "resumed", resumed, "error", err)
		}
		switch {
		case resumed:
			s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, diskReleasedNote)
		case ctx.Err() != nil:
		case wait >= vmDiskRehold:
			s.setDiskHeld(e, false)
			s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, fmt.Sprintf(diskLeftNote, publicRunStatusReason(err.Error())))
		case wait == vmDiskCheck:
			s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, fmt.Sprintf(diskRetryNote, publicRunStatusReason(err.Error())))
		}
	}
}

// setDiskHeld records whether the guard holds a session, persisting it so a
// restart does not forget, or resume, a hold.
func (s *Scheduler) setDiskHeld(e *supervised, held bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.diskHeld == held {
		return
	}
	e.diskHeld = held
	if s.runs[e.runID] == e {
		if err := s.writeSidecar(e.sidecar()); err != nil {
			slog.Warn("scheduler: disk guard: persist the hold", "run", e.runID, "error", err)
		}
	}
}
