package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// claimLockWait is how long a member's own launch waits for their cache
// lock when a spare of its kind waits and no other launch of theirs is
// under way. The server's own upkeep holds the lock for milliseconds: a
// cache sweep, and each session of the member's that ends. Another launch
// of theirs holds it through a VM boot, which no launch waits for: the
// caller's admission is held meanwhile, and every launch on the server
// takes that.
const claimLockWait = 250 * time.Millisecond

// lockCachesForClaim takes member's cache lock for a claim. It reports false
// when the lock is still held after wait.
func (s *Scheduler) lockCachesForClaim(ctx context.Context, member domain.MemberID, wait time.Duration) (func(), bool) {
	if s.cfg.Homes == nil {
		return func() {}, true
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		if unlock, free := s.cfg.Homes.TryLockCaches(member); free {
			return unlock, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(time.Millisecond):
		}
	}
}

// claimFor makes launch out of one of its member's spares for that kind of
// launch, or out of the one a subsession of parent was reserved under the
// session ID reserved of, and returns the run with its kind. It returns nil, nil
// for a launch that goes on cold. A subsession never does under a spare's
// ID: it gets errSpareMissed, and is launched again after AwaitSpare.
func (s *Scheduler) claimFor(ctx context.Context, launch *domain.Run, reserved, parent domain.RunID, ws *domain.Workspace, actor *domain.Member, profile harness.Profile, opts domain.LaunchOptions) (*domain.Run, spareTarget, error) {
	kind, spareable := spareTargetOf(launch, ws, opts, profile, parent != "")
	if spareable && parent == "" {
		// No spare is carried: a launch the launch rule carries goes on cold,
		// where its insert marks it.
		carried, err := s.cfg.Store.CarriedAtLaunch(ctx, launch)
		if err != nil {
			return nil, kind, fmt.Errorf("scheduler: decide whether the session is carried from its launch: %w", err)
		}
		spareable = !carried
	}
	if confiner := s.confiner(); spareable && confiner != nil {
		// Every spare's sandbox started unconfined.
		child := *launch
		child.ParentRunID = parent
		wanted, err := confiner.Wanted(ctx, &child)
		if err != nil {
			return nil, kind, fmt.Errorf("scheduler: decide whether the session runs as a carried session: %w", err)
		}
		spareable = !wanted
	}
	if reserved == "" && !spareable {
		// A launch no spare can stand in for leaves the member's spare.
		return nil, kind, nil
	}
	// A subsession waits for the lock in AwaitSpare, where its caller has
	// released its admission.
	var wait time.Duration
	if reserved == "" {
		ready, alone := s.spareReadyFor(launch.MemberID, kind)
		if !ready {
			return nil, kind, nil
		}
		if alone {
			wait = claimLockWait
		}
	}
	// The spare is compared under the member's cache lock, taken before the
	// spare is: a holder that came between would remove it as a miss. A
	// launch that finds it still held after the wait leaves the spare too.
	unlock, free := s.lockCachesForClaim(ctx, launch.MemberID, wait)
	if !free {
		slog.Info("scheduler: launch left the spare sessions", "member", launch.MemberID, "reason", "the member's caches are busy", "waited", wait)
		if reserved != "" {
			return nil, kind, fmt.Errorf("scheduler: start session %s: the member's caches are busy: %w", reserved, errSpareMissed)
		}
		return nil, kind, nil
	}
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	if held := s.takeSpare(launch.MemberID, kind, reserved); held != nil {
		if claimed, err := s.claimSpare(ctx, held, kind, spareable, launch, ws, actor, profile, opts, unlock); claimed != nil || err != nil {
			return claimed, kind, err
		}
	}
	// The subsession starts under the ID of the spare it missed once that
	// is gone, which its caller's admission is not held for.
	if reserved != "" {
		return nil, kind, fmt.Errorf("scheduler: start session %s: its spare session is being removed: %w", reserved, errSpareMissed)
	}
	return nil, kind, nil
}

