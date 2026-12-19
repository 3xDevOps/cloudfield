package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// cacheTrimKeep is what the trim at the notice leaves of a VM's build
// cache: a quarter of its cache disk.
const cacheTrimKeep = 8 << 30

// diskShownStep is how far a sandbox's size moves before the sleep event
// carries it again.
const diskShownStep = 1 << 30

const (
	diskNearNote      = "This session's sandbox holds %s of its %s disk limit: %s. At the limit Cloudfield commits the work to the branch and removes the sandbox, with /tmp, the build cache and installed packages, and the session waits for a person to resume it. Delete what the work no longer needs to stay under the limit."
	diskOverNote      = "This session's sandbox holds %s, over its %s disk limit: %s. When the session next sleeps, or once the sandbox grows, Cloudfield commits the work to the branch and removes the sandbox, with /tmp, the build cache and installed packages, and the session waits for a person to resume it. Delete what the work no longer needs to keep the sandbox."
	diskAllowedNote   = "This session's sandbox started at %s, over its %s disk limit: %s. It may keep that size; if it grows, Cloudfield commits the work to the branch and removes the sandbox, and the session waits for a person to resume it."
	diskReachedReason = "%s of %s"
	// diskUncountedReason releases a sandbox whose files the gauge stopped
	// counting at disk.SessionEntries or disk.SessionDepth.
	diskUncountedReason = "more than %d files and folders under /tmp and the checkouts, or folders nested more than %d deep, too many to measure"
	// diskRemovedRefusal answers a start of a session whose sandbox was
	// removed at its disk limit, with what it held.
	diskRemovedRefusal = "the session's sandbox was removed at its disk limit (%s); only a person's Resume starts a new one"
)

// diskMeasure is the guard's last counted measure of a sandbox: its parts,
// when the reading began, when the guard first saw the sandbox, before
// which no reading counts, and the total and checkout base the sleep event
// last carried.
type diskMeasure struct {
	parts     runtime.DiskParts
	at        time.Time
	since     time.Time
	shown     int64
	shownBase int64
}

// diskLimit is the most one session's sandbox may take of the disk; zero
// when there is no limit.
func (s *Scheduler) diskLimit() int64 { return max(s.cfg.RunDiskBytes, 0) }

// lastDiskUse is the guard's last measure of entry's sandbox, false when
// there is none.
func (s *Scheduler) lastDiskUse(entry *supervised) (runtime.DiskParts, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return entry.disk.parts, !entry.disk.at.IsZero()
}

// saveOverLimit reports whether saving memory bytes of entry's VM would take
// its sandbox to the size at which the guard releases it.
func (s *Scheduler) saveOverLimit(entry *supervised, memory uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := s.diskBoundLocked(entry)
	p := entry.disk.parts
	return bound > 0 && !entry.disk.at.IsZero() && p.Own()-p.Memory+int64(memory) >= bound
}

// diskBoundLocked is the size at which the guard releases e's sandbox at
// once: past its allowance, or the limit; zero with no limit. The caller
// holds s.mu.
func (s *Scheduler) diskBoundLocked(e *supervised) int64 {
	if s.diskLimit() > 0 && e.diskAllowance > 0 {
		return e.diskAllowance + vmDiskGrowth
	}
	return s.diskLimit()
}

// sandboxDiskLocked is e's sandbox size as the wire reports it, nil before
// its first measure. A sandbox released at its next sleep reports no
// allowance. The caller holds s.mu.
func (s *Scheduler) sandboxDiskLocked(e *supervised) *protocol.RunDisk {
	if e.disk.at.IsZero() {
		return nil
	}
	p := e.disk.parts
	var allowance int64
	if !e.diskAtSleep {
		allowance = e.diskAllowance
	}
	return &protocol.RunDisk{
		Bytes: p.Own(), LimitBytes: s.diskLimit(), AllowanceBytes: allowance, MeasuredAt: e.disk.at.UTC().Format(time.RFC3339),
		Parts: protocol.RunDiskParts{Root: p.Root, Data: p.Data, Cache: p.Cache, State: p.State, Checkouts: p.Checkouts, Memory: p.Memory, Base: p.Base},
	}
}

