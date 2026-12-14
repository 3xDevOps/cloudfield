package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// spareRecord is what a spare's sidecar carries for the next server and its
// row does not: the digest of the sandbox it started in, whether it serves
// subsessions, and its VM's guest protocol and kernel file identity. Parent is
// read only: a server that kept one spare for each lead recorded the lead,
// and such a spare is in no pool.
type spareRecord struct {
	Spec       string       `json:"spec"`
	Subsession bool         `json:"subsession,omitempty"`
	Parent     domain.RunID `json:"parent,omitempty"`
	Guest      int          `json:"guest"`
	Kernel     string       `json:"kernel,omitempty"`
}

// The server can install the kernel after it constructs the scheduler.
// Check the file at boot and recovery, including custom kernels and
// development builds that have no release marker.
func (s *Scheduler) spareKernel() (string, error) {
	if s.cfg.VMKernel == "" {
		return "", nil
	}
	info, err := os.Stat(s.cfg.VMKernel)
	if err != nil {
		return "", fmt.Errorf("identify the guest kernel: %w", err)
	}
	return fmt.Sprint(identityOf(info)), nil
}

func (s *Scheduler) checkSpareKernel(sp *spare) error {
	kernel, err := s.spareKernel()
	switch {
	case err != nil:
		return err
	case sp.kernel == "" && kernel != "":
		return errors.New("the server that made it did not record its guest kernel")
	case sp.kernel != kernel:
		return errors.New("the guest kernel changed since its VM booted")
	}
	return nil
}

// record is nil until the spare's sandbox is digested.
func (sp *spare) record() *spareRecord {
	if sp == nil || sp.spec == "" {
		return nil
	}
	return &spareRecord{Spec: sp.spec, Subsession: sp.target.subsession, Guest: sp.guest, Kernel: sp.kernel}
}

// spareLeft is the spare the last server made as run r, from its row and
// the record in its sidecar, or nil for a run that is none or has no record.
func spareLeft(r *domain.Run, rec *spareRecord) *spare {
	if !r.Spare || rec == nil {
		return nil
	}
	done := make(chan struct{})
	close(done)
	return &spare{
		member: r.MemberID,
		target: spareTarget{
			workspace: r.WorkspaceID, harness: r.Harness, account: r.AccountMember(),
			permission: cmp.Or(r.Permission, domain.PermissionDefault), limits: r.Limits, subsession: rec.Subsession,
		},
		cancel: func() {}, done: done, run: r.ID, since: r.CreatedAt,
		spec: rec.Spec, guest: rec.Guest, kernel: rec.Kernel,
	}
}

// leaveSpareHalted reports whether r is a spare the last server left
// waiting: halted, which a spare is once its agent is initialized and until
// a claim runs it, with that agent under a keeper, reserved for no
// subsession, by a server whose guest protocol this one speaks. It is then
// supervised as it stands, with nothing asked of its guest: recoverSpares
// keeps or removes it, and takeUpSpare attaches to its agent for a claim.
// Of any other spare it logs why recoverSpares removes it.
func (s *Scheduler) leaveSpareHalted(ctx context.Context, r *domain.Run, sc sidecar, cid runtime.ID) bool {
	if !r.Spare {
		return false
	}
	vms, halts := s.cfg.Runtime.(runtime.HaltRuntime)
	_, hides := s.cfg.Bus.(runHider)
	var reason string
	switch {
	case !halts || !hides:
		reason = "this server keeps no spare sessions"
	case sc.Spare == nil:
		reason = "the server that made it kept no record of it for the next"
	case sc.Spare.Guest != guest.Protocol:
		reason = fmt.Sprintf("its VM was started for guest protocol %d, and this server speaks %d", sc.Spare.Guest, guest.Protocol)
	case sc.Spare.Parent != "":
		reason = "it was made for the subsessions of one session, which no pool serves"
	case r.ParentRunID != "":
		reason = "it was reserved for a subsession"
	case sc.KillRequested:
		reason = "it was being removed"
	case sc.AgentKeeper == nil:
		reason = "its agent runs under no keeper for this server to attach to"
	case !vms.Halted(ctx, cid):
		reason = "it was still starting or being claimed"
	default:
		entry := s.adoptLiveSidecar(r, sc)
		s.mu.Lock()
		waits := entry != nil && entry.spare != nil
		if waits {
			entry.spare.ready, entry.spare.paused, entry.spare.detached = true, true, true
		}
		s.mu.Unlock()
		if waits {
			s.startSupervision(entry)
			return true
		}
		reason = "its session is taken up already"
	}
	slog.Info("scheduler: recovery: removed a spare session the last server left", "member", r.MemberID, "run", r.ID, "reason", reason)
	return false
}

