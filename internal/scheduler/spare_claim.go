package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// claimFor makes launch out of its member's spare for that kind of launch,
// or out of the one a subsession of parent was reserved under the session
// ID reserved of, and returns the run with its kind. It returns nil, nil
// for a launch that goes on cold. A subsession never does under a spare's
// ID: it gets errSpareMissed, and is launched again after AwaitSpare.
func (s *Scheduler) claimFor(ctx context.Context, launch *domain.Run, reserved, parent domain.RunID, ws *domain.Workspace, actor *domain.Member, profile harness.Profile, opts domain.LaunchOptions) (*domain.Run, spareTarget, error) {
	kind, spareable := spareTargetOf(launch, opts, profile, parent)
	switch {
	case reserved == "" && !spareable:
		// A launch no spare can stand in for leaves the member's spare.
		return nil, kind, nil
	case s.cachesBusy(launch.MemberID):
		// So does one that cannot be compared with the spare now.
		slog.Info("scheduler: launch left the spare sessions", "member", launch.MemberID, "reason", "the member's caches are busy")
		if reserved != "" {
			return nil, kind, fmt.Errorf("scheduler: start session %s: the member's caches are busy: %w", reserved, errSpareMissed)
		}
		return nil, kind, nil
	}
	if held := s.takeSpare(launch.MemberID, kind, reserved); held != nil {
		if claimed, err := s.claimSpare(ctx, held, kind, spareable, launch, ws, actor, profile, opts); claimed != nil || err != nil {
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
// base, and returns the run. It returns nil, nil for a miss, a launch that
// goes on cold: the spare differs and is removed. Until the spare's row is
// claimed nothing of it is visible, so every refusal before that is a
// miss; after it the launch is this run's, whatever happens.
func (s *Scheduler) claimSpare(ctx context.Context, sp *spare, target spareTarget, spareable bool, launch *domain.Run, ws *domain.Workspace, actor *domain.Member, profile harness.Profile, opts domain.LaunchOptions) (*domain.Run, error) {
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
	if differs == "" && !entry.lifecycleMu.TryLock() {
		differs = "its session is busy"
	}
	if differs != "" {
		miss(differs)
		return nil, nil
	}
	defer entry.lifecycleMu.Unlock()
	// The run forgets its agent session until the task has reached it, so a
	// server that restarts in between sends the task to a new one. The
	// sidecar goes first: a row claimed beside a sidecar that still names
	// the session would be taken up again without its task.
	s.mu.Lock()
	cid, session := entry.containerID, entry.agentSessionID
	entry.agentSessionID = ""
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	// The brake leaves a spare's VM alone, and must leave the session it
	// becomes alone until its agent has the task.
	defer s.needGuest(cid)()
	if err != nil {
		miss("claim its session: " + err.Error())
		return nil, nil
	}
	s.mu.Lock()
	paused, waited := sp.paused, time.Since(sp.since)
	s.mu.Unlock()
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
	// The spare started at an older commit of the launch's base branch.
	// Its checkout takes the commits since as a pull does, so the
	// session's changes count from the launch's base.
	advancing := time.Now()
	if run.BaseCommit != launch.BaseCommit {
		if err = s.advanceSpare(ctx, cid, run.ID, launch.BaseCommit); err != nil {
			miss("bring its checkout to the launch's base: " + err.Error())
			return nil, nil
		}
		run.BaseCommit = launch.BaseCommit
	}
	advanced := time.Since(advancing)
	// The choice is written while the row is still a spare's, as a cold
	// launch writes it before the session has a name.
	if err = s.recordLaunchChoice(ctx, run.ID, launch.MemberID, opts); err != nil {
		miss("record the launch's permission prompts choice: " + err.Error())
		return nil, nil
	}
	// The branch is made last before the row is claimed with it: until
	// then the workspace's repository shows nothing of the spare, and the
	// removal of a spare whose claim stops here deletes the branch.
	made := run.Branch
	// A git stopped between its ref writes would leave both the branch and
	// the spare's hidden ref, so a launch that is cancelled does not stop it.
	if run.Branch, err = s.cfg.Git.NameRunBranch(context.WithoutCancel(ctx), run.ID, run.Task); err != nil {
		miss("name its branch: " + err.Error())
		return nil, nil
	}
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
			id, compared, readied := run.ID, resuming.Sub(began), time.Since(advancing)-advanced
			err = s.acp.claim(ctx, entry, run, profile, session, func(returned time.Time, task ...any) {
				slog.Info("scheduler: launch claimed the spare session", append([]any{"member", sp.member, "run", id,
					"took", returned.Sub(began).Round(time.Millisecond), "compare", compared.Round(time.Millisecond),
					"resume", resumed.Round(time.Millisecond), "base", advanced.Round(time.Millisecond),
					"session", readied.Round(time.Millisecond), "waited", waited.Round(time.Second)}, task...)...)
			})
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

// advanceSpare fast-forwards the checkout in spare run's VM to commit.
func (s *Scheduler) advanceSpare(ctx context.Context, cid runtime.ID, run domain.RunID, commit string) error {
	if err := s.cfg.Git.AdvanceSpareBase(ctx, run, commit); err != nil {
		return err
	}
	code, _, stderr, err := s.cfg.Runtime.Exec(ctx, cid, []string{"git", "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", "--quiet", commit}, s.cfg.WorktreeMount)
	if err == nil && code != 0 {
		err = fmt.Errorf("git merge --ff-only exited %d: %s", code, strings.TrimSpace(stderr))
	}
	return err
}

// spareFor compares sp with the session a cold launch would make of launch
// now. It returns the spare's row carrying the launch's own fields, its
// entry and the launch's environment plan, or what differs.
func (s *Scheduler) spareFor(ctx context.Context, sp *spare, launch *domain.Run, ws *domain.Workspace, actor *domain.Member, profile harness.Profile) (*domain.Run, *supervised, *EnvironmentPlan, string) {
	run, err := s.cfg.Store.GetRun(ctx, sp.run)
	if err != nil {
		return nil, nil, nil, "read its session: " + err.Error()
	}
	s.mu.Lock()
	entry := s.runs[sp.run]
	live := entry != nil && entry.spare == sp && !entry.status.Terminal() && !entry.paused && !entry.killRequested && !entry.finalizing
	s.mu.Unlock()
	if _, liveErr, _ := s.acp.liveNow(sp.run); !run.Spare || !live || liveErr != nil {
		return nil, nil, nil, "its session ended"
	}
	switch {
	case run.MemberID != launch.MemberID || run.Account() != launch.Account():
		return nil, nil, nil, "another member or account"
	case run.WorkspaceID != launch.WorkspaceID:
		return nil, nil, nil, "another workspace"
	case run.Harness != launch.Harness || run.Mode != launch.Mode:
		return nil, nil, nil, "another agent or mode"
	case run.BaseBranch != launch.BaseBranch:
		return nil, nil, nil, "another base branch"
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
	// Never waited for: the launch holds its caller's admission, and
	// another start of the member's may hold the lock through a VM boot.
	if s.cfg.Homes != nil {
		unlock, ok := s.cfg.Homes.TryLockCaches(run.HomeMember())
		if !ok {
			return nil, nil, nil, "the member's caches are busy"
		}
		defer unlock()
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

// claim gives the open session of a claimed spare what the launch chose,
// without starting its agent again and without holding the launch, as the
// open of a new session does: the model and effort, then the task as its
// first prompt. session is the agent session the run forgot for the claim,
// recorded again once it has the task. claimed then gets when the launch was
// let go and what giving the task took.
func (d *acpDriver) claim(ctx context.Context, entry *supervised, run *domain.Run, profile harness.Profile, session string, claimed func(returned time.Time, task ...any)) error {
	sess, err, _ := d.liveNow(run.ID)
	if err != nil {
		return err
	}
	// The launch returns its own copy of the row.
	row := *run
	run = &row
	ctx = context.WithoutCancel(ctx)
	give := func() []any {
		timed, cancel := context.WithTimeout(ctx, acpConnectTimeout)
		defer cancel()
		began := time.Now()
		_, _ = d.setModelAndEffort(timed, sess, run, profile, false)
		task := []any{"model_effort", time.Since(began).Round(time.Millisecond)}
		d.s.mu.Lock()
		coordDir := entry.coordDir
		d.s.mu.Unlock()
		if coordDir != "" {
			d.noteInstructions(timed, run, profile.ACPSystemPrompt)
		}
		if run.Task != "" {
			// An agent that takes no system prompt is still owed its
			// instructions, which go with its first prompt.
			instructions, settle := d.claimInstructions(run.ID, sess)
			prompt := []acp.ContentBlock{acp.TextBlock(withInstructions(run.Task, instructions))}
			sending := time.Now()
			receipt, err := sess.Prompt(timed, prompt, false, func(_ bool, taken error) { settle(taken) })
			accepted := "agent"
			switch {
			case err != nil:
				accepted = "no"
				settle(err)
				slog.Warn("scheduler: send the task to the agent", "run", run.ID, "error", err)
			case receipt.Grace:
				accepted = "grace"
			}
			task = append(task, "prompt", time.Since(sending).Round(time.Millisecond), "prompt_accepted", accepted)
		}
		if err := d.s.cfg.Store.SetRunAgentSession(timed, run.ID, session); err != nil {
			slog.Warn("scheduler: record agent session", "run", run.ID, "error", err)
		}
		d.record(entry, func() { entry.agentSessionID = session })
		return task
	}
	returned := time.Now()
	if !d.behindLaunch(entry, func() { claimed(returned, give()...) }) {
		unlock := d.lockOp(run.ID)
		task := give()
		unlock()
		claimed(time.Now(), task...)
	}
	return nil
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
