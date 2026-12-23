package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// imageUserResolver is implemented by *runtime.Docker. Runtimes without it
// run images as their default user (root).
type imageUserResolver interface {
	ImageUser(ctx context.Context, ref string) (string, error)
}

// resolveContainerUser resolves root to "" (the image default) so
// Spec.User is only set when it matters.
func (s *Scheduler) resolveContainerUser(ctx context.Context, image string) (string, error) {
	var imageUser string
	if r, ok := s.cfg.Runtime.(imageUserResolver); ok {
		u, err := r.ImageUser(ctx, image)
		if err != nil {
			return "", err
		}
		imageUser = u
	}
	user, err := harness.ResolveUser(imageUser)
	if err != nil {
		return "", err
	}
	if user == "0:0" {
		return "", nil
	}
	return user, nil
}

// reserveCredentialUser atomically reserves the uid:gid for a container that
// mounts home and login's login paths. A conflicting live reservation refuses
// it, so no ownership pass can take a home or shared login from a live
// container or flip a login between two recipients.
func (s *Scheduler) reserveCredentialUser(home, login domain.MemberID, user string, sharedHome bool, owner string, run *supervised) (*credentialUserReservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncRunUserReservationsLocked()
	if !sharedHome || user == "" {
		if run != nil {
			run.runUser = user
		}
		return nil, nil
	}
	if err := s.reservationConflictLocked(home, login, user, owner); err != nil {
		return nil, err
	}
	reservation := &credentialUserReservation{
		home:  home,
		login: login,
		user:  user,
		owner: owner,
		run:   run,
	}
	s.credentialUsers[reservation] = struct{}{}
	if run != nil {
		run.runUser = user
		run.userReservation = reservation
	}
	return reservation, nil
}

// syncRunUserReservationsLocked folds recovered runs and live terminals into
// the registry. Stale reservations are dropped once their container leaves
// it, except a terminal reservation pending registration.
func (s *Scheduler) syncRunUserReservationsLocked() {
	if s.credentialUsers == nil {
		s.credentialUsers = make(map[*credentialUserReservation]struct{})
	}
	for reservation := range s.credentialUsers {
		if reservation.run != nil {
			if s.runs[reservation.run.runID] == reservation.run && reservation.run.runUser != "" {
				reservation.user = reservation.run.runUser
				continue
			}
			if reservation.run.userReservation == reservation {
				reservation.run.userReservation = nil
			}
			delete(s.credentialUsers, reservation)
			continue
		}
		if reservation.terminal == nil {
			continue
		}
		if reservation.pending {
			continue
		}
		if s.terminals[reservation.terminal.member] == reservation.terminal && reservation.terminal.runUser != "" {
			continue
		}
		if reservation.terminal.userReservation == reservation {
			reservation.terminal.userReservation = nil
		}
		delete(s.credentialUsers, reservation)
	}
	for _, entry := range s.runs {
		if entry.runUser == "" || entry.userReservation != nil {
			continue
		}
		reservation := &credentialUserReservation{
			home:  entry.memberID,
			login: entry.loginMember,
			user:  entry.runUser,
			owner: "live session " + string(entry.runID),
			run:   entry,
		}
		s.credentialUsers[reservation] = struct{}{}
		entry.userReservation = reservation
	}
}

// reservationConflictLocked: the caller must hold s.mu and have synced the
// reservations.
func (s *Scheduler) reservationConflictLocked(home, login domain.MemberID, user, owner string) error {
	for other := range s.credentialUsers {
		if !other.blocks(home, login, user) {
			continue
		}
		if other.home == home {
			return fmt.Errorf("member's environment home %s is reserved by %s as user %s, but %s resolved user %s; concurrent sandboxes for the same member must share one uid:gid mapping",
				home, other.holder(), other.user, owner, user)
		}
		return fmt.Errorf("the login %s shares is held by %s as user %s, but %s resolved user %s; a session on a shared account must use the uid:gid of the owner's live sandboxes and of other sessions on that login",
			login, other.holder(), other.user, owner, user)
	}
	return nil
}

func (s *Scheduler) reserveTerminalUser(ctx context.Context, entry *terminalSupervision, user string) error {
	if user == "" {
		return nil
	}
	lookupErr := s.resolveStaleRunUsers(ctx, entry.member, "", user)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncRunUserReservationsLocked()
	for other := range s.credentialUsers {
		if other.blocks(entry.member, "", user) {
			return withLookupError(fmt.Errorf("member's environment home %s is reserved by %s as user %s, but environment terminal resolved user %s; concurrent sandboxes for the same member must share one uid:gid mapping",
				entry.member, other.holder(), other.user, user), lookupErr)
		}
	}
	reservation := &credentialUserReservation{
		home:     entry.member,
		user:     user,
		owner:    "environment terminal " + string(entry.member),
		terminal: entry,
		pending:  true,
	}
	s.credentialUsers[reservation] = struct{}{}
	entry.runUser = user
	entry.userReservation = reservation
	return nil
}

// reserveRunUser records the resolved run user and reserves its writable
// member home and shared login for the full live-run registry lifetime.
func (s *Scheduler) reserveRunUser(ctx context.Context, entry *supervised, user string, sharedHome bool) error {
	var lookupErr error
	if sharedHome && user != "" {
		lookupErr = s.resolveStaleRunUsers(ctx, entry.memberID, entry.loginMember, user)
	}
	_, err := s.reserveCredentialUser(entry.memberID, entry.loginMember, user, sharedHome, "live session "+string(entry.runID), entry)
	return withLookupError(err, lookupErr)
}

// releaseGoneRunUser drops the reservation of a run whose container the
// runtime confirmed gone, while its cleanup may still retry.
func (s *Scheduler) releaseGoneRunUser(entry *supervised) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry || entry.runUser == "" {
		return nil
	}
	entry.runUser = ""
	s.syncRunUserReservationsLocked()
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		return fmt.Errorf("persist the released user of session %s: %w", entry.runID, err)
	}
	return nil
}

func withLookupError(conflict, lookup error) error {
	if conflict == nil || lookup == nil {
		return conflict
	}
	return fmt.Errorf("%w; %w", conflict, lookup)
}

// resolveStaleRunUsers asks the runtime for the container of every closed,
// retained or unidentified run whose reservation would keep user from home
// or login. A gone container mounts nothing and releases its reservation; an
// existing one reserves its real user, so a genuine conflict still refuses.
// A failed lookup leaves the reservation standing and is returned.
func (s *Scheduler) resolveStaleRunUsers(ctx context.Context, home, login domain.MemberID, user string) error {
	type candidate struct {
		entry *supervised
		cid   runtime.ID
		user  string
	}
	var candidates []candidate
	s.mu.Lock()
	s.syncRunUserReservationsLocked()
	for other := range s.credentialUsers {
		e := other.run
		if e == nil || !other.blocks(home, login, user) {
			continue
		}
		if e.runUser == unknownRecoveryRunUser || e.destroyPending || e.end != nil {
			candidates = append(candidates, candidate{e, e.containerID, e.runUser})
		}
	}
	s.mu.Unlock()
	var errs []error
	for _, c := range candidates {
		info, err := s.runContainerInfo(ctx, c.entry.runID, c.cid)
		if err != nil {
			errs = append(errs, fmt.Errorf("look up the sandbox of session %s: %w", c.entry.runID, err))
			continue
		}
		resolved := normalizeRecoveryRunUser(info.User)
		s.mu.Lock()
		if s.runs[c.entry.runID] == c.entry && c.entry.containerID == c.cid && c.entry.runUser == c.user && resolved != c.user {
			c.entry.runUser = resolved
			s.syncRunUserReservationsLocked()
			if err := s.writeSidecar(c.entry.sidecar()); err != nil {
				errs = append(errs, fmt.Errorf("persist the resolved user of session %s: %w", c.entry.runID, err))
			}
		}
		s.mu.Unlock()
	}
	return errors.Join(errs...)
}

// errKillRequested aborts provisioning when a Kill was accepted for the
// in-flight run; failProvisioning turns it into abandoned ("killed").
var errKillRequested = errors.New("scheduler: kill requested during provisioning")

// Launch uses a strict base capture; callers that accept a displayed cached
// base use LaunchWithOptions.
func (s *Scheduler) Launch(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode) (*domain.Run, error) {
	return s.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, domain.LaunchOptions{})
}