// recoverSpares keeps for their members the spares the last server left
// waiting, and removes every other one it left, once recovery supervises
// again those that still ran.
func (s *Scheduler) recoverSpares(ctx context.Context) {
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
			if entry.spare == nil {
				entry.spare = &spare{member: run.MemberID, run: run.ID}
			}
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
	s.mu.Unlock()
	spares = slices.DeleteFunc(spares, elsewhere)
	// Newest first: at the limits the oldest go.
	slices.Reverse(spares)
	spares = slices.DeleteFunc(spares, func(run *domain.Run) bool { return s.keepSpare(ctx, run) })
	s.mu.Lock()
	s.wg.Add(len(spares))
	s.mu.Unlock()
	for _, run := range spares {
		go func() {
			defer s.wg.Done()
			s.removeSpareRun(run.ID)
		}()
	}
}

// keepSpare reports whether run, a spare the last server left waiting, is
// kept for its member's next launch of its kind: one a new spare of that
// kind could be made as now, inside the limits.
func (s *Scheduler) keepSpare(ctx context.Context, run *domain.Run) bool {
	s.mu.Lock()
	var sp *spare
	if entry := s.runs[run.ID]; entry != nil && entry.spare != nil && entry.spare.detached {
		sp = entry.spare
	}
	s.mu.Unlock()
	if sp == nil {
		return false
	}
	// Theirs before it is checked, so whatever removes a member's spares
	// meanwhile finds it.
	err := s.holdSpare(sp, run.CreatedAt)
	if err == nil {
		if err = s.spareAllowed(ctx, run, sp); err == nil {
			slog.Info("scheduler: recovery: kept a spare session the last server left", "member", run.MemberID, "run", run.ID, "age", time.Since(run.CreatedAt).Round(time.Second))
			return true
		}
		// A launch or a removal that took it meanwhile answers for it.
		if !s.unholdSpare(sp) {
			return true
		}
	}
	slog.Info("scheduler: recovery: removed a spare session the last server left", "member", run.MemberID, "run", run.ID, "reason", err)
	return false
}

// unholdSpare takes sp back from its member, with its kind of launch when
// that has no other spare, and reports whether sp was still theirs.
func (s *Scheduler) unholdSpare(sp *spare) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.members[sp.member]
	if m == nil || m.slots[sp.target] == nil {
		return false
	}
	slot := m.slots[sp.target]
	held := len(s.takeSpares(slot, func(other *spare) bool { return other == sp })) > 0
	if held && len(slot.spares) == 0 {
		delete(m.slots, sp.target)
	}
	return held
}