// claimSpare makes launch, of kind target, out of its member's spare sp
// when the spare is the session a cold launch would start now but for its
// base, which the claim then switches it to, and returns the run. It returns nil, nil for a miss, a launch that
// goes on cold: the spare differs and is removed. Until the spare's row is
// claimed nothing of it is visible, so every refusal before that is a
// miss; after it the launch is this run's, whatever happens. The caller
// holds the member's cache lock, which unlockCaches releases once the spare
// is compared.
func (s *Scheduler) claimSpare(ctx context.Context, sp *spare, target spareTarget, spareable bool, launch *domain.Run, ws *domain.Workspace, actor *domain.Member, profile harness.Profile, opts domain.LaunchOptions, unlockCaches func()) (*domain.Run, error) {
	began := time.Now()
	miss := func(reason string) {
		slog.Info("scheduler: launch missed the spare session", "member", sp.member, "run", sp.run, "reason", reason)
		s.goRemoveSpare(sp)
	}
	if !spareable || sp.target != target {
		miss("another kind of launch")
		return nil, nil
	}
	run, entry, plan, differs := s.spareFor(ctx, sp, launch, ws, actor, profile)
	unlockCaches()
	if differs == "" && !entry.lifecycleMu.TryLock() {
		differs = "its session is busy"
	}
	if differs != "" {
		miss(differs)
		return nil, nil
	}
	defer entry.lifecycleMu.Unlock()
	if err := s.takeUpSpare(ctx, entry); err != nil {
		miss(err.Error())
		return nil, nil
	}
	s.mu.Lock()
	cid, paused, waited := entry.containerID, sp.paused, time.Since(sp.since)
	s.mu.Unlock()
	// The brake leaves a spare's VM alone, and must leave the session it
	// becomes alone until its agent has the task.
	defer s.needGuest(cid)()
	var err error
	resuming := time.Now()
	if paused {
		if err = s.cfg.Runtime.(runtime.HaltRuntime).Unhalt(ctx, cid); err != nil {
			miss("resume its VM: " + err.Error())
			return nil, nil
		}
		s.mu.Lock()
		sp.paused = false
		s.mu.Unlock()
	}
	resumed := time.Since(resuming)
	// The spare started at the head of its workspace's base branch, and the
	// launch starts from another commit or branch, as every subsession
	// does. It becomes the session a launch from that base starts, which
	// its workspace's setup would have run in: its agent has opened no
	// conversation yet, and opens it in the switched checkout.
	switching := time.Now()
	var baseSteps []guest.Step
	if run.BaseCommit != launch.BaseCommit || run.BaseBranch != launch.BaseBranch {
		if plan.SetupScript != "" {
			miss("its workspace's setup ran at another commit than the launch's base")
			return nil, nil
		}
		if baseSteps, err = s.cfg.Git.SwitchSpareBase(ctx, run.ID, launch.BaseCommit, launch.BaseBranch); err != nil {
			miss("switch its checkout to the launch's base: " + err.Error())
			return nil, nil
		}
		run.BaseCommit, run.BaseBranch = launch.BaseCommit, launch.BaseBranch
	}
	switched := time.Since(switching)
	// The choice is written while the row is still a spare's, as a cold
	// launch writes it before the session has a name.
	if err = s.recordLaunchChoice(ctx, run.ID, launch.MemberID, opts); err != nil {
		miss("record the launch's permission prompts choice: " + err.Error())
		return nil, nil
	}
	// The open that gives the claimed session its first conversation does
	// so under the session's ownership. The claim takes it here, under the
	// session's lifecycle lock, with a try that never waits: nothing holds
	// the ownership of a spare not yet claimed.
	if s.packsIn(ws) {
		release, holdErr := s.tryHoldOwnership(run.ID)
		if holdErr != nil {
			miss("hold its ownership: " + holdErr.Error())
			return nil, nil
		}
		s.keepLaunchHold(run.ID, release)
		defer s.dropLaunchHold(run.ID)
	}
	// The branch is made last before the row is claimed with it: until
	// then the workspace's repository shows nothing of the spare, and the
	// removal of a spare whose claim stops here deletes the branch.
	made := run.Branch
	// A git stopped between its ref writes would leave both the branch and
	// the spare's hidden ref, so a launch that is cancelled does not stop it.
	if run.Branch, err = s.cfg.Git.NameRunBranch(context.WithoutCancel(ctx), run.ID, ws.BranchPrefix, run.Task, opts.Branch); err != nil {
		miss("name its branch: " + err.Error())
		// A cold launch could not take the name either.
		if errors.Is(err, gitengine.ErrBranchName) {
			return nil, launchBranchError(err)
		}
		return nil, nil
	}
	run.BranchSource, run.InPerson = launch.BranchSource, launch.InPerson
	if err = s.cfg.Store.ClaimSpareRun(ctx, run); err != nil {
		miss("claim its session: " + err.Error())
		// The limit refuses a cold launch too: the launch ends here, and
		// never waits behind others as one refused for room would.
		if limit := (*store.LiveSessionLimitError)(nil); errors.As(err, &limit) {
			return nil, err
		}
		return nil, nil
	}
	s.cfg.Bus.(runHider).Show(run.ID)
	// Only now, when nothing can remove the run as a spare, may its cache
	// be published.
	if err = s.cfg.Runtime.(runtime.CacheRuntime).PublishCache(ctx, cid); err != nil {
		slog.Warn("scheduler: the claimed session's cache stays unpublished", "run", run.ID, "error", err)
	}
	if opts.Created != nil {
		opts.Created(run.ID)
	}
	if opts.Admitted != nil {
		opts.Admitted()
	}
	s.noteLaunchChoice(ctx, run, launch.MemberID, opts)
	s.mu.Lock()
	// The VM is the member's now.
	s.endSpareVMLocked(sp)
	entry.spare, entry.task, entry.status, entry.startedAt = nil, run.Task, domain.RunQueued, time.Now().UTC()
	err = s.transitionLocked(ctx, run.ID, run.WorkspaceID, domain.RunQueued, domain.RunProvisioning, "", actor.ID)
	if err == nil {
		err = s.transitionLocked(ctx, run.ID, run.WorkspaceID, domain.RunProvisioning, domain.RunRunning, plan.ImageNotice, actor.ID)
	}
	s.mu.Unlock()
	s.noteUsage("claimed")
	if err == nil {
		// updateHarness writes the member's cache records, under their
		// cache lock. It is never waited for: an update that is due and
		// skipped here starts with the member's next launch.
		unlock, locked := func() {}, true
		if s.cfg.Homes != nil {
			unlock, locked = s.cfg.Homes.TryLockCaches(run.HomeMember())
		}
		if locked {
			s.updateHarness(run, plan, profile)
			unlock()
		}
		// The checkout in the VM takes the branch's name before the task
		// reaches the agent.
		if run.Branch != made {
			var code int
			var stderr string
			code, _, stderr, err = s.cfg.Runtime.Exec(ctx, cid, []string{"git", "branch", "-m", made, run.Branch}, s.cfg.WorktreeMount)
			if err == nil && code != 0 {
				err = fmt.Errorf("git branch -m exited %d: %s", code, strings.TrimSpace(stderr))
			}
		}
		if err == nil {
			err = s.claimPack(ctx, entry, run, ws, profile)
		}
		if err == nil {
			readied := time.Since(switching) - switched
			// The agent, which waits initialized, opens its conversation
			// now, as a new session's does, without holding the launch.
			if !s.acp.openBehindLaunch(ctx, entry) {
				s.acp.connect(ctx, entry, openNew)
			}
			line := []any{"member", sp.member, "run", run.ID,
				"took", time.Since(began).Round(time.Millisecond), "compare", resuming.Sub(began).Round(time.Millisecond),
				"resume", resumed.Round(time.Millisecond), "base", switched.Round(time.Millisecond),
				"session", readied.Round(time.Millisecond), "waited", waited.Round(time.Second)}
			for _, step := range baseSteps {
				line = append(line, "base_"+step.Name, step.Took.Round(time.Millisecond))
			}
			slog.Info("scheduler: launch claimed the spare session", line...)
		}
	}
	if err != nil {
		// The run is the member's now: it ends as a session whose sandbox
		// stopped, which supervision records.
		if stopErr := s.cfg.Runtime.Stop(context.WithoutCancel(ctx), cid, s.cfg.StopGrace); stopErr != nil {
			err = errors.Join(err, fmt.Errorf("stop its sandbox: %w", stopErr))
		}
		return nil, fmt.Errorf("session %s failed: claim the spare session: %w", run.ID, err)
	}
	run.Status = domain.RunRunning
	s.leaveIfRevoked(ctx, entry, run)
	return s.freshen(ctx, run), nil
}