// LaunchWithOptions captures the base before the run row is created, so a
// failed capture leaves no durable or in-memory run state.
func (s *Scheduler) LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	return s.launch(ctx, workspace, member, account, task, harness, mode, opts, nil)
}

// launch makes a member's session, from their spare when it is the session
// this launch would make, or with sp the spare a later launch may claim.
func (s *Scheduler) launch(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions, sp *spare) (made *domain.Run, err error) {
	if err = s.checkCompute(); err != nil {
		return nil, err
	}
	ctx = runtime.WithSteps(ctx)
	var target *spareTarget
	admitted := func() {}
	if sp == nil {
		// Held from before the base is captured, so a server update waits
		// for this launch or refuses it, and never cuts it.
		if admitted, err = s.admitStart(ctx); err != nil {
			return nil, err
		}
		defer admitted()
		ended := s.launchBegan(member)
		defer func() { ended(made, target, s.SpareMissed(err)) }()
	}
	for _, id := range append([]domain.WorkspaceID{workspace}, opts.ExtraWorkspaces...) {
		lock := s.workspaceLock(id)
		lock.RLock()
		defer lock.RUnlock()
	}
	if mode == "" {
		mode = domain.LaunchTUI
	}
	extraRepos, err := s.resolveExtras(ctx, opts.ExtraWorkspaces)
	if err != nil {
		return nil, err
	}
	// The launch reads its workspace once: the knowledge switch it finds
	// decides both its command and the pack its provision resolves.
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	argv, profile, acp, err := s.command(ctx, workspace, member, account, harness, mode, sp == nil && s.packsIn(ws), task, opts.Model, opts.Effort, extraRepos...)
	if err != nil {
		return nil, err
	}
	actor, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, err
	}
	if _, accountErr := s.cfg.Store.GetMember(ctx, account); accountErr != nil {
		return nil, accountErr
	}
	// A reserved identity that already has a run is a replay: its base was
	// captured on the original handoff, and a new fetch could fail or differ.
	reservedID := opts.ReservedRunID
	// parent is the session this launch is a subsession of, and reserved
	// the spare's session ID that subsession was reserved under.
	var parent, reserved domain.RunID
	if reservedID != "" {
		existing, getErr := s.cfg.Store.GetRun(ctx, reservedID)
		if getErr == nil && existing.Spare {
			reserved, parent = reservedID, existing.ParentRunID
		} else if getErr == nil {
			requested := &domain.Run{
				ID: reservedID, WorkspaceID: workspace,
				MemberID: member, AccountMemberID: account, AccountLogin: opts.AccountLogin, Task: task,
				Harness: harness, Mode: mode, Model: opts.Model, Effort: opts.Effort,
			}
			if !sameReservedRun(existing, requested) || (opts.CachedBase != "" && opts.CachedBase != existing.BaseCommit) {
				return nil, errors.New("scheduler: reserved session does not match launch request")
			}
			return s.freshen(ctx, existing), nil
		}
		if getErr != nil && !errors.Is(getErr, store.ErrNotFound) {
			return nil, getErr
		}
	}
	if harness == "codex" && opts.AccountLogin.Added() {
		opts.Fallback = domain.AccountFallback{Disabled: true}
		err = s.checkCodexSelection(ctx, member, domain.Account{Member: account, Login: opts.AccountLogin}, workspace, opts.Permission, reservedID)
	} else if opts.AccountLogin.Added() {
		err = s.checkAddedLogin(ctx, member, domain.Account{Member: account, Login: opts.AccountLogin}, harness, opts.Permission == domain.PermissionIsolated)
		if err == nil {
			var payer string
			if payer, err = s.loginPayer(ctx, workspace, member, harness, profile, mode); err == nil && payer != "" {
				err = EnvironmentPays(opts.AccountLogin, payer)
			}
		}
	} else if err = s.checkDefaultLoginShared(ctx, member, account, harness); err == nil {
		err = s.checkLogin(ctx, workspace, member, account, harness, profile, mode)
	}
	if err != nil {
		return nil, err
	}
	if err = s.operatorLogin(member, domain.Account{Member: account, Login: opts.AccountLogin}, harness); err != nil {
		return nil, err
	}
	perUse, err := s.LoginPerUse(ctx, member, domain.Account{Member: account, Login: opts.AccountLogin}, harness)
	if err != nil {
		return nil, err
	}
	var awake awakeHold
	if sp == nil {
		if err = s.cfg.Store.CheckLiveSessionLimit(ctx, member); err != nil {
			return nil, err
		}
		if err = s.checkCPUFloor(ctx, opts.Limits); err != nil {
			return nil, err
		}
		ask := domain.StartAsk{Run: reservedID, Member: member, Unattended: opts.Unattended || opts.Scheduled, AskedAt: opts.AskedAt}
		if opts.Scheduled {
			if err = s.scheduledInTime(ctx, ask); err != nil {
				return nil, err
			}
		}
		if awake, err = s.admitLaunch(ctx, ask); err != nil {
			return nil, err
		}
		// The session's record shows it awake once the launch returns.
		defer awake.release()
	}
	if sp != nil || reserved != "" || s.cfg.Helpers == nil || !s.cfg.PlaceHelpers {
		// A spare, and a subsession reserved under one, has a VM of its own.
		if opts.HelperHost != "" && (sp != nil || reserved != "") {
			slog.Info("scheduler: subsession takes a VM of its own", "session", opts.HelperHost, "reason", "a spare VM was reserved for it when it was accepted")
		}
		opts.HelperHost = ""
	}
	// provisioning is set once the launch's entry holds the place.
	provisioning := false
	if host := opts.HelperHost; host != "" {
		if s.holdHelperPlace(host) {
			defer func() {
				if !provisioning {
					s.mu.Lock()
					s.dropHelperHoldLocked(host)
					s.mu.Unlock()
				}
			}()
		} else {
			slog.Info("scheduler: subsession takes a VM of its own", "session", host, "reason", "the session takes no subsession beside it now, or its places are taken")
			opts.HelperHost = ""
		}
	}
	// Chosen once, here, and stored with the session's row: nothing later
	// moves the session. A spare, and what runs in one or beside its
	// parent, is this server's.
	var machine, stored domain.HostID
	createID := reservedID
	if sp == nil && reserved == "" && opts.HelperHost == "" {
		session := reservedID
		if session == "" && s.cfg.Machines != nil {
			if session, err = store.NewRunID(); err != nil {
				return nil, err
			}
		}
		if machine, err = s.chooseMachine(ctx, ws, actor, account, session, opts); err != nil {
			return nil, err
		}
		if machine != "" {
			createID = session
			// Until its row is stored with the machine, nothing else says
			// that the session goes there.
			defer func() {
				if stored == "" {
					s.cfg.Machines.Unpick(string(session))
				}
			}()
		}
	}
	// A launch that may claim the member's spare captures its base first:
	// the claim needs it, and takes no admission of its own.
	var run *domain.Run
	// Where workers make every sandbox, a spare left from before is not
	// claimed: its sandbox is this server's.
	if sp == nil && machine == "" && (reserved != "" || reservedID == "" && opts.HelperHost == "" && s.ownSandboxes() && s.spareReady(member)) {
		if run, err = s.launchRun(ctx, workspace, member, account, task, harness, mode, acp, perUse, extraRepos, opts); err != nil {
			return nil, err
		}
		if opts, err = s.launchBranch(ctx, run, opts); err != nil {
			return nil, err
		}
		// The claim is the member's session from the moment its row is
		// theirs, whatever fails after: it counts as a start from there.
		claim := opts
		claim.Created = func(id domain.RunID) {
			awake.name(id)
			if opts.Created != nil {
				opts.Created(id)
			}
		}
		claimed, kind, claimErr := s.claimFor(ctx, run, reserved, parent, ws, actor, profile, claim)
		if claimed != nil && !opts.Scheduled {
			target = &kind
		}
		if claimed != nil || claimErr != nil {
			return claimed, claimErr
		}
	}
	// A launch refused for room waits, so its name is checked first; the
	// base it is checked against is known once the launch is admitted.
	if run == nil && strings.TrimSpace(opts.Branch) != "" {
		if _, err = s.cfg.Git.CheckLaunchBranch(ctx, workspace, "", opts.Branch); err != nil {
			return nil, launchBranchError(err)
		}
	}
	if opts.Queue && machine == "" {
		ahead, countErr := s.cfg.Store.OpenLaunchIntents(ctx)
		if countErr != nil {
			return nil, countErr
		}
		if ahead > 0 {
			return nil, ErrLaunchesWaiting
		}
	}
	var release func()
	switch {
	case sp != nil:
		release, err = s.reserveSpare(ctx)
	case opts.HelperHost != "":
		// It starts no VM: the room it runs in is its session's.
		release = func() {}
	case machine != "":
		// Its machine has the room.
		release = func() {}
	default:
		release, err = s.reserveLaunch(ctx, reservedID, opts.Retry, opts.Reclaim)
	}
	if err != nil {
		return nil, err
	}
	// The reservation holds the admission from here.
	admitted()
	// An Enhanced launch returns before its agent has started, and the claim
	// covers that start too.
	var launched domain.RunID
	defer func() { s.acp.afterOpening(launched, release) }()
	runtime.Step(ctx, "admission")
	if run == nil {
		if run, err = s.launchRun(ctx, workspace, member, account, task, harness, mode, acp, perUse, extraRepos, opts); err != nil {
			return nil, err
		}
		if opts, err = s.launchBranch(ctx, run, opts); err != nil {
			return nil, err
		}
	}
	run.Spare, run.ChosenMachine, run.PinnedMachine = sp != nil, machine, opts.Machine != ""
	var pending *pendingRun
	create := func() error {
		s.launchRows.RLock()
		defer s.launchRows.RUnlock()
		createErr := s.createRun(ctx, run, createID, opts.Intent)
		if createErr == nil {
			stored, pending = run.ChosenMachine, s.beginPending(run.ID)
		}
		return createErr
	}
	err = create()
	if errors.Is(err, store.ErrCarriedOnMachine) {
		if opts.Machine != "" {
			return nil, machineRefusal("machine %s cannot run this session: it is a carried session", s.machineName(ctx, machine))
		}
		s.cfg.Machines.Unpick(string(createID))
		room, roomErr := s.reserveLaunch(ctx, reservedID, opts.Retry, opts.Reclaim)
		if roomErr != nil {
			return nil, roomErr
		}
		release, run.ChosenMachine = room, ""
		err = create()
	}
	if err != nil {
		if reservedID != "" {
			existing, getErr := s.cfg.Store.GetRun(ctx, reservedID)
			if getErr == nil && sameReservedRun(existing, run) && (opts.CachedBase == "" || opts.CachedBase == existing.BaseCommit) {
				return s.freshen(ctx, existing), nil
			}
		}
		return nil, err
	}
	defer s.finishPending(run.ID, pending)
	for i := range run.Extras {
		run.Extras[i].Key = domain.RepoKey(run.ID, i+1)
	}
	if sp != nil {
		s.hideSpare(sp, run.ID)
	} else if !opts.Scheduled {
		// The row names its parent once it exists.
		if stored, getErr := s.cfg.Store.GetRun(ctx, run.ID); getErr == nil {
			parent = stored.ParentRunID
			run.ParentRunID = parent
		}
		if kind, spareable := spareTargetOf(run, ws, opts, profile, parent != ""); spareable && opts.HelperHost == "" && run.ChosenMachine == "" {
			target = &kind
		}
	}
	// Written before Created names the session to anyone and before
	// Admitted lets a handoff of it in: either could set a choice this
	// would then overwrite.
	choiceErr := s.recordLaunchChoice(ctx, run.ID, member, opts)
	if opts.Created != nil {
		opts.Created(run.ID)
	}
	launched = run.ID
	awake.name(run.ID)
	if opts.Admitted != nil {
		opts.Admitted()
	}
	if !opts.Intent && sp == nil {
		s.passWaitingLaunches(ctx, run.ID)
	}
	if choiceErr != nil {
		choiceErr = fmt.Errorf("record the launch's permission prompts choice: %w", choiceErr)
		s.failProvisioning(run, actor.ID, choiceErr)
		return nil, fmt.Errorf("session %s failed: %w", run.ID, choiceErr)
	}
	s.noteLaunchChoice(ctx, run, member, opts)
	provisioning = true
	if err := s.provision(ctx, run, ws, actor, argv, profile, sp, opts.Branch, opts.HelperHost); err != nil {
		return nil, err
	}
	runtime.LogSteps(ctx, "scheduler: launch steps", "run", run.ID)
	return s.freshen(ctx, run), nil
}

