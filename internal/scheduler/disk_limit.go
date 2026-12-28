package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"google.golang.org/grpc/status"
)

// cacheTrimKeep is what the trim at a notice leaves of a VM's build cache:
// a quarter of its cache disk.
const cacheTrimKeep = 8 << 30

// diskShownStep is how far a sandbox's size moves before the sleep event
// carries it again.
const diskShownStep = 1 << 30

// A VM sandbox measured diskOverrunFloor or a diskOverrunShare'th of its
// bound past its bound, whichever is more, and still growing has something
// in it that ignores the limit: past what the commit room of each checkout,
// the disks' root shares and the page cache's lag let a session write.
const (
	diskOverrunShare = 4
	diskOverrunFloor = 4 << 30
)

const (
	// diskBudgetCall bounds one call that tells a guest its disk budget, a
	// local call that answers at once.
	diskBudgetCall = time.Second
	// diskBudgetCalls is how many guests the guard tells at once.
	diskBudgetCalls = 8
)

const (
	diskNearNote    = "This session's sandbox holds %s of its %s disk limit: %s. At the limit writes fail with \"No space left on device\" until files are deleted; the session keeps running. df -h shows what is left."
	diskSizeNote    = "This session's sandbox holds %s of its %s disk limit: %s. Delete what the work no longer needs."
	diskFullNote    = "This session's sandbox is at its %s disk limit: %s. Writes fail with \"No space left on device\" until files are deleted. The session keeps running."
	diskAllowedNote = "This session's sandbox started at %s, over its %s disk limit: %s. It may keep that size; writes fail once it grows."
	diskOverrunNote = "Paused this session: its sandbox holds %s, past its %s disk limit by more than %s, and was still growing. Writes should have failed at the limit, so something in the sandbox ignores it. Nothing was removed. Resume the session and delete files to bring it under the limit."
	// diskOverrunReason is the reason of a session diskOverrunNote paused,
	// until a person resumes it.
	diskOverrunReason = domain.DiskLimitReasonPrefix + "paused at %s, more than %s past its %s limit and still growing; resume it and delete files"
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

// diskBoundLocked is the size at which e's sandbox's writes fail: past its
// allowance, or the limit; zero with no limit. The caller holds s.mu.
func (s *Scheduler) diskBoundLocked(e *supervised) int64 {
	if s.diskLimit() > 0 && e.diskAllowance > 0 {
		return e.diskAllowance + vmDiskGrowth
	}
	return s.diskLimit()
}

// sandboxDiskLocked is e's sandbox size as the wire reports it, nil before
// its first measure, with its allowance and bound only while its guest
// holds a budget. The caller holds s.mu.
func (s *Scheduler) sandboxDiskLocked(e *supervised) *protocol.RunDisk {
	if e.disk.at.IsZero() {
		return nil
	}
	p := e.disk.parts
	d := &protocol.RunDisk{
		Bytes: p.Own(), LimitBytes: s.diskLimit(), MeasuredAt: e.disk.at.UTC().Format(time.RFC3339),
		Parts: protocol.RunDiskParts{Root: p.Root, Data: p.Data, Cache: p.Cache, State: p.State, Checkouts: p.Checkouts, Memory: p.Memory, Base: p.Base},
	}
	if e.diskEnforced {
		d.AllowanceBytes, d.BoundBytes = e.diskAllowance, s.diskBoundLocked(e)
	}
	return d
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

// limitDisks measures every session's sandbox and holds it to its disk
// limit: each awake one the runtime can fail writes in is told its bound
// and what it holds, and its writes fail at the bound. Nothing is ever
// stopped or removed for its size. A sandbox this server started over the
// limit at its first measure keeps that size as its allowance; one it
// adopted keeps the allowance its record had, if any. A session is told
// once while awake that its sandbox nears the limit, and once each time it
// reaches its bound from under 80 percent. A sandbox a change is under way
// in is left for the next check. The budgets are told off the caller's
// locks, a few guests at a time; the caller holds vmDiskMu and waits on
// the returned group for them.
func (s *Scheduler) limitDisks(ctx context.Context) *sync.WaitGroup {
	var told sync.WaitGroup
	now := time.Now().UTC()
	sizes, at, err := s.sandboxDisks(ctx, now)
	if err != nil {
		if err.Error() != s.vmDiskErr {
			slog.Warn("scheduler: disk guard: measure the sessions' sandboxes", "error", err)
		}
		s.vmDiskErr = err.Error()
		return &told
	}
	s.vmDiskErr = ""
	budgets, hasBudgets := s.cfg.Runtime.(runtime.DiskBudgetRuntime)
	vms, isVM := s.cfg.Runtime.(runtime.DiskUseRuntime)
	type judged struct {
		e                    *supervised
		cid                  runtime.ID
		notice, action       string
		shown, push, overrun bool
		bound, used          int64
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
		last := e.disk.parts.Own()
		if e.disk.at.IsZero() {
			last = p.Own()
		}
		notice, action, shown := s.judgeDiskLocked(e, p, at, hasBudgets)
		overrun := isVM && s.overrunLocked(e, last, p.Own())
		// With no limit only a budget a guest still holds is lifted.
		push := hasBudgets && e.asleepSince.IsZero() && !e.paused && (s.diskLimit() > 0 || e.diskEnforced)
		if notice != "" || shown || push || overrun {
			acts = append(acts, judged{e, e.containerID, notice, action, shown, push, overrun, s.diskBoundLocked(e), p.Own()})
		}
	}
	s.mu.Unlock()
	calls := make(chan struct{}, diskBudgetCalls)
	for _, a := range acts {
		if !a.push {
			continue
		}
		told.Go(func() {
			calls <- struct{}{}
			defer func() { <-calls }()
			s.pushDiskBudget(ctx, budgets, a.e, a.cid, a.bound, a.used)
		})
	}
	for _, a := range acts {
		if a.shown {
			s.publishSleepAgent(a.e, "", true)
		}
		if a.notice != "" {
			s.noticeDisk(ctx, a.e, a.notice, a.action)
		}
		if a.overrun {
			s.holdOverrun(ctx, vms, a.e, a.cid, a.used, a.bound)
		}
	}
	return &told
}

// overrunLocked records e's sandbox, which held last at the previous
// measure and holds total now, and reports whether it grew vmDiskGrowth
// since it was first measured past its bound's margin while it ran: its
// writes should have failed at the bound. A sleep, or the end of a pause,
// starts the count again. The caller holds s.mu.
func (s *Scheduler) overrunLocked(e *supervised, last, total int64) bool {
	bound := s.diskBoundLocked(e)
	if bound == 0 || e.paused || !e.asleepSince.IsZero() || total < bound+max(bound/diskOverrunShare, diskOverrunFloor) {
		e.diskOverrunFrom = 0
		return false
	}
	if e.diskOverrunFrom == 0 {
		e.diskOverrunFrom = last
	}
	return total-e.diskOverrunFrom >= vmDiskGrowth
}

// holdOverrun pauses e's session, whose sandbox cid holds total, far past
// its bound and still growing, and stops its VM, as the low-disk hold does,
// and puts it before its owner until a person resumes it. Nothing is
// removed.
func (s *Scheduler) holdOverrun(ctx context.Context, vms runtime.DiskUseRuntime, e *supervised, cid runtime.ID, total, bound int64) {
	if err := s.Pause(ctx, e.runID, ""); err != nil {
		slog.Warn("scheduler: disk guard: pause a session far past its disk limit", "run", e.runID, "error", err)
		return
	}
	if err := vms.HoldDisks(ctx, cid); err != nil {
		slog.Warn("scheduler: disk guard: stop the VM of a session far past its disk limit", "run", e.runID, "error", err)
	}
	margin := protocol.DiskSize(max(bound/diskOverrunShare, diskOverrunFloor))
	s.publishTimeline(ctx, e.workspaceID, e.runID, "", events.TimelineNote, fmt.Sprintf(diskOverrunNote, protocol.DiskSize(total), protocol.DiskSize(bound), margin))
	logDiskAction(e.runID, "pause")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[e.runID] != e {
		return
	}
	if err := s.transitionLocked(ctx, e.runID, e.workspaceID, e.status, domain.RunNeedsAttention, fmt.Sprintf(diskOverrunReason, protocol.DiskSize(total), margin, protocol.DiskSize(bound)), ""); err != nil {
		slog.Warn("scheduler: disk guard: show that a session far past its disk limit was paused", "run", e.runID, "error", err)
	}
}

// pushDiskBudget tells e's sandbox cid its bound and what it holds, unless
// a change of the sandbox began since the guard judged it: an end lifts
// the budget under the same lock once it is recorded, so no budget lands
// after the lift. Its failure is logged once until its class changes: a
// guest too old to enforce one stays so until a boot runs the server's.
func (s *Scheduler) pushDiskBudget(ctx context.Context, budgets runtime.DiskBudgetRuntime, e *supervised, cid runtime.ID, bound, used int64) {
	e.diskBudgetMu.Lock()
	defer e.diskBudgetMu.Unlock()
	s.mu.Lock()
	current := s.runs[e.runID] == e && e.containerID == cid && e.changeHoldLocked() == "" && e.asleepSince.IsZero() && !e.paused
	s.mu.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, diskBudgetCall)
	defer cancel()
	err := budgets.SetDiskBudget(ctx, cid, bound, used)
	failed := budgetFailure(err)
	s.mu.Lock()
	changed := failed != e.diskBudgetErr
	e.diskBudgetErr, e.diskTold, e.diskEnforced = failed, true, err == nil && bound > 0
	s.mu.Unlock()
	switch {
	case !changed || err == nil:
	case errors.Is(err, runtime.ErrDiskBudgetUnsupported):
		slog.Info("scheduler: disk guard: this sandbox's guest predates disk budgets; its writes do not fail at its limit until it next boots", "run", e.runID, "sandbox", cid)
	default:
		slog.Warn("scheduler: disk guard: tell a sandbox its disk budget", "run", e.runID, "sandbox", cid, "error", err)
	}
}

// budgetFailure is the class of a failure to tell a guest its budget, by
// which it is logged once, empty for none: its gRPC code, which no words of
// the guest change.
func budgetFailure(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, runtime.ErrDiskBudgetUnsupported):
		return "unsupported"
	}
	return status.Code(err).String()
}

