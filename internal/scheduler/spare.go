package scheduler

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// spareLife is how long after the last launch of its kind a spare is
	// kept, which also bounds how old its agent session can be.
	spareLife = 2 * time.Hour
	// spareMemberLimit and spareHostLimit bound the spares one member and
	// all members keep.
	spareMemberLimit = 12
	spareHostLimit   = 16
	// spareMemoryBytes is the room above the memory guard's calm line a
	// spare is made in. What its VM holds with the agent started is not
	// measured.
	spareMemoryBytes = 2 * startupMemoryBytes
)

// runHider is the bus that keeps a spare session's events from everyone.
type runHider interface {
	Hide(domain.RunID)
	Show(domain.RunID)
}

// vcpuPauser is the runtime that stops the vCPUs of a waiting spare's VM,
// which then holds its memory and uses no CPU. Runtime.Resume starts them.
type vcpuPauser interface {
	PauseVCPUs(ctx context.Context, id runtime.ID) error
}

// spareTarget is a kind of launch a spare stands in for.
type spareTarget struct {
	workspace  domain.WorkspaceID
	harness    string
	account    domain.MemberID
	permission domain.Permission
	limits     domain.RunLimits
	// parent is the session whose subsessions the spare serves, and
	// baseBranch its branch, which they start from.
	parent     domain.RunID
	baseBranch string
}

// spare is a session made ahead of a launch: a hidden Enhanced run with no
// task that a launch of its member claims. run, ready, paused, since and
// reserved are guarded by Scheduler.mu; spec is written once before the
// run's sandbox starts.
type spare struct {
	member domain.MemberID
	target spareTarget
	// base is the commit a subsession's spare starts from.
	base   string
	cancel context.CancelFunc
	done   chan struct{}
	run    domain.RunID
	// ready is set once the spare's agent session is open, and paused
	// when its vCPUs were stopped then.
	ready  bool
	paused bool
	since  time.Time
	// reserved marks a spare a subsession was reserved under the session
	// ID of: only that subsession's launch claims it.
	reserved bool
	// spec digests the sandbox the spare started in.
	spec string
}

// spareSlot is what the spares follow of one kind of launch of a member.
type spareSlot struct {
	last time.Time
	// base is the base commit of the last subsession launched.
	base  string
	spare *spare
}

// memberSpare is what the spares follow of one member.
type memberSpare struct {
	launching int
	slots     map[spareTarget]*spareSlot
	// dropped counts the calls of DropSpares for the member.
	dropped int
}

// spareTargetOf returns the kind of launch run is, a subsession of parent
// when that is set, and whether a spare can stand in for it: an Enhanced
// session on a member's default login, in one repository, at the
// workspace's base or its parent's commit, that no issue and no waiting
// launch asked for, of an agent that takes an effort on a live session.
func spareTargetOf(run *domain.Run, opts domain.LaunchOptions, profile harness.Profile, parent domain.RunID) (spareTarget, bool) {
	target := spareTarget{
		workspace: run.WorkspaceID, harness: run.Harness, account: run.AccountMember(),
		// No tier named is the default tier.
		permission: cmp.Or(run.Permission, domain.PermissionDefault), limits: run.Limits, parent: parent,
	}
	if parent != "" {
		target.baseBranch = run.BaseBranch
	}
	return target, run.Mode == domain.LaunchACP && run.ACP && !profile.ACPEffortArgs &&
		run.RequestedAccountMemberID == "" && run.AccountLogin == "" && !run.AccountLoginPerUse &&
		len(run.Extras) == 0 && run.LinearIssueURL == "" && !opts.Intent && (opts.FromCommit == "") == (parent == "")
}