// provision registers the run in s.runs before any provisioning I/O so a
// concurrent Kill takes the supervised path instead of transitioning the row
// underneath the in-flight launch.
func (s *Scheduler) provision(ctx context.Context, run *domain.Run, ws *domain.Workspace, actor *domain.Member, argv []string, profile harness.Profile, sp *spare, branch string, beside domain.RunID) error {
	var helper *helperSandbox
	if beside != "" {
		helper = &helperSandbox{host: beside, held: true}
	}
	entry := &supervised{
		helper:      helper,
		spare:       sp,
		runID:       run.ID,
		workspaceID: run.WorkspaceID,
		task:        run.Task,
		memberID:    run.HomeMember(),
		launchMode:  run.Mode,
		acp:         run.ACP,
		harness:     run.Harness,
		packed:      sp == nil && s.packsIn(ws),
		status:      domain.RunProvisioning,
		launchStep:  protocol.SandboxStepCheckout,
		startedAt:   time.Now().UTC(),
		done:        make(chan struct{}),
	}
	s.mu.Lock()
	if pending := s.pending[run.ID]; pending != nil && pending.killRequested {
		entry.killRequested = true
		entry.killActor = pending.killActor
		entry.killBy = pending.killBy
		entry.killAllowed = pending.killAllowed
	}
	err := s.transitionLocked(ctx, run.ID, run.WorkspaceID, domain.RunQueued, domain.RunProvisioning, "", actor.ID)
	if err == nil {
		s.runs[run.ID] = entry
	}
	if err != nil {
		s.dropHeldPlaceLocked(entry)
	}
	s.mu.Unlock()
	if err != nil {
		// Recovery leaves a launch's row to the launch, so a row still queued
		// here has nobody else to end it.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		r, getErr := s.cfg.Store.GetRun(readCtx, run.ID)
		cancel()
		if getErr == nil && r.Status == domain.RunQueued {
			s.failProvisioning(run, actor.ID, err)
		} else {
			s.unpick(run)
		}
		return err
	}
	s.noteUsage("start")
	s.publishSleepAgent(entry, "", true)
	run.Status = domain.RunProvisioning
	if err := s.provisionSteps(ctx, entry, run, ws, actor, argv, profile, branch); err != nil {
		if held, ok := errors.AsType[*carry.HeldError](err); ok && s.holdLaunch(ctx, entry, err) {
			s.askToStart(context.WithoutCancel(ctx), run.ID, held.Reason)
			return nil
		}
		s.failProvisioning(run, actor.ID, err)
		if errors.Is(err, gitengine.ErrBranchName) {
			return launchBranchError(err)
		}
		reason := publicRunStatusReason("provisioning: " + err.Error())
		var setup *runtime.SetupError
		if errors.As(err, &setup) {
			return &SetupFailure{run: run.ID, reason: reason, Output: setup.Output}
		}
		return fmt.Errorf("session %s failed: %s", run.ID, reason)
	}
	return nil
}

// Output is for the launching caller alone and is never stored or published.
type SetupFailure struct {
	run    domain.RunID
	reason string
	Output string
}

func (e *SetupFailure) Error() string { return fmt.Sprintf("session %s failed: %s", e.run, e.reason) }