// claimPack gives the session a launch claimed its context pack before
// the launch returns, as a cold launch's provision resolves it, under
// the knowledge switch the launch read in ws.
func (s *Scheduler) claimPack(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, profile harness.Profile) error {
	packed := s.packsIn(ws)
	var pack *contextPack
	if packed {
		var err error
		if pack, err = s.resolvePack(ctx, run, acpLaunchRoute(profile), s.whileStanding(ctx, run, nil)); errors.Is(err, errPackWithdrawn) {
			pack, packed, err = nil, !errors.Is(err, errKnowledgeOff), nil
		}
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	entry.packed, entry.launchPack = packed, pack
	s.mu.Unlock()
	return nil
}

// spareFor compares sp with the session a cold launch would make of launch
// now. It returns the spare's row carrying the launch's own fields, its
// entry and the launch's environment plan, or what differs. The caller
// holds the member's cache lock.
func (s *Scheduler) spareFor(ctx context.Context, sp *spare, launch *domain.Run, ws *domain.Workspace, actor *domain.Member, profile harness.Profile) (*domain.Run, *supervised, *EnvironmentPlan, string) {
	run, err := s.cfg.Store.GetRun(ctx, sp.run)
	if err != nil {
		return nil, nil, nil, "read its session: " + err.Error()
	}
	s.mu.Lock()
	entry := s.runs[sp.run]
	live := entry != nil && entry.spare == sp && !entry.status.Terminal() && !entry.paused && !entry.killRequested && !entry.finalizing
	detached := sp.detached
	s.mu.Unlock()
	// One the last server left has its agent taken up under the claim.
	if held, _ := s.acp.holds(sp.run); !run.Spare || !live || held == nil && !detached {
		return nil, nil, nil, "its session ended"
	}
	switch {
	case run.MemberID != launch.MemberID || run.Account() != launch.Account():
		return nil, nil, nil, "another member or account"
	case run.PromptPolicy != launch.PromptPolicy:
		return nil, nil, nil, "another permission prompt setting"
	case run.WorkspaceID != launch.WorkspaceID:
		return nil, nil, nil, "another workspace"
	case run.Harness != launch.Harness || run.Mode != launch.Mode:
		return nil, nil, nil, "another agent or mode"
	}
	if s.cfg.Profiles != nil {
		latest, latestErr := s.cfg.Profiles.Latest(ctx, string(run.MemberID), run.Harness)
		if latestErr != nil && !errors.Is(latestErr, store.ErrNotFound) {
			return nil, nil, nil, "read the member's profile: " + latestErr.Error()
		}
		if latestErr == nil && latest.ID != run.ProfileSnapshotID || latestErr != nil && run.ProfileSnapshotID != "" {
			return nil, nil, nil, "the member's profile changed"
		}
	}
	run.Task, run.Model, run.Effort, run.Fallback, run.Via = launch.Task, launch.Model, launch.Effort, launch.Fallback, launch.Via
	run.BaseSource, run.BaseCheckedAt = launch.BaseSource, launch.BaseCheckedAt
	if err = s.checkRunReach(ctx, run); err != nil {
		return nil, nil, nil, "check workspace access: " + err.Error()
	}
	plan, err := s.BuildEnvironmentPlan(ctx, run, ws, actor, profile, EnvironmentPurposeRun)
	if err != nil {
		return nil, nil, nil, "plan its environment: " + err.Error()
	}
	spec, err := s.specDigest(ctx, run, actor, plan)
	if err != nil {
		return nil, nil, nil, err.Error()
	}
	if spec != sp.spec {
		return nil, nil, nil, "the session's environment changed"
	}
	return run, entry, plan, ""
}

// noteInstructions records on the timeline how a new session was given its
// run instructions.
func (d *acpDriver) noteInstructions(ctx context.Context, run *domain.Run, systemPrompt bool) {
	c := d.s.coordinationSeam()
	if c == nil || !c.enabled {
		return
	}
	channel := "first message"
	if systemPrompt {
		channel = "system prompt"
	}
	d.s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "session instructions: "+channel)
}