// launchBegan cancels member's spares while they still start, since one
// holds the member's cache lock, and keeps another from starting while the
// launch runs. The returned func ends the launch: run is what it made, and
// target the kind of launch to keep a spare for after it, nil for a launch
// no spare can stand in for or one a schedule fired. A launch that comes
// back for its spare starts none: a starting spare holds the cache lock
// that launch waits for.
func (s *Scheduler) launchBegan(member domain.MemberID) func(run *domain.Run, target *spareTarget, again bool) {
	s.mu.Lock()
	if s.members == nil {
		s.members = make(map[domain.MemberID]*memberSpare)
	}
	m := s.members[member]
	if m == nil {
		m = &memberSpare{slots: make(map[spareTarget]*spareSlot)}
		s.members[member] = m
	}
	m.launching++
	dropped := m.dropped
	var starting []*spare
	for _, slot := range m.slots {
		if slot.spare != nil && !slot.spare.ready {
			starting = append(starting, slot.spare)
			slot.spare = nil
			s.sparesKept.Add(-1)
		}
	}
	s.mu.Unlock()
	for _, sp := range starting {
		s.goRemoveSpare(sp)
	}
	return func(run *domain.Run, target *spareTarget, again bool) {
		s.mu.Lock()
		m.launching--
		// A launch DropSpares ran during was admitted as what the member
		// was before, so it leaves no target.
		if run != nil && target != nil && m.dropped == dropped {
			slot := m.slots[*target]
			if slot == nil {
				slot = &spareSlot{}
				m.slots[*target] = slot
			}
			slot.last = time.Now()
			if target.parent != "" {
				slot.base = run.BaseCommit
			}
		}
		s.mu.Unlock()
		if run == nil {
			if !again {
				s.goSpares(member)
			}
			return
		}
		// After the launch's agent has opened, so a spare's start takes
		// nothing from it.
		s.acp.afterOpening(run.ID, func() { s.goSpares(member) })
	}
}

// SpareAhead counts member as about to launch in workspace, as when they
// open the launch dialog: the spares of their own launches there are kept
// from now, and made when they have none.
func (s *Scheduler) SpareAhead(member domain.MemberID, workspace domain.WorkspaceID) {
	s.mu.Lock()
	if m := s.members[member]; m != nil {
		for target, slot := range m.slots {
			// A zero last is a kind DropSpares forgot.
			if target.workspace == workspace && target.parent == "" && !slot.last.IsZero() {
				slot.last = time.Now()
			}
		}
	}
	s.mu.Unlock()
	s.goSpares(member)
}

// goSpares starts making the spare member lacks for the kind of launch
// they made last within spareLife, while no launch of theirs runs. One
// starts at a time, as each holds the member's cache lock, and the next
// once it is ready. At spareMemberLimit the spare of the kind launched
// longest ago makes room for a newer kind.
func (s *Scheduler) goSpares(member domain.MemberID) {
	_, hides := s.cfg.Bus.(runHider)
	_, caches := s.cfg.Runtime.(runtime.CacheRuntime)
	if !hides || !caches || s.recovering.Load() {
		return
	}
	s.mu.Lock()
	m := s.members[member]
	if s.superCtx.Err() != nil || m == nil || m.launching > 0 {
		s.mu.Unlock()
		return
	}
	var next, oldest *spareSlot
	var target spareTarget
	kept := 0
	for t, slot := range m.slots {
		switch sp := slot.spare; {
		case sp != nil && !sp.ready:
			s.mu.Unlock()
			return
		case sp != nil:
			kept++
			if !sp.reserved && (oldest == nil || slot.last.Before(oldest.last)) {
				oldest = slot
			}
		case time.Since(slot.last) < spareLife && (next == nil || slot.last.After(next.last)):
			next, target = slot, t
		}
	}
	var evicted *spare
	if next != nil && kept >= spareMemberLimit && oldest != nil && oldest.last.Before(next.last) {
		evicted, oldest.spare = oldest.spare, nil
		s.sparesKept.Add(-1)
		kept--
	}
	if evicted != nil {
		slog.Info("scheduler: removed a spare session for a newer kind of launch", "member", member, "run", evicted.run)
		defer s.goRemoveSpare(evicted)
	}
	if next == nil || kept >= spareMemberLimit || int(s.sparesKept.Load()) >= spareHostLimit {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.superCtx)
	sp := &spare{member: member, target: target, base: next.base, cancel: cancel, done: make(chan struct{})}
	next.spare = sp
	s.sparesKept.Add(1)
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		made := s.makeSpare(ctx, sp)
		cancel()
		close(sp.done)
		if made {
			s.goSpares(member)
		}
	}()
}