func (s *Scheduler) provisionSteps(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, actor *domain.Member, argv []string, profile harness.Profile, named string) error {
	// The checkout gives a named branch that very name; the decision reads it.
	decided := *run
	decided.Branch = cmp.Or(decided.Branch, named)
	// A held start still makes its checkouts: the start its owner allows
	// reopens them.
	held := s.decideStart(ctx, entry, &decided, ws, actor)
	if _, ok := errors.AsType[*carry.HeldError](held); held != nil && !ok {
		return held
	}
	if entry.helper != nil && (held != nil || s.sandboxConfined(run.ID)) {
		return errors.New("a carried session takes a VM of its own, and this subsession was placed beside its session")
	}
	checkout, branch, err := s.createCheckouts(ctx, run, ws, named)
	if errors.Is(err, gitengine.ErrBranchName) {
		return err
	}
	if err != nil {
		return fmt.Errorf("create checkout: %w", err)
	}
	runtime.Step(ctx, "checkout")
	run.Worktree, run.Branch = checkout, branch
	if updateErr := s.cfg.Store.SetRunCheckout(ctx, run.ID, checkout, branch); updateErr != nil {
		return fmt.Errorf("record checkout: %w", updateErr)
	}
	if len(run.Extras) > 0 {
		if updateErr := s.cfg.Store.SetRunRepos(ctx, run.ID, run.Extras); updateErr != nil {
			return fmt.Errorf("record extra repositories: %w", updateErr)
		}
	}
	if pinErr := s.pinLatestProfile(ctx, run); pinErr != nil {
		return fmt.Errorf("pin profile: %w", pinErr)
	}
	if held != nil {
		return held
	}
	// A launch that gives a pack gives its first delivery under the
	// session's ownership, which it waits for before the member's cache
	// lock so it never waits holding another lock.
	s.mu.Lock()
	packed := entry.packed
	s.mu.Unlock()
	if packed {
		release, holdErr := s.holdForLaunch(ctx, run.ID)
		if holdErr != nil {
			return fmt.Errorf("wait for the session's ownership: %w", holdErr)
		}
		s.keepLaunchHold(run.ID, release)
		defer s.dropLaunchHold(run.ID)
	}
	var (
		plan   *EnvironmentPlan
		billed string
		perUse bool
	)
	driver, err := s.startSandbox(ctx, entry, run, actor, profile, argv, nil, func() (*EnvironmentPlan, error) {
		p, planErr := s.runPlan(ctx, entry, run, ws, actor, profile)
		if planErr != nil {
			return nil, planErr
		}
		// A share or workspace grant revoked since admission is refused here,
		// before any agent starts; leaveIfRevoked covers a revoke after.
		if planErr = s.checkRunReach(ctx, run); planErr != nil {
			return nil, fmt.Errorf("check workspace access: %w", planErr)
		}
		if planErr = s.checkAccountShare(ctx, run); planErr != nil {
			return nil, planErr
		}
		if entry.spare != nil {
			// Before the start adds what is the run's own to the plan. An
			// update of the agent would change what the claim compares.
			spec, specErr := s.specDigest(ctx, run, actor, p)
			if specErr != nil {
				return nil, specErr
			}
			s.mu.Lock()
			entry.spare.spec = spec
			s.mu.Unlock()
		} else {
			s.updateHarness(run, p, profile)
		}
		// Recorded before coordination is provisioned, because the co-author
		// list written there already leaves this address out: the agent's own
		// commits carry it, so telling the agent to credit it would make it
		// its own co-author.
		s.mu.Lock()
		entry.gitAuthorEmail = actor.GitIdentity().Email
		entry.egress = p.OwnEgress
		s.mu.Unlock()
		if billed, perUse = s.billedPerUse(ctx, run.HomeMember(), run.Account(), run.Harness); perUse && run.ACP {
			s.acp.switchNotice(run.ID, "info", "Billed per use", billed)
		}
		plan = p
		return p, nil
	})
	if plan == nil {
		return err
	}
	if err != nil {
		if release, back := s.backFromMachine(ctx, entry, run, err); back {
			defer release()
			s.mu.Lock()
			if entry.userReservation != nil {
				delete(s.credentialUsers, entry.userReservation)
				entry.userReservation = nil
			}
			entry.runUser = ""
			s.mu.Unlock()
			driver, err = s.startSandbox(ctx, entry, run, actor, profile, argv, nil, func() (*EnvironmentPlan, error) {
				again, planErr := s.runPlan(ctx, entry, run, ws, actor, profile)
				if planErr == nil {
					plan = again
				}
				return again, planErr
			})
		}
	}
	if err != nil && entry.helper != nil {
		// No image is the helper's: an older one changes nothing for it.
		return err
	}
	if err != nil {
		canRetry := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return !entry.destroyPending
		}
		plan, err = s.startFromOlderImages(ctx, actor, plan, err, canRetry, func(older *domain.Member) (*EnvironmentPlan, error) {
			s.mu.Lock()
			if entry.userReservation != nil {
				delete(s.credentialUsers, entry.userReservation)
				entry.userReservation = nil
			}
			entry.runUser = ""
			s.mu.Unlock()
			var (
				retry    *EnvironmentPlan
				startErr error
			)
			driver, startErr = s.startSandbox(ctx, entry, run, actor, profile, argv, nil, func() (*EnvironmentPlan, error) {
				var planErr error
				retry, planErr = s.runPlan(ctx, entry, run, ws, older, profile)
				return retry, planErr
			})
			return retry, startErr
		})
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	// A helper's tree is not watched: its work shows once it is parked.
	if entry.helper == nil {
		if derr := s.cfg.Git.StartDiffWatch(ctx, run.WorkspaceID, run.ID); derr != nil {
			_ = driver.Stop(context.WithoutCancel(ctx), run.ID)
			return s.failContainer(ctx, entry, cid, "start diff watch", derr)
		}
	}
	s.mu.Lock()
	if entry.killStandsLocked() {
		err = errKillRequested
	} else {
		err = s.transitionLocked(ctx, run.ID, run.WorkspaceID, domain.RunProvisioning, domain.RunRunning, plan.ImageNotice, actor.ID)
	}
	if err == nil {
		entry.launchStep = ""
	}
	s.mu.Unlock()
	if err != nil {
		s.cfg.Git.StopDiffWatch(run.ID)
		_ = driver.Stop(context.WithoutCancel(ctx), run.ID)
		return s.failContainer(ctx, entry, cid, "mark running", err)
	}
	run.Status = domain.RunRunning
	s.publishSleepAgent(entry, "", true)
	s.startSupervision(entry)
	if perUse {
		s.notePerUse(ctx, run, billed)
	}
	s.leaveIfRevoked(ctx, entry, run)
	return nil
}

// leaveIfRevoked moves a run that just started off its account, or stops
// it, when a share or workspace grant it needs was revoked while the run
// provisioned or moved: that revoke found no container it could move. A
// revoke committed after this check finds the run running and moves it
// itself. The check outlives the request that started the run.
func (s *Scheduler) leaveIfRevoked(ctx context.Context, entry *supervised, run *domain.Run) {
	revoked, err := s.accountRevoked(context.WithoutCancel(ctx), run)
	if err != nil {
		slog.Warn("scheduler: check the new session's account share", "run", run.ID, "error", err)
		return
	}
	if !revoked {
		return
	}
	s.goMove(func() {
		select {
		case <-s.recoveryReady:
		case <-s.superCtx.Done():
			return
		}
		s.leaveRevokedAccount(entry)
	})
}

// agentReason is why run's agent, profile, cannot run in a carried home,
// with a line naming its cause. The agent must be a shipped profile with
// its shipped login paths and no forge login. Its login must not be a
// Codex login directory added to the account or a sign-in kept in the
// agent's settings, each login file of the account the run signs in with
// must pass carry.LoginReason, and a settings key a carried home copies
// must be readable. A file it cannot read gives a reason, with the error.
func (s *Scheduler) agentReason(run *domain.Run, profile harness.Profile) (reason.Reason, string, error) {
	logins, err := profile.LoginPaths()
	if err != nil {
		return "", "", fmt.Errorf("scheduler: %w", err)
	}
	shipped, ok := harness.Lookup(profile.Name)
	if !ok {
		return reason.AgentNotShipped, "", nil
	}
	if shippedLogins, shippedErr := shipped.LoginPaths(); shippedErr != nil || !slices.Equal(shippedLogins, logins) {
		return reason.AgentNotShipped, "", shippedErr
	}
	if shipped.ForgeLogin || profile.ForgeLogin {
		return reason.AgentForgeLogin, "", nil
	}
	if s.cfg.Homes == nil {
		return "", "", nil
	}
	if run.AccountLogin.Added() {
		return s.addedLoginReason(run, profile, logins)
	}
	account := run.AccountMember()
	home, err := s.cfg.Homes.Path(account)
	if err != nil {
		return "", "", fmt.Errorf("scheduler: %w", err)
	}
	if why, detail := carry.LoginReason(home, logins); why != "" {
		return why, detail, nil
	}
	if launcher := runLauncher(run); launcher != account {
		// The launcher's own login files fill those the owner lacks.
		own, pathErr := s.cfg.Homes.Path(launcher)
		if pathErr != nil {
			return "", "", fmt.Errorf("scheduler: %w", pathErr)
		}
		lacking := slices.DeleteFunc(slices.Clone(logins), func(rel string) bool {
			_, statErr := os.Lstat(filepath.Join(home, rel))
			return statErr == nil
		})
		if why, detail := carry.LoginReason(own, lacking); why != "" {
			return why, detail, nil
		}
	}
	if setting, ok := carriedSetting[profile.Name]; ok {
		if _, settingErr := carriedSettingValue(home, setting); settingErr != nil {
			return reason.LoginSettings, "Detail: " + settingErr.Error(), nil
		}
	}
	if slices.ContainsFunc(logins, func(rel string) bool {
		_, statErr := os.Lstat(filepath.Join(home, rel))
		return statErr == nil
	}) {
		return "", "", nil
	}
	own, err := s.cfg.Homes.OwnerLogin(account, profile.Name)
	if err != nil {
		return reason.LoginSettings, "Detail: " + err.Error(), nil
	}
	if own != nil {
		return reason.LoginSettings, "File: ~/" + own.File, nil
	}
	return "", "", nil
}