// spareAllowed checks run, the row of spare sp the last server made, as
// launch and provision check the start of a new spare of its kind: nothing
// that removes a spare was acted on while no server ran. What the claim
// compares with its launch, the sandbox and the profile snapshot among it,
// is compared there.
func (s *Scheduler) spareAllowed(ctx context.Context, run *domain.Run, sp *spare) error {
	if time.Since(run.CreatedAt) >= spareLife {
		return errors.New("it is older than a spare is kept")
	}
	member, account := run.MemberID, run.AccountMember()
	for _, id := range []domain.MemberID{member, account} {
		if _, err := s.cfg.Store.GetMember(ctx, id); err != nil {
			return err
		}
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	_, profile, _, err := s.command(ctx, run.WorkspaceID, member, account, run.Harness, run.Mode, false, "", "", "")
	if err != nil {
		return err
	}
	var opts domain.LaunchOptions
	if sp.target.subsession {
		// A subsession names the commit it starts from.
		opts.FromCommit = run.BaseCommit
	}
	if target, ok := spareTargetOf(run, ws, opts, profile, sp.target.subsession); !ok || target != sp.target {
		return errors.New("no spare stands in for its kind of launch")
	}
	if err = s.checkDefaultLoginShared(ctx, member, account, run.Harness); err != nil {
		return err
	}
	if err = s.checkLogin(ctx, run.WorkspaceID, member, account, run.Harness, profile, run.Mode); err != nil {
		return err
	}
	perUse, err := s.LoginPerUse(ctx, member, run.Account(), run.Harness)
	if err != nil {
		return err
	}
	if perUse {
		return errors.New("its login is billed per use")
	}
	if err = s.checkRunReach(ctx, run); err != nil {
		return err
	}
	if account == run.HomeMember() {
		return nil
	}
	if err = s.resolveRunAccount(ctx, run); err != nil {
		return err
	}
	return fallback.ResolveLoginUse(ctx, s.cfg.Store, run.HomeMember(), run.Account(), run.Harness, runWorkspaces(run))
}

// holdSpare gives sp, made at made, to its member as a spare of its kind,
// or says why they keep none more. A kind keeps those the last server left
// up to the depth of a kind with no burst, as this server knows of none.
func (s *Scheduler) holdSpare(sp *spare, made time.Time) error {
	// Check after adopting the halted VM, so removing it never wakes it,
	// but before putting it where a launch could claim it.
	if err := s.checkSpareKernel(sp); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.members == nil {
		s.members = make(map[domain.MemberID]*memberSpare)
	}
	m := s.members[sp.member]
	if m == nil {
		m = &memberSpare{slots: make(map[spareTarget]*spareSlot)}
		s.members[sp.member] = m
	}
	slot, kept := m.slots[sp.target], 0
	for _, other := range m.slots {
		kept += len(other.spares)
	}
	switch {
	case slot != nil && len(slot.spares) >= s.spareDepthOf(slot):
		return errors.New("its member keeps as many spares of its kind as they may")
	case kept >= spareMemberLimit || int(s.sparesKept.Load()) >= spareHostLimit:
		return errors.New("its member or the server keeps as many spares as it may")
	}
	if slot == nil {
		// The newest spare was made right after the last launch of its kind.
		slot = &spareSlot{last: made}
		m.slots[sp.target] = slot
	}
	// Recovery gives the newest first, and the one made first is in front.
	slot.spares = slices.Insert(slot.spares, 0, sp)
	s.sparesKept.Add(1)
	return nil
}

// takeUpSpare attaches to the agent of spare entry when the last server
// left it, and runs its VM again first: the agent waits initialized with no
// conversation, as the last server held it, for the claim to open one. It
// starts no agent, and does nothing to a spare this server made. Caller
// holds entry.lifecycleMu.
func (s *Scheduler) takeUpSpare(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	sp, cid := entry.spare, entry.containerID
	detached := sp != nil && sp.detached
	paused := detached && sp.paused
	s.mu.Unlock()
	if !detached {
		return nil
	}
	began := time.Now()
	if paused {
		if err := s.cfg.Runtime.(runtime.HaltRuntime).Unhalt(ctx, cid); err != nil {
			return fmt.Errorf("resume its VM: %w", err)
		}
		s.mu.Lock()
		sp.paused = false
		s.mu.Unlock()
	}
	resumed := time.Since(began)
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err != nil {
		return fmt.Errorf("attach to its sandbox: %w", err)
	}
	if err = s.cfg.Git.StartDiffWatch(ctx, entry.workspaceID, entry.runID); err != nil {
		slog.Warn("scheduler: restart diff watch", "run", entry.runID, "error", err)
	}
	// Resume connects to no agent in a spare.
	if err = s.resumeRecoveredAgent(ctx, entry, att); err == nil {
		err = s.acp.openRestored(ctx, entry, openHeld)
	}
	if err != nil {
		_ = att.Close()
		s.cfg.Git.StopDiffWatch(entry.runID)
		return fmt.Errorf("reattach to its agent: %w", err)
	}
	s.mu.Lock()
	sp.detached = false
	s.mu.Unlock()
	slog.Info("scheduler: took up a spare session the last server left", "run", entry.runID,
		"took", time.Since(began).Round(time.Millisecond), "resume", resumed.Round(time.Millisecond))
	return nil
}