// makeSpare reports whether it made sp, which then waits with its vCPUs
// stopped. A kind of launch whose spare cannot be made is forgotten until
// the member's next launch of it.
func (s *Scheduler) makeSpare(ctx context.Context, sp *spare) bool {
	began := time.Now()
	_, err := s.launch(ctx, sp.target.workspace, sp.member, sp.target.account, "", sp.target.harness, domain.LaunchACP, domain.LaunchOptions{
		Permission: sp.target.permission, Limits: sp.target.limits, RequestedAccount: sp.target.account,
		FromCommit: sp.base, FromBranch: sp.target.baseBranch,
	}, sp)
	s.mu.Lock()
	run := sp.run
	s.mu.Unlock()
	if err == nil {
		if err = s.acp.awaitOpening(ctx, run); err == nil {
			_, err, _ = s.acp.liveNow(run)
		}
	}
	// Stopped before a launch can take the spare, which resumes it.
	paused := err == nil && s.pauseSpare(ctx, run)
	s.mu.Lock()
	m := s.members[sp.member]
	var slot *spareSlot
	if m != nil {
		slot = m.slots[sp.target]
	}
	kept := err == nil && slot != nil && slot.spare == sp
	sp.paused = paused
	if kept {
		sp.ready, sp.since = true, time.Now()
	} else if slot != nil && slot.spare == sp {
		slot.spare = nil
		s.sparesKept.Add(-1)
		if ctx.Err() == nil {
			delete(m.slots, sp.target)
		}
	}
	s.mu.Unlock()
	if kept {
		slog.Info("scheduler: spare session ready", "member", sp.member, "run", run, "took", time.Since(began).Round(time.Millisecond), "paused", paused)
		return true
	}
	if err != nil && ctx.Err() == nil {
		slog.Info("scheduler: no spare session", "member", sp.member, "error", err)
	}
	s.removeSpareRun(run)
	return false
}

// pauseSpare stops the vCPUs of spare run's VM and reports whether it did.
func (s *Scheduler) pauseSpare(ctx context.Context, run domain.RunID) bool {
	vms, ok := s.cfg.Runtime.(vcpuPauser)
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	// A run that ended since its agent opened has no VM to stop.
	if !ok || entry == nil {
		return false
	}
	if err := vms.PauseVCPUs(ctx, entry.containerID); err != nil {
		slog.Warn("scheduler: the spare session waits with its vCPUs running", "run", run, "error", err)
		return false
	}
	return true
}

// spareParent returns the session whose subsessions spare run serves: the
// instructions its agent starts with name that parent.
func (s *Scheduler) spareParent(run domain.RunID) domain.RunID {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil && entry.spare != nil {
		return entry.spare.target.parent
	}
	return ""
}

// hideSpare records the run a spare was created as, before anything is
// published about it.
func (s *Scheduler) hideSpare(sp *spare, run domain.RunID) {
	s.cfg.Bus.(runHider).Hide(run)
	s.mu.Lock()
	sp.run = run
	s.mu.Unlock()
}

// spareReady reports whether member has a spare a launch could claim.
func (s *Scheduler) spareReady(member domain.MemberID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.members[member]; m != nil {
		for _, slot := range m.slots {
			if slot.spare != nil && slot.spare.ready && !slot.spare.reserved {
				return true
			}
		}
	}
	return false
}

// takeSpare gives the caller member's ready spare for target, or the one a
// subsession was reserved under the session ID reserved of, which it must
// claim or remove.
func (s *Scheduler) takeSpare(member domain.MemberID, target spareTarget, reserved domain.RunID) *spare {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.members[member]
	if m == nil {
		return nil
	}
	for t, slot := range m.slots {
		sp := slot.spare
		if sp == nil || !sp.ready || sp.reserved != (reserved != "") || reserved != "" && sp.run != reserved || reserved == "" && t != target {
			continue
		}
		slot.spare = nil
		s.sparesKept.Add(-1)
		return sp
	}
	return nil
}

// ReserveSpare returns the session ID of member's ready spare for a
// subsession of parent with agent harness on account, which that
// subsession is then reserved under so its launch claims the spare, or ""
// when they have none.
func (s *Scheduler) ReserveSpare(member domain.MemberID, parent domain.RunID, harness string, account domain.MemberID) domain.RunID {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.members[member]; m != nil {
		for t, slot := range m.slots {
			if sp := slot.spare; sp != nil && sp.ready && !sp.reserved && t.parent == parent && t.harness == harness && t.account == account {
				sp.reserved = true
				return sp.run
			}
		}
	}
	return ""
}

// DropReservedSpare removes the spare ReserveSpare returned as run, which
// no subsession starts as. The member's next launch makes another.
func (s *Scheduler) DropReservedSpare(member domain.MemberID, run domain.RunID) {
	if sp := s.takeSpare(member, spareTarget{}, run); sp != nil {
		slog.Info("scheduler: removed a spare session whose subsession did not start", "member", member, "run", run)
		s.goRemoveSpare(sp)
	}
}