// addedLoginReason is agentReason for a login added to run's account: a
// Codex login is a whole directory, a Console or API key sign-in is kept
// in the agent's settings, and a subscription login file must pass
// carry.LoginReason.
func (s *Scheduler) addedLoginReason(run *domain.Run, profile harness.Profile, logins []string) (reason.Reason, string, error) {
	if profile.Name == "codex" {
		return reason.AccountDirLogin, "", nil
	}
	if s.cfg.Logins == nil {
		return "", "", fmt.Errorf("scheduler: %w", ErrNoAddedLogins)
	}
	shape, err := s.cfg.Logins.Inspect(run.AccountMemberID, profile.Name, run.AccountLogin)
	if err != nil {
		return "", "", err
	}
	if shape.PerUse() {
		return reason.LoginSettings, "", nil
	}
	dir, err := s.cfg.Logins.Path(run.AccountMemberID, profile.Name, run.AccountLogin)
	if err != nil {
		return "", "", err
	}
	why, detail := carry.LoginReason(dir, []string{memberhome.LoginCredentials})
	if strings.HasPrefix(detail, "File: ") && len(logins) > 0 {
		detail = "File: ~/" + logins[0]
	}
	return why, detail, nil
}

// CarryReason is why a session of agent that member starts on the account
// of their launch defaults cannot run as a carried session, from the agent
// and the login files of that account, with lines naming its cause and,
// for another member's account, that account; "" when neither stops it.
// The account is member's own unless the defaults name one shared with
// them. A start also checks the agent's install, the session's checkouts
// and the workspace, which can still refuse it.
func (s *Scheduler) CarryReason(ctx context.Context, member domain.MemberID, agent string) (reason.Reason, string, error) {
	account := member
	defaults, err := s.cfg.Store.LaunchDefaults(ctx, member)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return "", "", fmt.Errorf("scheduler: read the launch defaults: %w", err)
	case defaults.Account != "" && defaults.Account != member:
		shared, sharedErr := s.cfg.Store.AccountSharedWith(ctx, defaults.Account, member)
		if sharedErr != nil {
			return "", "", fmt.Errorf("scheduler: read the account share: %w", sharedErr)
		}
		if shared {
			account = defaults.Account
		}
	}
	p, _, err := s.launchProfile(ctx, member, account, agent)
	if err != nil {
		return "", "", err
	}
	why, detail, err := s.agentReason(&domain.Run{MemberID: member, AccountMemberID: account, Harness: agent}, p)
	if why == "" || err != nil || account == member {
		return why, detail, err
	}
	owner, err := s.cfg.Store.GetMember(ctx, account)
	if err != nil {
		return "", "", fmt.Errorf("scheduler: read the account's member: %w", err)
	}
	return why, strings.TrimSuffix("Account: "+owner.DisplayName+"\n"+detail, "\n"), nil
}

// decideConfinement decides once per sandbox start whether run's sandbox
// starts confined, and keeps the decision on entry for the plan and the
// record.
func (s *Scheduler) decideConfinement(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, member *domain.Member) error {
	if s.confiner() == nil {
		return nil
	}
	conf, err := s.confine(ctx, run, ws, member)
	if err != nil {
		return err
	}
	s.mu.Lock()
	entry.confined = conf
	s.mu.Unlock()
	return nil
}

// confine decides whether a sandbox start of run, whose home is member,
// starts confined. A run that must start confined and cannot gets a
// *carry.HeldError.
func (s *Scheduler) confine(ctx context.Context, run *domain.Run, ws *domain.Workspace, member *domain.Member) (carry.Confinement, error) {
	confiner := s.confiner()
	if confiner == nil {
		return carry.Confinement{}, nil
	}
	profile := sync.OnceValues(func() (harness.Profile, error) {
		p, _, err := s.launchProfile(ctx, member.ID, run.AccountMember(), run.Harness)
		return p, err
	})
	conf, err := confiner.Confine(ctx, run, ws, carry.Facts{
		HasProxy: s.cfg.Egress != nil,
		Home: func(ctx context.Context) (reason.Reason, string, error) {
			p, err := profile()
			if err != nil {
				return "", "", err
			}
			if why, detail, agentErr := s.agentReason(run, p); why != "" || agentErr != nil {
				return why, detail, agentErr
			}
			return s.viewReason(ctx, run, p)
		},
	})
	if _, held := errors.AsType[*carry.HeldError](err); held {
		return carry.Confinement{}, err
	}
	if err != nil {
		return carry.Confinement{}, fmt.Errorf("scheduler: decide whether the session runs as a carried session: %w", err)
	}
	return conf, nil
}

// SetConfiner sets the confinement decision of carried sessions' sandboxes.
func (s *Scheduler) SetConfiner(c Confiner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Carry = c
}

func (s *Scheduler) confiner() Confiner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Carry
}

// carryScoped reports whether run may have carried leftovers to clean up:
// it, or its tree's root, was carried or started a sandbox confined.
func (s *Scheduler) carryScoped(run domain.RunID) bool {
	c := s.confiner()
	return c == nil || c.InScope(run)
}

func (s *Scheduler) confinementOf(id domain.RunID) carry.Confinement {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[id]; entry != nil {
		return entry.confined
	}
	return carry.Confinement{}
}

func (s *Scheduler) runPlan(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, actor *domain.Member, profile harness.Profile) (*EnvironmentPlan, error) {
	plan, err := s.BuildEnvironmentPlan(ctx, run, ws, actor, profile, EnvironmentPurposeRun)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	entry.home, entry.scoped = plan.Home, plan.Scoped
	entry.loginMember, entry.loginID, entry.account = plan.LoginMember, plan.LoginID, run.Account()
	s.mu.Unlock()
	if reserveErr := s.reserveRunUser(ctx, entry, plan.User, len(plan.Mounts) > 0); reserveErr != nil {
		return nil, reserveErr
	}
	if s.sessionVMs() {
		// A VM's file service serves every file as the session user's.
		if ownErr := s.applyRunOwnership(ws, run, entry.memberID, nil, plan.User); ownErr != nil {
			return nil, fmt.Errorf("apply session ownership: %w", ownErr)
		}
		return plan, nil
	}
	if ownErr := s.applyRunOwnership(ws, run, entry.memberID, plan.Mounts, plan.User); ownErr != nil {
		return nil, fmt.Errorf("apply session ownership: %w", ownErr)
	}
	if ownErr := s.applyLoginOwnership(entry, plan.LoginMember, plan.Mounts, plan.User); ownErr != nil {
		return nil, fmt.Errorf("apply login ownership: %w", ownErr)
	}
	return plan, nil
}

// joinCoordination gives a start's plan and command its coordination
// assets: mounts, with the CLI on the path, args and env. The server's env
// is merged last, so that its value wins over the workspace's: what the
// server needs the container to have is not a preference. shell is a
// terminal that boots a login shell, whose command takes no args.
func joinCoordination(plan *EnvironmentPlan, argv []string, mounts []runtime.Mount, args []string, env map[string]string, native harness.NativeLaunch, appServer, shell bool) ([]string, error) {
	plan.Mounts = append(plan.Mounts, mounts...)
	if len(mounts) > 0 {
		ensureCoordinationCLIPath(plan.Env)
	}
	if appServer {
		argv = codexapp.LaunchCommand(coordtransport.CloudfieldBinaryPath, args, argv)
	} else if !shell {
		argv = append(argv, args...)
	}
	argv = native.Command(argv)
	if err := harness.MergeEnv(plan.Env, env); err != nil {
		return nil, err
	}
	maps.Copy(plan.Env, native.Env)
	return argv, nil
}