// liftDiskBudget lifts the disk budget of entry's sandbox cid, whose guest
// holds its checkouts, so the end's own commit is not refused at the limit.
// A lift that fails is only logged: the guest drops a budget nobody
// renews. The caller recorded the end.
func (s *Scheduler) liftDiskBudget(ctx context.Context, entry *supervised, cid runtime.ID) {
	budgets, ok := s.cfg.Runtime.(runtime.DiskBudgetRuntime)
	if !ok || cid == "" || !s.cfg.Git.IsVMCheckout(entry.runID) {
		return
	}
	entry.diskBudgetMu.Lock()
	defer entry.diskBudgetMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, diskBudgetCall)
	defer cancel()
	if err := budgets.SetDiskBudget(ctx, cid, 0, 0); err != nil && !errors.Is(err, runtime.ErrDiskBudgetUnsupported) {
		slog.Warn("scheduler: lift the disk budget of a sandbox for its end's commit", "run", entry.runID, "error", err)
	}
}

// judgeDiskLocked records p, read at at, as e's measure and returns the
// notice e's session is owed, with its log action, and whether the sleep
// event should carry the new size. With hasBudgets the runtime can fail
// writes at the bound: a sandbox this server started, over the limit at
// its first measure, keeps that size as its allowance, which owes the
// session the notice again, and an adopted one gets none; its session is
// told nothing until its guest answered a budget, and that writes fail
// only once its guest holds one. Otherwise the session is only told what
// its sandbox holds. One whose files were too many to count is not judged.
// The caller holds s.mu.
func (s *Scheduler) judgeDiskLocked(e *supervised, p runtime.DiskParts, at time.Time, hasBudgets bool) (notice, action string, shown bool) {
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
		e.diskAllowance, e.diskFull = 0, false
		return "", "", shown
	}
	if p.Uncounted {
		return "", "", shown
	}
	allowance, noticed, full := e.diskAllowance, e.diskNoticed, e.diskFull
	switch {
	case total < limit:
		e.diskAllowance = 0
	case first && !e.diskAdopted && hasBudgets:
		e.diskAllowance, e.diskNoticed = total, false
	}
	switch {
	case total < near:
		e.diskFull = false
	case !e.asleepSince.IsZero(), hasBudgets && !e.diskTold:
	case e.diskEnforced && !e.diskFull && total >= s.diskBoundLocked(e):
		e.diskFull, e.diskNoticed = true, true
		notice, action = fmt.Sprintf(diskFullNote, protocol.DiskSize(s.diskBoundLocked(e)), diskPartsText(p)), "full"
	case !e.diskNoticed:
		e.diskNoticed, action = true, "notice"
		text := diskSizeNote
		switch {
		case e.diskEnforced && e.diskAllowance > 0:
			text = diskAllowedNote
		case e.diskEnforced:
			text = diskNearNote
		}
		notice = fmt.Sprintf(text, protocol.DiskSize(total), protocol.DiskSize(limit), diskPartsText(p))
	}
	if allowance != e.diskAllowance || noticed != e.diskNoticed || full != e.diskFull {
		if err := s.writeSidecar(e.sidecar()); err != nil {
			slog.Warn("scheduler: disk guard: record what it decided", "run", e.runID, "error", err)
		}
	}
	return notice, action, shown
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
		{"checkouts", p.Checkouts},
	}
	parts = slices.DeleteFunc(parts, func(x part) bool { return x.n <= 0 })
	slices.SortStableFunc(parts, func(a, b part) int { return cmp.Compare(b.n, a.n) })
	var named []string
	for _, x := range parts[:min(len(parts), 3)] {
		named = append(named, x.name+" "+protocol.DiskSize(x.n))
	}
	return strings.Join(named, ", ")
}

func logDiskAction(run domain.RunID, action string) {
	slog.Info("scheduler: disk limit action", "run", run, "action", action)
}

// noticeDisk tells entry's session, on its timeline and in its agent's
// inbox, that its sandbox nears or reached its disk limit, and trims the
// build cache of its VM, off the guard's check. With conflict coordination
// off, the agent is not told.
func (s *Scheduler) noticeDisk(ctx context.Context, entry *supervised, notice, action string) {
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, notice)
	logDiskAction(entry.runID, action)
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
				slog.Warn("scheduler: disk guard: tell a session's agent about its sandbox's disk limit", "run", entry.runID, "error", err)
			}
		}
		if trimmer, ok := s.cfg.Runtime.(runtime.CacheTrimRuntime); ok && cid != "" {
			if err = trimmer.TrimCache(s.superCtx, cid, cacheTrimKeep); err != nil {
				slog.Warn("scheduler: disk guard: trim the build cache of a sandbox near its disk limit", "run", entry.runID, "error", err)
			}
		}
	}()
}