// errSpareMissed is the launch of a subsession that cannot start yet under
// the session ID of the spare it was reserved under.
var errSpareMissed = errors.New("its spare session is not to be claimed now")

// SpareMissed reports whether err is the launch of a subsession that did
// not claim the spare it was reserved under, and is launched again once
// AwaitSpare has returned. The spare differs from it and is being removed,
// and it then starts cold under the same session ID; or the member's cache
// lock was held, and it then claims the spare.
func (s *Scheduler) SpareMissed(err error) bool { return errors.Is(err, errSpareMissed) }

// AwaitSpare returns once spare session run is removed, or waits for its
// subsession while its member's cache lock is free, or after
// finalizeTimeout.
func (s *Scheduler) AwaitSpare(ctx context.Context, run domain.RunID) {
	ctx, cancel := context.WithTimeout(ctx, finalizeTimeout)
	defer cancel()
	for {
		row, err := s.cfg.Store.GetRun(ctx, run)
		if errors.Is(err, store.ErrNotFound) || err == nil && (!row.Spare || s.spareWaits(row.MemberID, run) && !s.cachesBusy(row.HomeMember())) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// spareWaits reports whether member keeps the ready spare run.
func (s *Scheduler) spareWaits(member domain.MemberID, run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.members[member]; m != nil {
		for _, slot := range m.slots {
			if slot.spare != nil && slot.spare.ready && slot.spare.run == run {
				return true
			}
		}
	}
	return false
}

// cachesBusy reports whether member's cache lock is held, as by another
// start of theirs, which may hold it through a VM boot. A claim needs the
// lock and never waits for it under its caller's admission.
func (s *Scheduler) cachesBusy(member domain.MemberID) bool {
	if s.cfg.Homes == nil {
		return false
	}
	unlock, free := s.cfg.Homes.TryLockCaches(member)
	if free {
		unlock()
	}
	return !free
}

// savedWaits reports whether a session the memory guard saved while it
// worked waits for memory to wake: a spare never holds what it needs.
func (s *Scheduler) savedWaits() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.runs {
		if e.asleepSaved && !e.retained && e.waking == nil && e.memorySaved > 0 {
			return true
		}
	}
	return false
}

// goRemoveSpare destroys a spare its member no longer holds, and closes the
// returned channel once it is gone.
func (s *Scheduler) goRemoveSpare(sp *spare) <-chan struct{} {
	removed := make(chan struct{})
	sp.cancel()
	s.mu.Lock()
	if s.superCtx.Err() != nil {
		// A server that stops leaves the spare for the next start to remove.
		s.mu.Unlock()
		close(removed)
		return removed
	}
	s.wg.Add(1)
	if s.sparesGoing == nil {
		s.sparesGoing = make(map[*spare]<-chan struct{})
	}
	s.sparesGoing[sp] = removed
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.sparesGoing, sp)
			s.mu.Unlock()
			close(removed)
		}()
		<-sp.done
		s.mu.Lock()
		run, ready := sp.run, sp.ready
		s.mu.Unlock()
		// makeSpare removes the run of a spare it did not keep.
		if ready {
			s.removeSpareRun(run)
		}
	}()
	return removed
}

// removeSpareRun deletes a spare's run with its sandbox, checkout and what
// it holds in the workspace's repository. It outlives the caller: a spare half removed
// would stay hidden and hold memory. A server that stops ends it, as
// nothing finishes a run then, and leaves the spare for the next start to
// remove. The run is supervised or ended, which recovery sees to for the
// spares a stopped server left: deleting one nothing supervises would
// leave its sandbox.
func (s *Scheduler) removeSpareRun(run domain.RunID) {
	if run == "" || s.superCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.superCtx, finalizeTimeout)
	defer cancel()
	// A spare whose vCPUs are stopped runs again first, so its agent ends
	// as a running session's does.
	s.mu.Lock()
	entry := s.runs[run]
	paused := entry != nil && entry.spare != nil && entry.spare.paused
	if paused {
		entry.spare.paused = false
	}
	s.mu.Unlock()
	if paused {
		if err := s.cfg.Runtime.Resume(ctx, entry.containerID); err != nil {
			slog.Warn("scheduler: resume a spare session to remove it", "run", run, "error", err)
		}
	}
	row, err := s.cfg.Store.GetRun(ctx, run)
	switch {
	case errors.Is(err, store.ErrNotFound):
		err = nil
	case err == nil && !row.Spare:
		return
	case err == nil:
		// Before the row goes, which alone says the run is a spare still.
		if err = s.cfg.Git.ReleaseSpareBranch(ctx, row.WorkspaceID, run); err == nil {
			err = s.DeleteRun(ctx, run, "")
		}
	}
	if s.superCtx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("scheduler: remove a spare session; trying again", "run", run, "error", err)
		s.mu.Lock()
		s.sparesLeft = append(s.sparesLeft, run)
		s.mu.Unlock()
		return
	}
	s.cfg.Bus.(runHider).Show(run)
}