// sandboxSpec is the spec of run's sandbox from its finished plan and
// command, under the supervisor where the start shows a notice.
func (s *Scheduler) sandboxSpec(run *domain.Run, actor *domain.Member, argv []string, plan *EnvironmentPlan, limits domain.RunLimits, boot bootNotice) runtime.Spec {
	spec := s.containerSpec(run, actor, argv, plan, limits)
	if boot.text != "" {
		var agent []string
		if !boot.shell {
			agent = argv
		}
		spec.Command = supervisorCommand(path.Join(s.createdDir(), coordtransport.NextCommandName), supervisorStateFile, agentstatus.ReporterCommand, boot.text, agent)
	}
	return spec
}

// startRunContainer is the part of a launch a move to another account
// repeats. On failure no container of it is left running. It calls
// unlockCaches once the sidecar publishes the container's cache ownership.
// A Standard move gives move's pack.
func (s *Scheduler) startRunContainer(ctx context.Context, entry *supervised, run *domain.Run, actor *domain.Member, argv []string, profile harness.Profile, plan *EnvironmentPlan, unlockCaches func(), move *standardOpen) (AgentDriver, error) {
	// A row that names another machine, or says no machine holds the
	// session's VM, is never answered with a sandbox of this server.
	// Only a session its workers take is let through, to the runtime that
	// reaches it there: a helper starts beside its host, and a spare is
	// this server's.
	var onWorkers bool
	if workers := s.cfg.WorkerSessions; workers != nil && entry.helper == nil && !run.Spare {
		machine, err := workers.Session(ctx, run)
		if err != nil {
			return nil, fmt.Errorf("start session %s on workers: %w", run.ID, err)
		}
		if onWorkers = machine != ""; onWorkers {
			if err = s.machineAccount(ctx, run, run.AccountMember()); err != nil {
				return nil, fmt.Errorf("start session %s: %w", run.ID, err)
			}
			run.Machine = machine
		}
	}
	if elsewhere(run) && !onWorkers {
		return nil, fmt.Errorf("start session %s: its sandbox is on machine %q, and this server makes no sandbox for it", run.ID, run.Machine)
	}
	var native harness.NativeLaunch
	// A terminal that boots a login shell runs no agent command to prepare.
	boot, _ := ctx.Value(bootNoticeKey{}).(bootNotice)
	coordination := s.coordinationSeam()
	if coordination != nil && coordination.enabled && run.Mode == domain.LaunchTUI && !boot.shell {
		var err error
		native, err = profile.PrepareNativeLaunch(s.createdDir(), argv, plan.Env)
		if err != nil {
			return nil, fmt.Errorf("prepare native coordination: %w", err)
		}
	}
	// The app-server wrapper is the staged binary, mounted with coordination.
	appServer := coordination != nil && run.Mode == domain.LaunchTUI && profile.Capabilities.Steer && !boot.shell
	if appServer && coordination.enabled {
		native.IdleWake = true
		native.Env = map[string]string{coordtransport.ManagedHooksEnv: "1"}
	}
	// A launch that gives its pack holds the session's ownership from
	// before the member's cache lock. A failed start let go of it before
	// destroying its container, so the start from an older image tries it
	// again: it is under the cache lock, so it never waits.
	// A new sandbox for a session made before takes its conversation up
	// again: it gives no launch pack, and its command is not the launch's.
	s.mu.Lock()
	build := entry.starting != nil
	packed := entry.packed && entry.accountSwap == nil && !build
	s.mu.Unlock()
	owned := run
	if packed {
		release := s.takeLaunchHold(run.ID)
		if release == nil {
			var holdErr error
			if release, holdErr = s.tryHoldOwnership(run.ID); holdErr != nil {
				return nil, fmt.Errorf("hold the session's ownership: %w", holdErr)
			}
		}
		s.keepLaunchHold(run.ID, release)
		var ownerErr error
		if owned, ownerErr = s.ownedRun(ctx, run); ownerErr != nil {
			return nil, ownerErr
		}
	}
	// Staging errors fail provisioning: never create a container that lacks the CLI.
	coordMounts, coordArgs, coordEnv, coordErr := s.coordinationMounts(ctx, entry, owned, profile, native, move)
	if coordErr != nil {
		return nil, coordErr
	}
	if !build {
		var taskErr error
		if argv, taskErr = s.taskPack(ctx, entry, owned, argv, packed, move == nil); taskErr != nil {
			return nil, taskErr
		}
	}
	if run.ACP {
		// The session host reports both ends of every turn itself.
		s.mu.Lock()
		entry.reporter = harness.ReporterFull
		s.mu.Unlock()
	}
	var joinErr error
	if argv, joinErr = joinCoordination(plan, argv, coordMounts, coordArgs, coordEnv, native, appServer, boot.shell); joinErr != nil {
		return nil, joinErr
	}
	if plan.Egress {
		if s.cfg.Egress == nil {
			return nil, errors.New("workspace egress control needs the Docker runtime")
		}
		proxyEnv, err := s.cfg.Egress.Prepare(ctx)
		if err != nil {
			return nil, fmt.Errorf("prepare the egress proxy: %w", err)
		}
		maps.Copy(plan.Env, proxyEnv)
	}
	s.mu.Lock()
	entry.appServer, entry.idleWake = appServer, native.IdleWake
	s.mu.Unlock()
	stored, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read the session's parent: %w", err)
	}
	if stored.ParentRunID != "" || entry.spare != nil && entry.spare.target.subsession {
		plan.Env[coordtransport.SubsessionEnv] = "1"
	}
	limits, err := s.runLimits(ctx, run)
	if err != nil {
		return nil, err
	}
	runtime.Step(ctx, "plan")
	if s.captures != nil {
		// A new VM counts its wakes from the start again.
		if err = s.captures.ForgetCapture(ctx, run.ID, false); err != nil {
			return nil, fmt.Errorf("forget the previous sandbox's captured work: %w", err)
		}
	}
	if err = s.spareVMBegins(ctx, entry); err != nil {
		return nil, fmt.Errorf("create container: %w", err)
	}
	spec := s.sandboxSpec(run, actor, argv, plan, limits, boot)
	var cid runtime.ID
	if entry.helper != nil {
		if cid, err = s.startHelper(ctx, entry, run, profile, spec); err != nil {
			step := "start beside session " + string(entry.helper.host)
			if cid == "" {
				return nil, fmt.Errorf("%s: %w", step, err)
			}
			// As for a sandbox that did not start: a helper that cannot be
			// ended now stays the run's to end.
			s.mu.Lock()
			entry.containerID = cid
			s.mu.Unlock()
			return nil, s.failContainer(ctx, entry, cid, step, err)
		}
	} else if cid, err = s.createContainer(ctx, spec); err != nil {
		s.spareVMEnded(run.ID)
		return nil, fmt.Errorf("create container: %w", err)
	}
	// What a sandbox made in this one's place on another worker is held to.
	layout := ""
	if kept, ok := s.cfg.Runtime.(layoutRuntime); ok && onWorkers {
		layout, _ = kept.Layout(cid)
	}
	s.mu.Lock()
	entry.containerID = cid
	entry.workerLayout = layout
	entry.replacing = entry.moving
	if entry.accountSwap != nil {
		entry.accountSwap.Container = string(cid)
	}
	killed, killActor := entry.killStandsLocked(), entry.killActor
	unshown := killed && !entry.killShown
	if killed {
		entry.killShown = true
	}
	s.mu.Unlock()
	s.watchCreated(cid)
	if unshown {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, killActor, events.TimelineKill, "")
	}
	if killed {
		return nil, s.failContainer(ctx, entry, cid, "create container", errKillRequested)
	}
	if confiner := s.confiner(); confiner != nil {
		// Before the agent starts: the proxy and the endpoint read this row.
		s.mu.Lock()
		entry.confined.Sandbox = cid
		conf := entry.confined
		s.mu.Unlock()
		if err = confiner.Record(ctx, run.ID, conf); err != nil {
			return nil, s.failContainer(ctx, entry, cid, "record how the session started", err)
		}
	}
	timing, _ := ctx.Value(buildKey{}).(*sandboxBuild)
	if timing != nil && entry.helper == nil {
		timing.cpu = s.markCPU(ctx, cid)
	}
	var serr error
	switch {
	case entry.helper != nil:
		// startHelper started it, in a VM that is set up.
	case spec.SetupScript != "":
		serr = s.startWithSetup(ctx, entry, run, cid)
	default:
		serr = s.cfg.Runtime.Start(ctx, cid)
	}
	if serr != nil {
		if entry.spare != nil {
			// The launch that cancelled this spare waits on the member's
			// cache lock, not on the VM's removal: the run's row still
			// names its member as the caches' owner.
			unlockCaches()
		}
		return nil, s.failContainer(ctx, entry, cid, "start container", serr)
	}
	runtime.Step(ctx, "sandbox")
	s.launchAt(entry, protocol.SandboxStepAgent)
	if s.captures != nil {
		// A failed start or setup rolls back the new checkout. Until
		// startup succeeds, a parent still fetches the last release.
		if err = s.captures.ForgetCapture(ctx, run.ID, true); err != nil {
			return nil, s.failContainer(ctx, entry, cid, "forget the work the last release kept", err)
		}
	}
	s.noteCheckoutReset(ctx, run)
	if !run.ACP {
		s.dropLaunchHold(run.ID)
	}
	if run.Mode == domain.LaunchTUI && !boot.shell {
		s.agentStarted(entry)
	}
	driver := s.entryDriver(entry)
	// The sandbox is up and no agent runs in it yet.
	returned := s.returnConversation(ctx, entry, run, plan.Env["HOME"])
	s.mu.Lock()
	entry.conversationReturned = returned
	s.mu.Unlock()
	if driver == AgentDriver(s.acp) {
		s.acp.startKeeperAhead(ctx, entry, cid)
	}
	s.mu.Lock()
	if login := (domain.Account{Member: entry.loginMember, Login: entry.loginID}); entry.loginMember != "" && !slices.Contains(entry.verifiedLogins, login) {
		entry.verifiedLogins = append(entry.verifiedLogins, login)
	}
	// Written under the lock, as the keeper started above records itself:
	// a copy taken before that and written after it would drop the record.
	werr := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if werr != nil {
		return nil, s.failContainer(ctx, entry, cid, "write sidecar", werr)
	}
	unlockCaches()
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err != nil {
		return nil, s.failContainer(ctx, entry, cid, "attach", err)
	}
	if timing != nil && !run.ACP && !boot.shell {
		att = &buildTerminal{
			Attachment: att, build: timing,
			notice: "[cloudfield] " + boot.text + "\n", exit: "\n[cloudfield] the agent exited with code ",
		}
	}
	if perr := driver.Start(ctx, entry, att); perr != nil {
		_ = att.Close()
		return nil, s.failContainer(ctx, entry, cid, "start terminal", perr)
	}
	if driver == AgentDriver(s.acp) {
		s.acp.afterOpening(run.ID, func() { s.endStartPriority(cid) })
	} else {
		s.endStartPriorityAtOutput(run.ID, cid)
	}
	runtime.Step(ctx, "agent")
	return driver, nil
}