// sandboxDisks measures every session's sandbox, by session, and returns
// when the reading began; nil until there is one.
func (s *Scheduler) sandboxDisks(ctx context.Context, now time.Time) (map[domain.RunID]runtime.DiskParts, time.Time, error) {
	vms, ok := s.cfg.Runtime.(runtime.DiskUseRuntime)
	if !ok {
		if s.cfg.SessionDisks == nil {
			return nil, time.Time{}, nil
		}
		return s.cfg.SessionDisks(ctx)
	}
	parts, err := vms.DiskUse(ctx)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("measure VM disks: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sizes := make(map[domain.RunID]runtime.DiskParts, len(parts))
	for _, e := range s.runs {
		if p, ok := parts[e.containerID]; ok && e.containerID != "" {
			sizes[e.runID] = p
		}
	}
	return sizes, now, nil
}

// limitDisks measures every session's sandbox and holds it to the disk
// limit. A sandbox nearing the limit is told once while it is awake. One
// past it is released at once, but never at its first measure after its
// start or this server's: it then keeps the size it has, or an allowance
// it had before, and one this server did not start is also released at
// its next sleep. A sandbox a change is under way in is left for the next
// check. The caller holds vmDiskMu.
func (s *Scheduler) limitDisks(ctx context.Context) {
	now := time.Now().UTC()
	sizes, at, err := s.sandboxDisks(ctx, now)
	if err != nil {
		if err.Error() != s.vmDiskErr {
			slog.Warn("scheduler: disk guard: measure the sessions' sandboxes", "error", err)
		}
		s.vmDiskErr = err.Error()
		return
	}
	s.vmDiskErr = ""
	type judged struct {
		e              *supervised
		notice, reason string
		shown          bool
	}
	var acts []judged
	s.mu.Lock()
	for _, e := range s.runs {
		if e.containerID == "" || e.gone || e.spare != nil || !e.status.Live() || e.changeHoldLocked() != "" {
			continue
		}
		if e.disk.since.IsZero() {
			e.disk.since = now
		}
		p, measured := sizes[e.runID]
		if !measured || at.Before(e.disk.since) {
			continue
		}
		notice, release, shown := s.judgeDiskLocked(e, p, at)
		if notice != "" || release != "" || shown {
			acts = append(acts, judged{e, notice, release, shown})
		}
	}
	s.mu.Unlock()
	for _, a := range acts {
		if a.reason != "" {
			s.releaseForDisk(a.e, a.reason)
			continue
		}
		if a.shown {
			s.publishSleepAgent(a.e, "", true)
		}
		if a.notice != "" {
			s.noticeDisk(ctx, a.e, a.notice)
		}
	}
}

// judgeDiskLocked records p, read at at, as e's measure and returns the
// notice e's session is owed, the reason its sandbox is released now, and
// whether the sleep event should carry the new size. A sandbox over the
// limit at its first measure keeps that size as its allowance, or the
// larger one it kept across a restart, and one this server did not start
// is also released at its next sleep; either is released at once once it
// grows past its allowance. One whose files were too many to count is
// released at any measure but its first. Setting a mark owes the session
// the notice again. The caller holds s.mu.
func (s *Scheduler) judgeDiskLocked(e *supervised, p runtime.DiskParts, at time.Time) (notice, release string, shown bool) {
	first := e.disk.at.IsZero()
	limit, total := s.diskLimit(), p.Own()
	near := limit - limit/5
	band := func(n int64) int {
		switch {
		case n >= limit:
			return 2
		case n >= near:
			return 1
		}
		return 0
	}
	moved := func(n, last int64) bool { return max(n-last, last-n) >= diskShownStep }
	shown = first || moved(total, e.disk.shown) || moved(p.Base, e.disk.shownBase) || limit > 0 && band(total) != band(e.disk.shown)
	e.disk.parts, e.disk.at = p, at
	if shown {
		e.disk.shown, e.disk.shownBase = total, p.Base
	}
	if limit <= 0 {
		e.diskAllowance, e.diskAtSleep = 0, false
		return "", "", shown
	}
	if p.Uncounted && !first {
		return "", fmt.Sprintf(diskUncountedReason, disk.SessionEntries, disk.SessionDepth), shown
	}
	reached := fmt.Sprintf(diskReachedReason, protocol.DiskSize(total), protocol.DiskSize(limit))
	allowance, atSleep := e.diskAllowance, e.diskAtSleep
	switch {
	case total < limit:
		e.diskAllowance, e.diskAtSleep = 0, false
	case e.diskAllowance > 0 && first:
		e.diskAllowance = max(e.diskAllowance, total)
	case e.diskAllowance > 0:
		if total >= s.diskBoundLocked(e) {
			return "", reached, shown
		}
	case first:
		e.diskAllowance, e.diskAtSleep, e.diskNoticed = total, e.diskAdopted, false
	default:
		return "", reached, shown
	}
	changed := allowance != e.diskAllowance || atSleep != e.diskAtSleep
	if !e.diskNoticed && total >= near && e.asleepSince.IsZero() {
		e.diskNoticed, changed = true, true
		text := diskNearNote
		switch {
		case e.diskAtSleep:
			text = diskOverNote
		case e.diskAllowance > 0:
			text = diskAllowedNote
		}
		notice = fmt.Sprintf(text, protocol.DiskSize(total), protocol.DiskSize(limit), diskPartsText(p))
	}
	if changed {
		if err := s.writeSidecar(e.sidecar()); err != nil {
			slog.Warn("scheduler: disk guard: record what it decided", "run", e.runID, "error", err)
		}
	}
	return notice, "", shown
}

// diskPartsText names the three largest parts of p that count toward its
// limit.
func diskPartsText(p runtime.DiskParts) string {
	type part struct {
		name string
		n    int64
	}
	parts := []part{
		{"root disk", p.Root}, {"data disk with /tmp", p.Data}, {"build cache", p.Cache}, {"agent state", p.State},
		{"checkouts", p.Checkouts}, {"saved memory", p.Memory},
	}
	parts = slices.DeleteFunc(parts, func(x part) bool { return x.n <= 0 })
	slices.SortStableFunc(parts, func(a, b part) int { return cmp.Compare(b.n, a.n) })
	var named []string
	for _, x := range parts[:min(len(parts), 3)] {
		named = append(named, x.name+" "+protocol.DiskSize(x.n))
	}
	return strings.Join(named, ", ")
}

func logDiskAction(run domain.RunID, action string, kept bool, began time.Time) {
	slog.Info("scheduler: disk limit action", "run", run, "action", action, "cause", "disk_limit", "kept", kept, "duration_ms", time.Since(began).Milliseconds())
}

// noticeDisk tells entry's session, on its timeline and in its agent's
// inbox, that its sandbox nears or passed its disk limit, and trims the
// build cache of its VM, off the guard's check. With conflict coordination
// off, the agent is not told.
func (s *Scheduler) noticeDisk(ctx context.Context, entry *supervised, notice string) {
	began := time.Now()
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, notice)
	logDiskAction(entry.runID, "notice", true, began)
	s.mu.Lock()
	defer s.mu.Unlock()
	cid := entry.containerID
	if s.superCtx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		c, err := s.RequireCoordination()
		inbox, ok := c.(interface {
			NotifyRun(ctx context.Context, from, to, source domain.RunID, body, correlation, key string) (bool, error)
		})
		if err == nil && ok {
			key := "disk-limit:" + string(entry.runID) + ":" + time.Now().UTC().Format(time.RFC3339Nano)
			if _, err = inbox.NotifyRun(s.superCtx, entry.runID, entry.runID, "", notice, "", key); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("scheduler: disk guard: tell a session's agent its sandbox nears its disk limit", "run", entry.runID, "error", err)
			}
		}
		if trimmer, ok := s.cfg.Runtime.(runtime.CacheTrimRuntime); ok && cid != "" {
			if err = trimmer.TrimCache(s.superCtx, cid, cacheTrimKeep); err != nil {
				slog.Warn("scheduler: disk guard: trim the build cache of a sandbox near its disk limit", "run", entry.runID, "error", err)
			}
		}
	}()
}