// spareVMBegins records that entry's spare may hold a VM from here on. It
// refuses a spare already cancelled, which then creates none: whoever
// cancelled it and found no VM recorded stays right.
func (s *Scheduler) spareVMBegins(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := entry.spare
	if sp == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.spareVMs == nil {
		s.spareVMs = make(map[*spare]chan struct{})
	}
	s.spareVMs[sp] = make(chan struct{})
	return nil
}

// spareVMEnded records that the VM of run, if run is a spare, was never
// created or that a destroy of it has returned. A destroy that failed ends
// it too: the VM may still be there, its caller logs that and keeps the run
// destroy-pending, and nobody short of memory stands behind a VM that does
// not go.
func (s *Scheduler) spareVMEnded(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		s.endSpareVMLocked(entry.spare)
	}
}

func (s *Scheduler) endSpareVMLocked(sp *spare) {
	if held := s.spareVMs[sp]; held != nil {
		close(held)
		delete(s.spareVMs, sp)
	}
}

// dropSpares removes the spares match selects, every one with a nil match.
// With wait and a match it returns once they are gone. A nil match is a
// caller short of memory or disk: it is told whether a spare's VM still
// holds what it is short of, and waits until the destroy of each has
// returned, not for the rest of the removal, which can wait on a member's
// cache lock. A spare that still starts has no VM and frees nothing. Spares
// go before anything is taken from a member's session.
func (s *Scheduler) dropSpares(ctx context.Context, wait bool, match func(*spare) bool) bool {
	var removed []<-chan struct{}
	s.mu.Lock()
	for sp, done := range s.sparesGoing {
		if match != nil && match(sp) {
			removed = append(removed, done)
		}
	}
	var dropped []*spare
	for _, m := range s.members {
		for _, slot := range m.slots {
			if slot.spare != nil && (match == nil || match(slot.spare)) {
				dropped = append(dropped, slot.spare)
				slot.spare = nil
				s.sparesKept.Add(-1)
			}
		}
	}
	s.mu.Unlock()
	for _, sp := range dropped {
		slog.Info("scheduler: removed a spare session", "member", sp.member)
		if done := s.goRemoveSpare(sp); match != nil {
			removed = append(removed, done)
		}
	}
	if match == nil {
		// Read once every spare is cancelled: one with no VM recorded by
		// now creates none.
		s.mu.Lock()
		for _, held := range s.spareVMs {
			removed = append(removed, held)
		}
		s.mu.Unlock()
	}
	for _, done := range removed {
		if !wait {
			break
		}
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return len(removed) > 0
}

// DropSpares removes the spares kept for member and those their teammates
// keep on member's account, and forgets what they were made for, so none is
// made again before the next launch of that kind. With wait it returns once
// their sandboxes are gone.
func (s *Scheduler) DropSpares(ctx context.Context, member domain.MemberID, wait bool) {
	s.mu.Lock()
	for id, m := range s.members {
		for target, slot := range m.slots {
			if id != member && target.account != member {
				continue
			}
			// One with a spare goes with the sweep after dropSpares has
			// taken that.
			if slot.last = (time.Time{}); slot.spare == nil {
				delete(m.slots, target)
			}
		}
	}
	if m := s.members[member]; m != nil {
		m.dropped++
	}
	s.mu.Unlock()
	s.dropSpares(ctx, wait, func(sp *spare) bool { return sp.member == member || sp.target.account == member })
}

// removeWorkspaceSpares removes the spares made in workspace before it is
// deleted, and waits for them.
func (s *Scheduler) removeWorkspaceSpares(ctx context.Context, workspace domain.WorkspaceID) {
	s.mu.Lock()
	for _, m := range s.members {
		for target, slot := range m.slots {
			if target.workspace != workspace {
				continue
			}
			if slot.last = (time.Time{}); slot.spare == nil {
				delete(m.slots, target)
			}
		}
	}
	s.mu.Unlock()
	s.dropSpares(ctx, true, func(sp *spare) bool { return sp.target.workspace == workspace })
}

// sweepSpares removes the spare of a kind of launch a member has not made
// within spareLife and one whose run ended on its own, and tries again the
// removals that failed.
func (s *Scheduler) sweepSpares() {
	var gone []*spare
	s.mu.Lock()
	left := s.sparesLeft
	s.sparesLeft = nil
	if s.superCtx.Err() != nil {
		left = nil
	}
	s.wg.Add(len(left))
	for member, m := range s.members {
		for target, slot := range m.slots {
			old := time.Since(slot.last) >= spareLife
			switch sp := slot.spare; {
			case sp == nil:
				if old {
					delete(m.slots, target)
				}
			case sp.ready && (old || s.runs[sp.run] == nil || s.runs[sp.run].status.Terminal()):
				gone = append(gone, sp)
				slot.spare = nil
				s.sparesKept.Add(-1)
			}
		}
		if len(m.slots) == 0 && m.launching == 0 {
			delete(s.members, member)
		}
	}
	s.mu.Unlock()
	for _, sp := range gone {
		slog.Info("scheduler: removed a spare session nobody claimed", "member", sp.member, "run", sp.run)
		s.goRemoveSpare(sp)
	}
	for _, run := range left {
		go func() {
			defer s.wg.Done()
			s.removeSpareRun(run)
		}()
	}
}

// removeLeftoverSpares removes the spares a stopped server left, once
// recovery supervises again those that still ran: a spare is never kept
// across a restart, as the member's next launch may no longer match it.
func (s *Scheduler) removeLeftoverSpares(ctx context.Context) {
	hider, hides := s.cfg.Bus.(runHider)
	spares, err := s.cfg.Store.ListSpareRuns(ctx)
	if err != nil || !hides {
		if err != nil {
			slog.Warn("scheduler: recovery: list the spare sessions the last server left", "error", err)
		}
		return
	}
	s.mu.Lock()
	for _, run := range spares {
		hider.Hide(run.ID)
		if entry := s.runs[run.ID]; entry != nil {
			entry.spare = &spare{member: run.MemberID, run: run.ID, paused: entry.paused}
			// A destroy-pending entry with no container ends without a
			// destroy, and one already ending has passed the point that
			// closes the signal: either would leave it open.
			if entry.containerID != "" && !entry.finalizing && !entry.status.Terminal() {
				if s.spareVMs == nil {
					s.spareVMs = make(map[*spare]chan struct{})
				}
				s.spareVMs[entry.spare] = make(chan struct{})
			}
		}
	}
	spares = slices.DeleteFunc(spares, elsewhere)
	s.wg.Add(len(spares))
	s.mu.Unlock()
	for _, run := range spares {
		go func() {
			defer s.wg.Done()
			s.removeSpareRun(run.ID)
		}()
	}
}

// specDigest digests the sandbox a launch of run starts in: its image,
// user, limits, mounts, environment and secrets, the agent programs
// installed in the member's home, and the command that starts the agent.
// plan is as BuildEnvironmentPlan returned it.
func (s *Scheduler) specDigest(ctx context.Context, run *domain.Run, actor *domain.Member, plan *EnvironmentPlan) (string, error) {
	limits, err := s.runLimits(ctx, run.Limits)
	if err != nil {
		return "", err
	}
	spec, err := json.Marshal(s.containerSpec(run, actor, nil, plan, limits))
	if err != nil {
		return "", fmt.Errorf("scheduler: digest the session's sandbox: %w", err)
	}
	_, argv, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(spec)
	_, _ = fmt.Fprintf(h, "\nagent %q", argv[domain.LaunchACP])
	for _, program := range plan.Programs {
		// A program disk holds the version installed when the VM started.
		path := filepath.Join(program.Home, ".local", "bin", program.Executable)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("scheduler: resolve the installed %s: %w", program.Executable, err)
		}
		var size int64
		var modified time.Time
		if info, statErr := os.Stat(path); statErr == nil {
			size, modified = info.Size(), info.ModTime()
		}
		_, _ = fmt.Fprintf(h, "\nprogram %q %q %d %d", program.Executable, resolved, size, modified.UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