// failContainer keeps a container whose destroy is uncertain as the run's
// destroy-pending one. A launch's hold of the session's ownership is let
// go before the destroy, which no delivery follows.
func (s *Scheduler) failContainer(ctx context.Context, entry *supervised, cid runtime.ID, step string, cause error) error {
	s.dropLaunchHold(entry.runID)
	s.mu.Lock()
	launching := entry.status == domain.RunProvisioning && entry.helper == nil && entry.spare == nil
	s.mu.Unlock()
	if launching && s.cfg.Machines != nil {
		if machine, err := s.placedMachine(ctx, entry.runID); err == nil && machine != "" {
			// The failure is recorded first: failProvisioning has the
			// sandbox removed after it.
			s.acp.dropKeeperAhead(entry.runID, s.acp.takeKeeperAhead(entry.runID))
			s.mu.Lock()
			entry.destroyPending = true
			writeErr := s.writeSidecar(entry.sidecar())
			s.mu.Unlock()
			return errors.Join(fmt.Errorf("%s: %w", step, cause), writeErr)
		}
	}
	var derr error
	if entry.helper != nil {
		derr = s.endHelper(context.WithoutCancel(ctx), entry.runID)
	} else {
		derr = s.cfg.Runtime.Destroy(context.WithoutCancel(ctx), cid)
	}
	s.acp.dropKeeperAhead(entry.runID, s.acp.takeKeeperAhead(entry.runID))
	s.spareVMEnded(entry.runID)
	if derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
		s.mu.Lock()
		entry.destroyPending = true
		entry.cleanupError = cleanupRuntimeError
		_ = s.writeSidecar(entry.sidecar())
		s.mu.Unlock()
		slog.Warn("scheduler: retain container after failed provisioning destroy", "run", entry.runID, "error", derr)
		return errors.Join(fmt.Errorf("%s: %w", step, cause),
			fmt.Errorf("scheduler: destroy container after failed provisioning: %w", derr))
	}
	return fmt.Errorf("%s: %w", step, cause)
}

// lockRunCaches holds the cache ownership of a container that mounts home
// and account's login across the create/sidecar gap. GC tries this lock
// rather than waiting behind provisioning; never acquire it under
// Scheduler.mu.
func (s *Scheduler) lockRunCaches(ctx context.Context, home, account domain.MemberID) (func(), error) {
	if s.cfg.Homes == nil {
		return func() {}, nil
	}
	members := slices.Compact(slices.Sorted(slices.Values([]domain.MemberID{home, account})))
	unlocks := make([]func(), 0, len(members))
	release := func() {
		for _, unlock := range slices.Backward(unlocks) {
			unlock()
		}
	}
	for _, member := range members {
		if member == "" {
			continue
		}
		b, _ := ctx.Value(buildKey{}).(*sandboxBuild)
		if b == nil {
			unlocks = append(unlocks, s.cfg.Homes.LockCaches(member))
			continue
		}
		unlock, free := s.cfg.Homes.TryLockCaches(member)
		if !free {
			finish := b.watchSetup(ctx, s, nil, func() runtime.ID {
				value, _ := s.setupStarts.Load(member)
				cid, _ := value.(runtime.ID)
				return cid
			})
			for !free {
				select {
				case <-ctx.Done():
					finish()
					release()
					return nil, fmt.Errorf("wait for cache lock: %w", context.Cause(ctx))
				case <-time.After(100 * time.Millisecond):
					unlock, free = s.cfg.Homes.TryLockCaches(member)
				}
			}
			finish()
		}
		unlocks = append(unlocks, unlock)
	}
	return release, nil
}

// failProvisioning uses a fresh context so a cancelled launch still lands in
// a consistent state.
func (s *Scheduler) failProvisioning(run *domain.Run, actor domain.MemberID, cause error) {
	slog.Error("scheduler: provisioning failed", "run", run.ID, "error", cause)
	s.unpick(run)
	s.mu.Lock()
	entry := s.runs[run.ID]
	s.dropHeldPlaceLocked(entry)
	if entry != nil && entry.helper == nil && entry.containerID == "" && !entry.destroyPending && run.ChosenMachine != "" {
		// The answer to its create may be lost: the end looks for what the
		// machine made, and finds nothing where there is nothing.
		entry.destroyPending = true
		if err := s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: record that a failed launch may have a sandbox", "run", run.ID, "error", err)
		}
	}
	// A stop that already ended the launch is not asked again.
	killed := entry != nil && (errors.Is(cause, errKillRequested) && entry.killRequested || entry.killStandsLocked())
	var killActor domain.MemberID
	var killBy domain.RunID
	unshown := false
	if killed {
		killActor, killBy = entry.killActor, entry.killBy
		unshown = !entry.killShown
		entry.killShown = true
	}
	s.mu.Unlock()
	if unshown {
		s.publishTimeline(context.Background(), run.WorkspaceID, run.ID, killActor, events.TimelineKill, "")
	}
	// A helper that did not start has no work, and no checkout to commit.
	if killed && run.Worktree != "" && entry.helper == nil {
		s.finalCommitPublish(context.Background(), run.ID, "wip: "+taskLine(run.Task))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.mu.Lock()
	var err error
	if killed {
		err = s.transitionOutcomeLocked(ctx, run.ID, run.WorkspaceID, domain.RunProvisioning, domain.RunAbandoned, killedReason(killBy), killActor, memberCause(killActor))
	} else {
		err = s.transitionLocked(ctx, run.ID, run.WorkspaceID, domain.RunProvisioning, domain.RunFailed,
			"provisioning: "+cause.Error(), actor)
	}
	destroyPending := entry != nil && entry.destroyPending
	if entry != nil {
		entry.launchStep = ""
		defer s.publishSleepAgent(entry, "", true)
	}
	s.mu.Unlock()
	if destroyPending {
		if run.ChosenMachine != "" && err == nil {
			s.removeInBackground(entry)
		}
		return
	}
	if err != nil {
		slog.Warn("scheduler: record provisioning outcome", "run", run.ID, "error", err)
	}
	s.removeSidecar(run.ID)
	s.closeDone(entry)
	s.mu.Lock()
	if s.runs[run.ID] == entry {
		delete(s.runs, run.ID)
	}
	s.mu.Unlock()
	s.noteUsage("start failed")
}

// freshen re-reads the run so callers see the row exactly as persisted
// (StartedAt, and any transition that raced the return).
func (s *Scheduler) freshen(ctx context.Context, run *domain.Run) *domain.Run {
	if fresh, err := s.cfg.Store.GetRun(ctx, run.ID); err == nil {
		return fresh
	}
	return run
}

// command resolves argv and profile for one launch by member in workspace on
// account's shared account, with the profile from launchProfile. An acp
// launch has no argv: the task travels over the protocol. A task for an
// agent with no instructions route carries the run instructions and
// brief, unless packed, where the launch's context pack takes their
// place once the session exists (taskPack).
func (s *Scheduler) command(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, harnessName string, mode domain.LaunchMode, packed bool, task, model, effort string, extras ...domain.RunRepo) (argv []string, profile harness.Profile, acp bool, err error) {
	if err = domain.ValidModel(model); err != nil {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: %w", err)
	}
	if err = domain.ValidEffort(effort); err != nil {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: %w", err)
	}
	profile, argvs, err := s.launchProfile(ctx, member, account, harnessName)
	if err != nil {
		return nil, harness.Profile{}, false, err
	}
	if !mode.Valid() {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: invalid launch mode %q", mode)
	}
	acp = mode == domain.LaunchACP ||
		(mode == domain.LaunchHeadless && s.backgroundACP(member, account, profile, argvs))
	argv = argvs[mode]
	if acp {
		argv = argvs[domain.LaunchACP]
	}
	if harnessName == "fake" && len(argv) == 0 && !acp {
		argv = strings.Fields(envname.Getenv(fakeAgentEnv))
	}
	if len(argv) == 0 {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: harness %q has no command for mode %q", harnessName, mode)
	}
	if err = profile.CheckEffort(effort, acp); err != nil {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: agent %q %w", harnessName, err)
	}
	if acp {
		return nil, profile, true, nil
	}
	if model != "" && len(profile.ModelArgs) == 0 {
		return nil, harness.Profile{}, false, fmt.Errorf("scheduler: agent %q has no model flag; launch it without a model", harnessName)
	}
	if task != "" && !profile.CarriesInstructions() && !packed {
		instructions, ierr := s.briefedInstructions(ctx, s.runGuide(ctx, "", mode == domain.LaunchHeadless, false, s.createdCLI(), s.createdDir()),
			&domain.Run{WorkspaceID: workspace, MemberID: member, Extras: extras}, false, nil)
		if ierr != nil {
			return nil, harness.Profile{}, false, fmt.Errorf("scheduler: %w", ierr)
		}
		task = withInstructions(task, instructions)
	}
	return harness.Argv(argv, task, profile.LaunchArgs(model, effort)), profile, false, nil
}

// taskPack is argv with the run instructions and the context pack its
// provision resolved in run's task, for a launch whose agent takes
// them only there; otherwise argv as command built it, under packed,
// the knowledge switch the launch read. One whose provision found the
// switch off, or whose task-route pack standingLaunchPack takes out, is
// built again as the switch off builds it now, and so is a launch's task
// built with the switch off; a move's command is not.
func (s *Scheduler) taskPack(ctx context.Context, entry *supervised, run *domain.Run, argv []string, packed, launch bool) ([]string, error) {
	s.mu.Lock()
	pack, still := entry.launchPack, entry.packed
	s.mu.Unlock()
	if run.ACP {
		return argv, nil
	}
	if pack != nil && pack.channel == channelFirstMessage {
		var err error
		if still, pack, err = s.standingLaunchPack(ctx, run, pack); err != nil {
			return nil, err
		}
		still = still && pack != nil
	}
	if run.Task != "" && (packed && !still || !packed && launch) {
		off, _, _, err := s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, run.Mode, false, run.Task, run.Model, run.Effort, run.Extras...)
		return off, err
	}
	if pack == nil || pack.channel != channelFirstMessage {
		return argv, nil
	}
	text, err := s.briefedInstructions(ctx, s.runGuide(ctx, run.ID, run.Mode == domain.LaunchHeadless, false, s.createdCLI(), s.createdDir()), run, true, pack)
	if err != nil {
		return nil, err
	}
	argv, _, _, err = s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, run.Mode, true,
		withInstructions(run.Task, text), run.Model, run.Effort, run.Extras...)
	return argv, err
}

// createRun stores run under reserved when a caller minted its ID beforehand,
// so a retry after a lost response cannot mint a second run.
func (s *Scheduler) createRun(ctx context.Context, run *domain.Run, reserved domain.RunID, intent bool) error {
	st := s.cfg.Store
	if run.Harness == "codex" && run.AccountLogin.Added() {
		// Serialize the final check and publication with login replacement.
		defer s.LockLogins(run.AccountMember())()
		if err := s.checkCodexSelection(ctx, run.MemberID, run.Account(), run.WorkspaceID, run.Permission, reserved); err != nil {
			return err
		}
	}
	if reserved == "" {
		return st.CreateRun(ctx, run)
	}
	run.ID = reserved
	if intent {
		return st.CreateRunForIntent(ctx, run)
	}
	byID, ok := st.(store.ReservedRunStore)
	if !ok {
		return errors.New("scheduler: reserved session IDs are unavailable")
	}
	if err := byID.CreateRunWithID(ctx, run); err != nil {
		return fmt.Errorf("create reserved session %s: %w", reserved, err)
	}
	return nil
}

func sameReservedRun(existing, requested *domain.Run) bool {
	return existing != nil && requested != nil &&
		existing.ID == requested.ID &&
		existing.WorkspaceID == requested.WorkspaceID &&
		existing.MemberID == requested.MemberID &&
		existing.Account() == requested.Account() &&
		existing.Task == requested.Task &&
		existing.Harness == requested.Harness &&
		existing.Mode == requested.Mode &&
		existing.Model == requested.Model &&
		existing.Effort == requested.Effort
}

// WakeRefusal is harness.WakeRefusal for the command a launch of agent runs.
// A server-wide definition replaces the shipped command and its
// capabilities, so like a custom agent it is not judged.
func (s *Scheduler) WakeRefusal(agent string, mode domain.LaunchMode) error {
	if _, defined := s.harnesses[agent]; defined {
		return nil
	}
	return harness.WakeRefusal(agent, mode)
}

// ValidateLaunch reports whether member's launch of harnessName on account
// has a command for mode, resolving it exactly as a launch would. The task
// shapes only the prompt, so validation passes none and reads no brief.
func (s *Scheduler) ValidateLaunch(ctx context.Context, member, account domain.MemberID, harnessName string, mode domain.LaunchMode, model, effort string) error {
	_, _, _, err := s.command(ctx, "", member, account, harnessName, mode, false, "", model, effort)
	return err
}

func (s *Scheduler) recordLaunchChoice(ctx context.Context, run domain.RunID, member domain.MemberID, opts domain.LaunchOptions) error {
	if opts.PermissionPrompts == "" {
		return nil
	}
	return s.cfg.Store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run, On: opts.PermissionPrompts == domain.PermissionPromptsAllow,
		SetBy: member, SetAt: time.Now(), Source: domain.AutoAllowSourceLaunch, Client: opts.PermissionPromptsClient})
}

func (s *Scheduler) noteLaunchChoice(ctx context.Context, run *domain.Run, member domain.MemberID, opts domain.LaunchOptions) {
	if opts.PermissionPrompts == "" {
		return
	}
	if run.Mode != domain.LaunchACP {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, member, events.TimelineNote, "launched with permission prompts set to "+string(opts.PermissionPrompts))
		return
	}
	word := "off: its permission requests wait for a person"
	if opts.PermissionPrompts == domain.PermissionPromptsAllow {
		word = "on for this session and the sessions under it"
	}
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, member, events.TimelineNote, "launched with Always allow "+word)
}
