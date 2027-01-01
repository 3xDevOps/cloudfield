package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	recoveryPTYRetryInitial = 10 * time.Millisecond
	recoveryPTYRetryMax     = 250 * time.Millisecond
	defaultExitProbeTimeout = 2 * time.Second
	runRecoveryConcurrency  = 4
	// recoveryStepTimeout bounds each step of startup recovery that waits
	// for an answer from inside one session's container, which may never
	// come.
	recoveryStepTimeout = 30 * time.Second
)

// adoptLiveSidecar installs an active run's durable container owner after a
// recovery probe was inconclusive.
func (s *Scheduler) adoptLiveSidecar(r *domain.Run, sc sidecar) *supervised {
	if r == nil || r.Status.Terminal() || sc.ContainerID == "" {
		return nil
	}
	if sc.RunID != "" && sc.RunID != string(r.ID) {
		return nil
	}
	sc.DestroyPending = false
	sc.CleanupError = ""
	mode := sc.Mode
	if mode == "" {
		mode = r.Mode
	}
	sc.Mode = mode
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[r.ID]; entry != nil {
		return entry
	}
	if s.pending[r.ID] != nil {
		return nil
	}
	entry := s.entryFromSidecar(r, sc)
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: clear a stale cleanup during close recovery", "run", r.ID, "error", err)
	}
	return entry
}

// recoverRuns resumes supervision where the container still runs and
// otherwise marks the run interrupted. Terminal rows never regain
// supervision. Runs recover concurrently, so one slow reconnect does not
// hold up the others.
func (s *Scheduler) recoverRuns(ctx context.Context) error {
	// Before any transfer starts, both raw images and flatten directories
	// left by the previous server are disposable.
	scratch, listErr := os.ReadDir(s.cfg.StateDir)
	if listErr != nil {
		return fmt.Errorf("scheduler: list checkout scratch: %w", listErr)
	}
	for _, f := range scratch {
		suffix, ok := strings.CutPrefix(f.Name(), ".park-")
		if !ok {
			continue
		}
		if _, err := strconv.ParseUint(suffix, 10, 32); err != nil {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.cfg.StateDir, f.Name())); err != nil {
			return fmt.Errorf("scheduler: remove checkout scratch: %w", err)
		}
	}
	if err := s.copyAgentCosts(ctx); err != nil {
		return err
	}
	s.launchRows.Lock()
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	s.launchRows.Unlock()
	if err != nil {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	// Before anything is published about a spare the last server left.
	if hider, hides := s.cfg.Bus.(runHider); hides {
		for _, r := range active {
			if r.Spare {
				hider.Hide(r.ID)
			}
		}
	}
	if s.moves != nil {
		unpublished, movesErr := s.moves.UnpublishedRunTransfers(ctx)
		if movesErr != nil {
			return fmt.Errorf("scheduler: recovery: %w", movesErr)
		}
		active = slices.DeleteFunc(active, func(r *domain.Run) bool { return unpublished[r.ID] == store.TransferLeaving })
		defer s.finishMoves(unpublished)
	}
	all := active
	active = slices.DeleteFunc(slices.Clone(active), elsewhere)
	if len(active) > 0 {
		slog.Info("scheduler: recovery: reconnecting sessions", "sessions", len(active), "at_once", runRecoveryConcurrency)
	}
	left, err := s.readLeftHelpers(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	beside := map[domain.RunID]bool{}
	for _, slot := range left {
		beside[slot.Run] = true
	}
	began := time.Now()
	var (
		wg        sync.WaitGroup
		recovered atomic.Int64
	)
	slots := make(chan struct{}, runRecoveryConcurrency)
	// A helper is taken up once the session it runs beside is.
	var helpers []*domain.Run
	recoverRun := func(r *domain.Run) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			_, alreadySupervised := s.runs[r.ID]
			launching := s.pending[r.ID] != nil
			s.mu.Unlock()
			if alreadySupervised || launching {
				return
			}
			slog.Info("scheduler: recovery: session started", "run", r.ID)
			defer s.noteRecoveredConfinement(ctx, r.ID)()
			start := time.Now()
			if sc, err := s.readSidecar(r.ID); err == nil && sc.AsleepSince == nil && !s.sleepFrozen(ctx, r, sc) {
				defer s.needGuest(runtime.ID(sc.ContainerID))()
			}
			switch r.Status {
			case domain.RunQueued, domain.RunProvisioning:
				s.recoverUnstarted(ctx, r)
			case domain.RunRunning, domain.RunNeedsAttention:
				s.recoverSupervised(ctx, r)
			}
			slog.Info("scheduler: recovery: session done", "run", r.ID, "took", time.Since(start).Round(time.Millisecond))
			recovered.Add(1)
		})
	}
	for _, r := range active {
		if beside[r.ID] {
			helpers = append(helpers, r)
			continue
		}
		recoverRun(r)
	}
	wg.Wait()
	// Every session is there now: one that is not has no VM that runs.
	s.mu.Lock()
	s.leftHelpers = nil
	s.mu.Unlock()
	for _, r := range helpers {
		recoverRun(r)
	}
	wg.Wait()
	s.endLeftStarts(ctx, left)
	s.askHeld(ctx, active)
	if len(active) > 0 {
		slog.Info("scheduler: recovery: sessions done", "sessions", recovered.Load(), "took", time.Since(began).Round(time.Millisecond))
	}
	// The new process can try a wake again only now.
	s.mu.Lock()
	grace := time.Now().UTC().Add(restartWakeGrace - owedWakeAfter)
	for _, entry := range s.runs {
		if !entry.parkedSince.IsZero() && entry.parkedSince.Before(grace) {
			entry.parkedSince = grace
		}
	}
	s.mu.Unlock()
	s.confirmPauses(ctx)
	s.refreshActivities(ctx)
	s.cleanupTerminalSidecars(ctx)
	s.logDrain(s.cleanupTerminalCreationKeyContainers(ctx))
	// The sidecars that survived reconciliation are the live references to
	// staged bridge binaries; anything they no longer name is a build no
	// container holds.
	s.collectStagedBridges()
	s.recoverOnWorkers(all)
	return nil
}

// noteRecoveredConfinement keeps how run was confined for the owner its
// recovery installs, until the returned function is called.
func (s *Scheduler) noteRecoveredConfinement(ctx context.Context, run domain.RunID) (drop func()) {
	c := s.confiner()
	if c == nil {
		return func() {}
	}
	conf, confined, err := c.Sandbox(ctx, run)
	if err != nil {
		// A run ever marked stays confined until a start decides again.
		slog.Warn("scheduler: recovery: read the session's confinement", "run", run, "error", err)
		if confined, err = c.EverMarked(ctx, run); err != nil {
			slog.Warn("scheduler: recovery: read whether the session was carried", "run", run, "error", err)
		}
		conf = carry.Confinement{Confined: confined}
	}
	if !confined {
		return func() {}
	}
	s.recoveredConfined.Store(run, conf)
	return func() { s.recoveredConfined.Delete(run) }
}

// copyAgentCosts hands the cost an older server kept in each session's
// record to the store, before anything reads a session's cost. A record
// with no cost is a session that server had charged nothing, unless this
// server wrote that the cost is not known.
func (s *Scheduler) copyAgentCosts(ctx context.Context) error {
	files, err := os.ReadDir(s.cfg.StateDir)
	if err != nil {
		return fmt.Errorf("scheduler: recovery: list session records: %w", err)
	}
	costs := map[domain.RunID]float64{}
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		run := domain.RunID(strings.TrimSuffix(f.Name(), ".json"))
		if sc, err := s.readSidecar(run); err == nil && !sc.AgentCostUnknown {
			costs[run] = sc.AgentCost
		}
	}
	if err := s.cfg.Store.CopyAgentCosts(ctx, costs); err != nil {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	return nil
}

// cleanupTerminalSidecars takes up the record each ended session left on
// disk. One whose session is gone is removed with what it names. One that
// names a sandbox, an end or pending work is installed with its end due,
// for the drain, which saves the work before it removes anything; nothing
// is destroyed here. A container a pending destroy did not name is looked
// up first, and a record whose lookup fails waits for the next pass. A pass
// that read every record marks the sandboxes listed, which removing a login
// waits for.
func (s *Scheduler) cleanupTerminalSidecars(ctx context.Context) {
	entries, err := os.ReadDir(s.cfg.StateDir)
	if err != nil {
		slog.Warn("scheduler: list sidecars during recovery", "error", err)
		return
	}
	complete, unread := true, ""
	incomplete := func(run domain.RunID, err error) {
		if complete {
			unread = s.sidecarPath(run) + ": " + err.Error()
		}
		complete = false
	}
	defer func() {
		switch {
		case ctx.Err() != nil:
		case complete:
			s.retainedListed.Store(true)
		default:
			s.retainedUnread.Store(unread)
		}
	}()
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		run := domain.RunID(strings.TrimSuffix(entry.Name(), ".json"))
		r, err := s.cfg.Store.GetRun(ctx, run)
		if errors.Is(err, store.ErrNotFound) {
			sc, serr := s.readSidecar(run)
			if serr != nil {
				incomplete(run, serr)
				slog.Warn("scheduler: read orphan sidecar during recovery", "path", s.sidecarPath(run), "error", serr)
			} else if derr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), run); derr != nil {
				incomplete(run, derr)
				slog.Warn("scheduler: retain orphan sidecar after destroy failure", "run", run, "error", derr)
			}
			continue
		}
		if err != nil {
			incomplete(run, err)
			slog.Warn("scheduler: load sidecar run during recovery", "run", run, "error", err)
			continue
		}
		if !r.Status.Terminal() {
			continue
		}
		if s.leftElsewhere(r) {
			err = s.recoverWorkerEnd(ctx, run)
		} else {
			err = s.adoptTerminalSidecar(ctx, run)
		}
		if err != nil {
			incomplete(run, err)
			slog.Warn("scheduler: take up an ended session's record", "run", run, "error", err)
		}
	}
}

// adoptTerminalSidecar installs ended session run's record with its end
// due, unless the session has a record installed or is open again. A
// record that names no sandbox or end is removed once the session's
// evidence is captured, and holds no member's home meanwhile.
func (s *Scheduler) adoptTerminalSidecar(ctx context.Context, run domain.RunID) error {
	sc, err := s.readSidecar(run)
	if err == nil && sc.RunID != string(run) {
		err = errors.New("scheduler: terminal sidecar ownership mismatch")
	}
	if err != nil {
		return err
	}
	s.nameHelperHost(ctx, run, &sc)
	var lookupErr error
	if sc.DestroyPending && sc.ContainerID == "" {
		cid, findErr := s.cfg.Runtime.FindByCreationKey(ctx, string(run))
		if findErr == nil || errors.Is(findErr, runtime.ErrNotFound) {
			// A container the runtime no longer has is destroyed.
			sc.ContainerID, sc.DestroyPending = string(cid), findErr == nil
		} else {
			// A container nobody can name may still mount a member's home:
			// its end holds the home until the runtime answers.
			lookupErr = fmt.Errorf("find the container of a pending destroy: %w", findErr)
			if sc.RunUser == "" {
				sc.RunUser = unknownRecoveryRunUser
			}
		}
	}
	// Under the same lock as a resume, which reopens the row.
	s.mu.Lock()
	if s.runs[run] != nil || s.pending[run] != nil {
		s.mu.Unlock()
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil || !r.Status.Terminal() {
		s.mu.Unlock()
		return err
	}
	if sc.ContainerID == "" && !sc.DestroyPending && sc.Ending == nil {
		s.mu.Unlock()
		return s.cleanupLeftoverContainer(ctx, "", run)
	}
	s.adoptEnding(r, sc)
	s.mu.Unlock()
	return lookupErr
}

// cleanupTerminalCreationKeyContainers closes the crash window where a
// terminal row survived but its sidecar write did not: the runtime creation
// key finds the container, whose end is then due as a record's would be.
// A lookup that fails leaves the end to look again, and until then the
// sandboxes are not all listed. It returns how many
// ended sessions with no record still have a checkout here.
func (s *Scheduler) cleanupTerminalCreationKeyContainers(ctx context.Context) int {
	workspaces, err := s.cfg.Store.ListWorkspaces(ctx)
	if err != nil {
		slog.Warn("scheduler: list workspaces for terminal cleanup", "error", err)
		return 0
	}
	checkouts := 0
	for _, workspace := range workspaces {
		runs, err := s.cfg.Store.ListRunsByWorkspace(ctx, workspace.ID)
		if err != nil {
			slog.Warn("scheduler: list runs for terminal cleanup", "workspace", workspace.ID, "error", err)
			continue
		}
		for _, r := range runs {
			if !r.Status.Terminal() || s.leftElsewhere(r) {
				continue
			}
			if _, err := os.Stat(s.sidecarPath(r.ID)); err == nil || !os.IsNotExist(err) {
				continue
			}
			cid, ferr := s.cfg.Runtime.FindByCreationKey(ctx, string(r.ID))
			switch {
			case errors.Is(ferr, runtime.ErrNotFound):
				if r.Worktree != "" {
					checkouts++
				}
				continue
			case ferr != nil && r.Worktree == "":
				// A container never exists before the checkout is recorded,
				// and the checkout is forgotten only once it is removed.
				slog.Warn("scheduler: skip creation-key lookup for a reclaimed checkout", "run", r.ID, "error", ferr)
				continue
			}
			sc := sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
			if ferr != nil {
				slog.Warn("scheduler: defer terminal creation-key cleanup", "run", r.ID, "error", ferr)
				s.retainedListed.Store(false)
				s.retainedUnread.Store(s.sidecarPath(r.ID) + ": " + ferr.Error())
				// The container may still mount a member's home.
				sc.RunUser = unknownRecoveryRunUser
			} else {
				s.recoverDestroyMetadata(ctx, cid, &sc)
			}
			// An ended row's record is adopted with its end due.
			if owner, admitted := s.admitDestroyPendingOwner(ctx, r, sc, cid); admitted {
				owner.lifecycleMu.Unlock()
			}
		}
	}
	return checkouts
}

const unknownRecoveryRunUser = "<unknown>"

func normalizeRecoveryRunUser(user string) string {
	if user == "" || user == "0" || user == "0:0" {
		return ""
	}
	return user
}

func (s *Scheduler) recoverDestroyMetadata(ctx context.Context, cid runtime.ID, sc *sidecar) {
	if sc == nil || (sc.RunUser != "" && sc.RunUser != unknownRecoveryRunUser) {
		return
	}
	info, err := s.runContainerInfo(ctx, domain.RunID(sc.RunID), cid)
	if err != nil {
		// A container with unknown identity may still mount a member home.
		// Reserve a conservative sentinel until destruction is confirmed.
		sc.RunUser = unknownRecoveryRunUser
		return
	}
	sc.RunUser = normalizeRecoveryRunUser(info.User)
	if sc.Home == "" {
		sc.Home = containerHome(info.Env)
	}
}

// runContainerInfo inspects the run's container, found by its creation key
// when cid is empty. A container that is gone returns an empty info and no
// error: it mounts no home.
func (s *Scheduler) runContainerInfo(ctx context.Context, run domain.RunID, cid runtime.ID) (runtime.ContainerInfo, error) {
	if cid == "" {
		found, err := s.cfg.Runtime.FindByCreationKey(ctx, string(run))
		if errors.Is(err, runtime.ErrNotFound) {
			return runtime.ContainerInfo{}, nil
		}
		if err != nil {
			return runtime.ContainerInfo{}, err
		}
		cid = found
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if errors.Is(err, runtime.ErrNotFound) {
		return runtime.ContainerInfo{}, nil
	}
	return info, err
}

// admitDestroyPendingOwner reports false when an existing owner or a changed
// row means cleanup belongs to someone else: an ended row's goes to its end.
func (s *Scheduler) admitDestroyPendingOwner(ctx context.Context, r *domain.Run, sc sidecar, cid runtime.ID) (*supervised, bool) {
	if r == nil {
		return nil, false
	}

	s.mu.Lock()
	if existing := s.runs[r.ID]; existing != nil || s.pending[r.ID] != nil {
		s.mu.Unlock()
		return nil, false
	}
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload run before destroy retry", "run", r.ID, "error", err)
		return nil, false
	}
	current, err := s.readSidecar(r.ID)
	if err != nil {
		if !os.IsNotExist(err) {
			s.mu.Unlock()
			slog.Warn("scheduler: reload sidecar before destroy retry", "run", r.ID, "error", err)
			return nil, false
		}
		current = sc
		// Without a sidecar nothing says whether the container mounts the
		// account owner's login, so a narrowed shared run holds it until the
		// container is gone. That never blocks the owner's own containers.
		if fresh.HomeMemberID != "" && fresh.AccountMember() != fresh.HomeMember() {
			current.LoginMember, current.LoginID = string(fresh.AccountMember()), fresh.AccountLogin
		}
	}
	if current.RunUser == "" || current.RunUser == unknownRecoveryRunUser {
		current.RunUser = sc.RunUser
	}
	if current.Home == "" {
		current.Home = sc.Home
	}
	if sc.DestroyPending {
		current.DestroyPending = true
	}
	if sc.CleanupError != "" {
		current.CleanupError = publicCleanupError(sc.CleanupError)
	}
	if current.ContainerID != "" && runtime.ID(current.ContainerID) != cid {
		s.mu.Unlock()
		return nil, false
	}
	current.RunID = string(r.ID)
	current.ContainerID = string(cid)
	if current.WorkspaceID == "" {
		current.WorkspaceID = string(fresh.WorkspaceID)
	}
	if fresh.Status.Terminal() {
		// An ended session's sandbox goes with its end, which saves first.
		s.adoptEnding(fresh, current)
		s.mu.Unlock()
		return nil, false
	}
	current.DestroyPending = true
	entry := s.entryFromSidecar(fresh, current)
	entry.containerID = cid
	entry.destroyPending = true
	entry.lifecycleMu.Lock()
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist destroy-pending owner", "run", r.ID, "error", werr)
	}
	s.mu.Unlock()
	return entry, true
}

// finishDestroyPending terminalizes an active recovery row only after the
// runtime confirms destruction, then drops every durable and in-memory owner.
// The caller must hold entry.lifecycleMu.
func (s *Scheduler) finishDestroyPending(ctx context.Context, entry *supervised) error {
	if entry == nil {
		return nil
	}
	// The caller has confirmed evidence and runtime cleanup. Keep this owner
	// installed until its release activity is durable in the cache pool.
	s.touchRunCache(entry.memberID, entry.runID, entry.workspaceID)
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.destroyPending {
		s.mu.Unlock()
		return nil
	}
	fresh, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		s.recordCleanupErrorLocked(entry, cleanupLookupError)
		s.mu.Unlock()
		return err
	}
	if s.joinedLaunch(fresh) && s.heldElsewhere(ctx, fresh) {
		s.mu.Unlock()
		return fmt.Errorf("session %s is still waiting for its machine to confirm removal", fresh.ID)
	}
	if !fresh.Status.Terminal() {
		reason := "server restarted"
		if entry.exitObserved {
			reason = fmt.Sprintf("server restarted: container exited %d", entry.exitCode)
		}
		reason = s.interruptedReasonLocked(entry.runID, reason)
		if err := s.transitionLocked(ctx, entry.runID, fresh.WorkspaceID, fresh.Status,
			domain.RunInterrupted, reason, ""); err != nil {
			s.recordCleanupErrorLocked(entry, cleanupStateError)
			s.mu.Unlock()
			return err
		}
	}
	entry.destroyPending = false
	entry.evidencePending = false
	entry.cleanupError = ""
	if entry.userReservation != nil {
		delete(s.credentialUsers, entry.userReservation)
		entry.userReservation = nil
	}
	delete(s.evidenceUnavailable, entry.runID)
	s.closeDone(entry)
	delete(s.runs, entry.runID)
	s.refused.Delete(entry.runID)
	s.mu.Unlock()
	s.removeSidecar(entry.runID)
	return nil
}
func (s *Scheduler) preserveRecoveryWork(ctx context.Context, run domain.RunID, task string) error {
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: load run before recovery snapshot", "run", run, "error", err)
		return err
	}
	if r.Status.Terminal() {
		// Terminal cleanup retries keep the original outcome and capture key.
		// Recommitting a finished checkout as interrupted would create a
		// different packet instead of completing its required evidence.
		return s.preserveRecoveryEvidence(ctx, r)
	}
	var committed, published string
	if r.Worktree != "" && !r.Spare {
		res := s.commitAndPublish(ctx, run, "wip: "+taskLine(task))
		committed, published = res.committed, res.published
	}
	// PublishRunBranch returns the authoritative bare-branch tip. If that
	// boundary failed, the local commit is the strongest durable identity;
	// only then fall back to the row/sidecar value from before recovery.
	identity := evidenceCommitIdentity(published, committed, -1)
	if published == "" && committed == "" {
		identity = r.LastCommit
		if sc, sidecarErr := s.readSidecar(run); sidecarErr == nil && sc.EvidenceIdentity != "" {
			identity = sc.EvidenceIdentity
		}
		if identity == "" {
			identity = "exit--1"
		}
	}
	if published != "" || committed != "" {
		if err := s.recordCommit(ctx, run, identity, time.Now().UTC()); err != nil {
			slog.Warn("scheduler: persist recovery commit identity", "run", run, "error", err)
		}
	}
	if err := s.persistEvidenceIdentity(run, identity); err != nil {
		return err
	}
	return s.captureRecovery(ctx, run, domain.RunInterrupted, identity)
}

// captureRecovery captures run's final state before a recovery path removes
// its sandbox, through captureRetained's bounded tries while run has an
// owner.
func (s *Scheduler) captureRecovery(ctx context.Context, run domain.RunID, outcome domain.RunStatus, identity string) error {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	var err error
	if entry != nil {
		err = s.captureRetained(ctx, entry, outcome, identity)
	} else {
		err = s.captureFinishEvidence(ctx, run, outcome, identity)
		logEvidenceFailure(run, err)
	}
	if err != nil {
		s.persistEvidencePending(run, identity, err)
	}
	return err
}

// recoverUnstarted destroys any container before interrupting, or a live
// agent would keep mutating the checkout. A crash between Runtime.Create and
// the sidecar write is reconciled through the container's creation key.
func (s *Scheduler) recoverUnstarted(ctx context.Context, r *domain.Run) {
	s.endLeftStart(ctx, r.ID)
	var (
		cid       runtime.ID
		sc        sidecar
		lookupErr error
	)
	if loaded, err := s.readSidecar(r.ID); err == nil && loaded.ContainerID != "" {
		sc = loaded
		cid = runtime.ID(loaded.ContainerID)
	} else {
		var found runtime.ID
		found, lookupErr = s.cfg.Runtime.FindByCreationKey(ctx, string(r.ID))
		if lookupErr == nil {
			cid = found
			sc = sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
		} else if !errors.Is(lookupErr, runtime.ErrNotFound) {
			slog.Warn("scheduler: creation-key lookup during recovery", "run", r.ID, "error", lookupErr)
		}
	}
	var owner *supervised
	if cid != "" {
		s.recoverDestroyMetadata(ctx, cid, &sc)
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, cid)
		if !admitted {
			return
		}
		defer owner.lifecycleMu.Unlock()
	} else if lookupErr != nil && !errors.Is(lookupErr, runtime.ErrNotFound) {
		sc = sidecar{
			RunID: string(r.ID), WorkspaceID: string(r.WorkspaceID),
			DestroyPending: true, RunUser: unknownRecoveryRunUser,
			CleanupError: cleanupLookupError,
		}
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, "")
		if !admitted {
			return
		}
		// Keep the synthetic owner until the bounded sweep can retry the
		// creation-key lookup. No runtime destruction is confirmed yet.
		defer owner.lifecycleMu.Unlock()
		return
	}
	if preserveErr := s.preserveRecoveryWork(ctx, r.ID, r.Task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery evidence", "run", r.ID, "error", preserveErr)
		return
	}
	if owner != nil {
		if derr := s.destroyDevelopmentContainer(ctx, r.ID, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordCleanupError(owner, cleanupRuntimeError)
			slog.Warn("scheduler: destroy orphaned container during recovery", "run", r.ID, "error", derr)
			return
		}
	}
	if owner != nil {
		if err := s.finishDestroyPending(ctx, owner); err != nil {
			slog.Warn("scheduler: finish orphaned container cleanup", "run", r.ID, "error", err)
		}
		return
	}
	s.interrupt(ctx, r)
}

// interrupt re-reads the status under s.mu so a kill that raced recovery is
// never overwritten.
// interruptedReasonLocked adds a recorded cleanup note to the reason an
// active run is interrupted with. The caller holds s.mu and clears the note
// once that reason is written.
func (s *Scheduler) interruptedReasonLocked(run domain.RunID, reason string) string {
	return withCleanupNote(reason, s.evidenceUnavailable[run])
}

func (s *Scheduler) interrupt(ctx context.Context, r *domain.Run) {
	s.mu.Lock()
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err == nil {
		if fresh.Status.Terminal() || s.runs[r.ID] != nil || s.pending[r.ID] != nil {
			s.mu.Unlock()
			return
		}
		err = s.transitionLocked(ctx, r.ID, r.WorkspaceID, fresh.Status, domain.RunInterrupted, s.interruptedReasonLocked(r.ID, "server restarted"), "")
		if err == nil {
			delete(s.evidenceUnavailable, r.ID)
		}
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: mark run interrupted", "run", r.ID, "error", err)
		return
	}
	if err := s.MarkDevelopmentContainerEnded(ctx, r.ID); err != nil {
		slog.Warn("scheduler: fence interrupted development sessions", "run", r.ID, "error", err)
		return
	}
	if err := s.StopDevelopmentRun(ctx, r.ID); err != nil {
		slog.Warn("scheduler: clean interrupted development resources", "run", r.ID, "error", err)
		return
	}
	s.removeSidecar(r.ID)
}
func (s *Scheduler) recoverSupervised(ctx context.Context, r *domain.Run) {
	if r.Status.Terminal() {
		if sc, err := s.readSidecar(r.ID); err == nil {
			if cleanupErr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), r.ID); cleanupErr != nil {
				slog.Warn("scheduler: cleanup terminal run container during recovery", "run", r.ID, "error", cleanupErr)
			}
		}
		return
	}
	sc, err := s.readSidecar(r.ID)
	if err == nil {
		s.nameHelperHost(ctx, r.ID, &sc)
	}
	if err != nil && !personalAccount(r) {
		s.recoverUnstarted(ctx, r)
		return
	}
	if err != nil && (r.SandboxReleasedAt == nil || !os.IsNotExist(err)) {
		s.endLeftStart(ctx, r.ID)
		s.interrupt(ctx, r)
		return
	}
	// An end the last server began goes on from the step it reached.
	if sc.Ending != nil {
		s.mu.Lock()
		if s.runs[r.ID] == nil && s.pending[r.ID] == nil {
			s.adoptEnding(r, sc)
		}
		s.mu.Unlock()
		return
	}
	// A destroy-pending owner is already on the cleanup path. It must not
	// be probed or attached as though the active container were resumable.
	if sc.DestroyPending {
		if entry, admitted := s.admitDestroyPendingOwner(ctx, r, sc, runtime.ID(sc.ContainerID)); admitted {
			entry.lifecycleMu.Unlock()
			s.retryDestroyPending(ctx, entry)
		}
		return
	}
	// An older server could mount a different member's login. Never
	// reattach to it, including a sandbox partway through a switch.
	swap := sc.AccountSwap
	if !personalAccount(r) || sc.LoginMember != "" && domain.MemberID(sc.LoginMember) != runLauncher(r) ||
		swap != nil && (swap.From != runLauncher(r) || swap.To != runLauncher(r)) {
		s.recoverUnstarted(ctx, r)
		return
	}
	if sc.HelperHost != "" && sc.ContainerID != "" {
		s.recoverHelper(ctx, r, sc)
		return
	}
	// A session whose sandbox was confirmed gone, or was being built, stays
	// open: it lost no sandbox under this restart.
	if (r.SandboxReleasedAt != nil || sc.Starting != nil) && s.recoverNoSandbox(ctx, r, &sc) {
		return
	}
	// A sidecar without a container, a failed account move's or a launch's
	// that never recorded one, names nothing to wait on: any container is
	// destroyed and the run interrupted.
	if sc.ContainerID == "" {
		s.recoverUnstarted(ctx, r)
		return
	}
	// The session's own sandbox started its agent: it has the files kept of
	// its conversation, which a later sandbox must not go back to.
	s.dropKeptConversation(r.ID)
	// A move to another account the previous process did not finish. With
	// the move's own container, the run is on the new account and an
	// Enhanced session gets the continuation it is owed. With the old container on a row already
	// moved, the container mounts a login the run no longer records, so it
	// is destroyed and the run interrupted. Otherwise the move never
	// recorded the account and the run carries on where it was.
	if swap := sc.AccountSwap; swap != nil {
		switch {
		case sc.ContainerID == swap.Container && r.Account() != swap.to():
			s.didNotSurvive(ctx, r, runtime.ID(sc.ContainerID))
			return
		case sc.ContainerID == swap.Container && swap.Sending:
			// The agent may be working on the continuation; sending it again
			// would repeat it, so the session only says it may be missing.
			// The driver takes the conversation up and drops the marker.
			s.acp.switchNotice(r.ID, "warning", "The continuation prompt may not have been delivered",
				"The session moved to "+s.accountLabel(ctx, swap.to(), r.Harness)+"; the continuation prompt may not have been delivered.")
		case sc.ContainerID == swap.Container:
			// Old servers also persisted automatic continuations. Only a
			// switch the owner requested can send a prompt after restart.
			if swap.Continuation != "" && swap.FromLogin != swap.ToLogin {
				segments, readErr := s.cfg.Store.ListRunAccountSegments(ctx, r.ID)
				if readErr != nil || len(segments) == 0 || segments[len(segments)-1].Reason != store.RunAccountManualReason {
					s.dropAccountSwap(r.ID, &sc)
				}
			} else if swap.Continuation == "" {
				s.dropAccountSwap(r.ID, &sc)
			}
		case r.Account() == swap.to():
			s.didNotSurvive(ctx, r, runtime.ID(sc.ContainerID))
			return
		default:
			s.dropAccountSwap(r.ID, &sc)
		}
	}
	cid := runtime.ID(sc.ContainerID)
	if sc.ExitObserved {
		s.finishRecoveredExit(ctx, r, sc)
		return
	}
	// A kill recorded while asleep finishes below, on the stopped container's exit.
	if sc.AsleepSince != nil && !sc.KillRequested && s.recoverAsleep(ctx, r, sc) {
		return
	}
	// The exit watcher started by supervision waits for the container to stop
	// running, so an exit after this inspect is still seen.
	info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid)
	switch {
	case inspectErr == nil && info.Exited:
		sc.ExitObserved = true
		sc.ExitCode = info.ExitCode
		if werr := s.writeSidecar(sc); werr != nil {
			slog.Warn("scheduler: persist exit_observed during recovery", "run", r.ID, "error", werr)
		}
		s.finishRecoveredExit(ctx, r, sc)
		return
	case errors.Is(inspectErr, runtime.ErrNotFound):
		if !sc.KillRequested && !r.Spare && sc.AsleepSince == nil {
			s.sandboxExit(ctx, s.entryFromSidecar(r, sc), -1)
		}
		s.didNotSurvive(ctx, r, cid)
		return
	case inspectErr == nil:
		if s.leaveSpareHalted(ctx, r, sc, cid) {
			return
		}
		// Any other spare the last server left halted runs again, to be
		// removed as one that ran.
		if vms, halts := s.cfg.Runtime.(runtime.HaltRuntime); halts && r.Spare && vms.Halted(ctx, cid) {
			if err := vms.Unhalt(ctx, cid); err != nil {
				slog.Warn("scheduler: recovery: run a halted spare session again", "run", r.ID, "error", err)
			}
		}
		s.attachAndSupervise(ctx, r, sc, cid)
		return
	case ctx.Err() != nil:
		return
	default:
		// A daemon error is not evidence of exit: own the container without
		// attaching and let the Wait owner retry.
		entry := s.adoptLiveSidecar(r, sc)
		if entry != nil {
			s.startSupervision(entry)
			s.resumeUsageReport(entry)
		}
	}
}

// finishRecoveredExit settles an exit no earlier server finalized. A code
// above 128 is a signal's, or the 255 Docker records for a container it lost
// in a host crash. Unless a kill, a report or a usage limit explains it, the
// host or the runtime stopped the run, which did not survive the restart.
// entryFromSidecar decides whether a report still counts: it drops the one
// an older server armed on an interactive run.
func (s *Scheduler) finishRecoveredExit(ctx context.Context, r *domain.Run, sc sidecar) {
	if sc.ExitCode > 128 && !sc.KillRequested && sc.UsageLimit == "" {
		entry := s.entryFromSidecar(r, sc)
		if entry.reported != "" {
			s.finalizeObservedExit(ctx, r, sc)
			return
		}
		s.sandboxExit(ctx, entry, sc.ExitCode)
		// Removed without a boot, the VM would take the work of the helpers
		// beside its session with it: the end boots it and parks theirs.
		if slots, err := s.helpersOf(ctx, r.ID); err != nil || len(slots) > 0 {
			sc.Ending = &endIntent{
				Kind: endKindEnding, Outcome: domain.RunInterrupted, Reason: fmt.Sprintf("server restarted: container exited %d", sc.ExitCode),
				Prefix: commitPrefix(domain.RunInterrupted), Step: protocol.SandboxStepSave,
			}
			s.mu.Lock()
			if s.runs[r.ID] == nil && s.pending[r.ID] == nil {
				s.adoptEnding(r, sc)
			}
			s.mu.Unlock()
			return
		}
		s.didNotSurvive(ctx, r, runtime.ID(sc.ContainerID))
		return
	}
	s.finalizeObservedExit(ctx, r, sc)
}

func (s *Scheduler) finalizeObservedExit(ctx context.Context, r *domain.Run, sc sidecar) {
	entry := s.entryFromSidecar(r, sc)
	// Lock order: lifecycleMu before Scheduler.mu. Claim finalizing before
	// releasing either, then finalize with both released.
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	if s.runs[r.ID] != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return
	}
	// Register under s.mu so a concurrent Kill cannot be overwritten by the
	// observed clean exit.
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		slog.Warn("scheduler: reload observed-exit run", "run", r.ID, "error", err)
		return
	}
	if fresh.Status.Terminal() {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		if derr := s.cleanupLeftoverContainer(context.Background(), entry.containerID, r.ID); derr != nil {
			slog.Warn("scheduler: retain observed-exit sidecar after destroy failure", "run", r.ID, "error", derr)
		}
		return
	}
	entry.status = fresh.Status
	s.runs[r.ID] = entry
	if s.runs[r.ID] != entry || entry.finalizing {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return
	}
	entry.finalizing = true
	moving := entry.usageLimit != "" && sc.ExitCode != 0
	if moving {
		// As goMove: Close cancels superCtx under s.mu before it waits.
		if s.superCtx.Err() != nil {
			s.mu.Unlock()
			entry.lifecycleMu.Unlock()
			return
		}
		s.wg.Add(1)
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if !moving {
		s.finalize(entry, sc.ExitCode)
		return
	}
	// A move to another account can take minutes; the other runs' recovery
	// does not wait for it. It starts once recovery has reconciled the run's
	// development resources against the old container, so the move's
	// reopenDevelopment is the last word on the new one.
	go func() {
		defer s.wg.Done()
		select {
		case <-s.recoveryReady:
			s.finalize(entry, sc.ExitCode)
		case <-s.superCtx.Done():
		}
	}()
}

func (s *Scheduler) preserveRecoveryEvidence(ctx context.Context, run *domain.Run) error {
	identity := run.LastCommit
	sc, err := s.readSidecar(run.ID)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("scheduler: read recovery evidence ownership: %w", err)
	}
	if err == nil {
		if sc.RunID != string(run.ID) {
			return errors.New("scheduler: recovery evidence ownership mismatch")
		}
		if sc.EvidenceIdentity != "" {
			identity = sc.EvidenceIdentity
		}
	}
	if identity == "" {
		identity = "none"
	}
	if err := s.persistEvidenceIdentity(run.ID, identity); err != nil {
		s.recordRunCleanupError(run.ID, cleanupStateError)
		return err
	}
	return s.captureRecovery(ctx, run.ID, run.Status, identity)
}

func (s *Scheduler) cleanupLeftoverContainer(ctx context.Context, cid runtime.ID, run domain.RunID) error {
	if r, err := s.cfg.Store.GetRun(ctx, run); err == nil {
		if evidenceErr := s.preserveRecoveryEvidence(ctx, r); evidenceErr != nil {
			return evidenceErr
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		s.recordRunCleanupError(run, cleanupLookupError)
		return fmt.Errorf("scheduler: load leftover session during recovery: %w", err)
	}
	if cid != "" {
		if derr := s.destroyDevelopmentContainer(ctx, run, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordRunCleanupError(run, cleanupRuntimeError)
			return fmt.Errorf("scheduler: destroy leftover container during recovery: %w", derr)
		}
	}
	s.removeSidecar(run)
	return nil
}
func (s *Scheduler) didNotSurvive(ctx context.Context, r *domain.Run, cid runtime.ID) {
	var owner *supervised
	if cid != "" {
		sc, serr := s.readSidecar(r.ID)
		if serr != nil && !os.IsNotExist(serr) {
			slog.Warn("scheduler: read sidecar before stale cleanup", "run", r.ID, "error", serr)
			return
		}
		if serr != nil {
			sc = sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
		}
		s.recoverDestroyMetadata(ctx, cid, &sc)
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, cid)
		if !admitted {
			return
		}
		defer owner.lifecycleMu.Unlock()
	}
	if preserveErr := s.preserveRecoveryWork(ctx, r.ID, r.Task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery evidence", "run", r.ID, "error", preserveErr)
		return
	}
	if owner != nil {
		if derr := s.destroyDevelopmentContainer(ctx, r.ID, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordCleanupError(owner, cleanupRuntimeError)
			slog.Warn("scheduler: destroy stale container during recovery", "run", r.ID, "error", derr)
			return
		}
	}
	if owner != nil {
		if err := s.finishDestroyPending(ctx, owner); err != nil {
			slog.Warn("scheduler: finish stale container cleanup", "run", r.ID, "error", err)
		}
		return
	}
	s.interrupt(ctx, r)
}

// admitRecoveryAttachment's lock is held by the caller through Attach and PTY
// setup, so nothing can replace the owner between probe and attachment.
func (s *Scheduler) admitRecoveryAttachment(ctx context.Context, r *domain.Run, cid runtime.ID) (*supervised, bool) {
	s.mu.Lock()
	if existing := s.runs[r.ID]; existing != nil || s.pending[r.ID] != nil {
		s.mu.Unlock()
		return nil, false
	}
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload run before recovery attach", "run", r.ID, "error", err)
		return nil, false
	}
	current, err := s.readSidecar(r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload sidecar before recovery attach", "run", r.ID, "error", err)
		return nil, false
	}
	if fresh.Status.Terminal() || current.ContainerID == "" ||
		runtime.ID(current.ContainerID) != cid ||
		(current.RunID != "" && current.RunID != string(r.ID)) ||
		current.DestroyPending {
		s.mu.Unlock()
		return nil, false
	}
	mode := current.Mode
	if mode == "" {
		mode = fresh.Mode
	}
	resumeReported := current.Paused && (current.Retained || current.RetainedUntil != nil) &&
		current.ReportedOutcome != "" && mode.Interactive()
	// The active row is authoritative if a relaunch won just before this
	// admission. Do not let a stale retained marker turn this owner into a
	// terminal cleanup candidate.
	current.Retained = false
	current.RetainedUntil = nil
	current.DestroyPending = false
	current.CleanupError = ""
	entry := s.entryFromSidecar(fresh, current)
	entry.containerID = cid
	entry.lifecycleMu.Lock()
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if resumeReported {
		// An older server could pause a reported run before committing its
		// terminal row. The active row now wins: recover the same live
		// container rather than leaving the upgraded idle outcome frozen.
		s.mu.Unlock()
		resumeErr := s.cfg.Runtime.Resume(ctx, cid)
		s.mu.Lock()
		if resumeErr != nil {
			delete(s.runs, r.ID)
			s.refused.Delete(r.ID)
			s.syncRunUserReservationsLocked()
			s.mu.Unlock()
			entry.lifecycleMu.Unlock()
			slog.Warn("scheduler: resume legacy reported container", "run", r.ID, "error", resumeErr)
			return nil, false
		}
		entry.paused = false
	}
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist recovered run owner", "run", r.ID, "error", werr)
	} else if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
		slog.Warn("scheduler: recover run input publication", "run", r.ID, "error", perr)
	}
	s.mu.Unlock()
	return entry, true
}

// cleanupFailedRecoveryAttachment keeps the owner in s.runs until cleanup
// completes so no second owner fills a gap. Caller holds entry.lifecycleMu.
// A sandbox on a worker, remote, is never cleaned up for it: the attachment
// is tried again.
func (s *Scheduler) cleanupFailedRecoveryAttachment(ctx context.Context, entry *supervised, cid runtime.ID, remote bool) {
	if entry == nil {
		return
	}
	if remote {
		s.letGoOfRecovery(entry)
		return
	}
	var pendingSidecar sidecar
	s.mu.Lock()
	if s.runs[entry.runID] != entry {
		s.mu.Unlock()
		return
	}
	entry.containerID = cid
	entry.destroyPending = true
	pendingSidecar = entry.sidecar()
	s.mu.Unlock()
	if err := s.writeSidecar(pendingSidecar); err != nil {
		slog.Warn("scheduler: persist recovery attachment cleanup owner", "run", entry.runID, "error", err)
	}
	if preserveErr := s.preserveRecoveryWork(ctx, entry.runID, entry.task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery attachment evidence", "run", entry.runID, "error", preserveErr)
		return
	}
	if err := s.destroyDevelopmentContainer(ctx, entry.runID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		s.recordCleanupError(entry, cleanupRuntimeError)
		slog.Warn("scheduler: destroy failed recovery attachment", "run", entry.runID, "error", err)
		return
	}
	if err := s.finishDestroyPending(ctx, entry); err != nil {
		slog.Warn("scheduler: finish failed recovery attachment cleanup", "run", entry.runID, "error", err)
	}
}

func (s *Scheduler) resumeRecoveredAgent(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	driver := s.entryDriver(entry)
	backoff := recoveryPTYRetryInitial
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := driver.Resume(ctx, entry, att)
		if !errors.Is(err, ptyhost.ErrSnapshotPending) {
			return err
		}

		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		}
		if backoff < recoveryPTYRetryMax/2 {
			backoff *= 2
		} else {
			backoff = recoveryPTYRetryMax
		}
	}
}

func (s *Scheduler) attachAndSupervise(ctx context.Context, r *domain.Run, sc sidecar, cid runtime.ID) {
	// Older sidecars lack HOME and RunUser; unknown users need another
	// inspection. A failed inspection is not evidence of exit.
	metadataRecovered := false
	if sc.Home == "" || sc.RunUser == "" || sc.RunUser == unknownRecoveryRunUser {
		info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid)
		switch {
		case errors.Is(inspectErr, runtime.ErrNotFound):
			metadataRecovered = sc.RunUser != ""
			sc.RunUser = ""
		case inspectErr != nil:
			slog.Warn("scheduler: inspect container metadata during recovery", "run", r.ID, "container", cid, "error", inspectErr)
			if sc.RunUser == "" {
				sc.RunUser = unknownRecoveryRunUser
				metadataRecovered = true
			}
		default:
			if sc.Home == "" {
				sc.Home = containerHome(info.Env)
				if sc.Home == "" {
					slog.Warn("scheduler: recovered container has no absolute HOME", "run", r.ID, "container", cid)
				} else {
					metadataRecovered = true
				}
			}
			if sc.RunUser == "" || sc.RunUser == unknownRecoveryRunUser {
				user := normalizeRecoveryRunUser(info.User)
				metadataRecovered = metadataRecovered || sc.RunUser != user
				sc.RunUser = user
			}
		}
	}
	entry, admitted := s.admitRecoveryAttachment(ctx, r, cid)
	if !admitted {
		return
	}
	defer entry.lifecycleMu.Unlock()

	if metadataRecovered {
		s.mu.Lock()
		if s.runs[r.ID] == entry {
			entry.home = sc.Home
			entry.runUser = sc.RunUser
			s.syncRunUserReservationsLocked()
			if werr := s.writeSidecar(entry.sidecar()); werr != nil {
				slog.Warn("scheduler: persist recovered container metadata", "run", r.ID, "error", werr)
			}
		}
		s.mu.Unlock()
	}
	if !sc.Paused {
		if err := s.checkMountedCodex(ctx, r, cid, sc.Home); err != nil {
			s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "cannot recover the named Codex login: "+err.Error())
			if ctx.Err() == nil {
				s.cleanupFailedRecoveryAttachment(ctx, entry, cid, elsewhere(r))
			}
			return
		}
	}
	s.settleSwitch(ctx, entry)
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err == nil {
		entry.branchMu.Lock()
		if berr := s.settleBranch(ctx, entry, r); berr != nil {
			slog.Warn("scheduler: settle the session's branch after the restart", "run", r.ID, "error", berr)
		}
		entry.branchMu.Unlock()
		if werr := s.cfg.Git.StartDiffWatch(ctx, r.WorkspaceID, r.ID); werr != nil {
			slog.Warn("scheduler: restart diff watch", "run", r.ID, "error", werr)
		}
		// The agent survived the restart: a file that cannot be rewritten
		// is taken out, and the agent goes on without it. One that cannot
		// be taken out either leaves the session to the next start, its
		// container kept.
		if rerr := s.packStandardSurviving(ctx, entry); rerr != nil {
			if errors.Is(rerr, errContextStayed) {
				_ = att.Close()
				s.cfg.Git.StopDiffWatch(r.ID)
				s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "session not taken up after the restart: "+rerr.Error())
				return
			}
			s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "instructions file not rewritten: "+rerr.Error())
		}
		if serr := s.resumeRecoveredAgent(ctx, entry, att); serr != nil {
			_ = att.Close()
			s.cfg.Git.StopDiffWatch(r.ID)
			if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(serr, ctxErr) {
				return
			}
			s.cleanupFailedRecoveryAttachment(ctx, entry, cid, elsewhere(r))
			return
		}
		s.startSupervision(entry)
		s.resumeUsageReport(entry)
		// An agent that exited while no server ran told nobody.
		s.syncWoken(ctx, entry)
		if sc.KillRequested {
			if serr := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); serr != nil {
				slog.Warn("scheduler: re-issue persisted kill during recovery", "run", r.ID, "error", serr)
			}
		}
		return
	}
	s.cleanupFailedRecoveryAttachment(ctx, entry, cid, elsewhere(r))
}

func containerHome(env []string) string {
	for _, value := range env {
		name, candidate, ok := strings.Cut(value, "=")
		if ok && name == "HOME" && strings.HasPrefix(candidate, "/") {
			return candidate
		}
	}
	return ""
}

// recoveredConfinement is the stored confinement recovery read for run
// when it is that of sandbox, the one the record names, or when it names
// no sandbox, as for a run taken as confined because it was ever marked.
func (s *Scheduler) recoveredConfinement(run domain.RunID, sandbox string) carry.Confinement {
	if v, ok := s.recoveredConfined.Load(run); ok {
		if c := v.(carry.Confinement); c.Sandbox == "" || sandbox != "" && string(c.Sandbox) == sandbox {
			return c
		}
	}
	return carry.Confinement{}
}

// parkedOnStop reports whether r is parked on a stop only a start of its
// sandbox or agent ends.
func parkedOnStop(r *domain.Run) bool {
	return r.ParkedOn(domain.GuestStoppedReasonPrefix) || r.ParkedOn(domain.SandboxNotStartedReasonPrefix) || r.ParkedOn(domain.AgentNotRunningReasonPrefix)
}

func (s *Scheduler) entryFromSidecar(r *domain.Run, sc sidecar) *supervised {
	if intent := sc.HarnessIntent; intent != nil {
		if intent.Target != r.Harness {
			sc.AgentKeeper = nil
		} else {
			sc.AgentSessionID, sc.OwnConversation = r.HarnessSessionID, r.HarnessSessionID
			sc.AdapterHarness, sc.ConversationChosen = r.Harness, true
			sc.SideBoundary = &standardSideBoundary{Since: intent.Since}
			sc.HarnessIntent = nil
		}
	}
	started := time.Now().UTC()
	if r.StartedAt != nil {
		started = *r.StartedAt
	}
	var pendingInputs []domain.RunInputRequest
	var inputOpened map[domain.RunInputRequest]time.Time
	var inputPublishPending bool
	if !r.Status.Terminal() && !sc.ExitObserved && !sc.DestroyPending &&
		r.StartedAt != nil && sc.InputStartedAt != nil && sc.InputStartedAt.Equal(*r.StartedAt) {
		updates := []domain.RunInputUpdate{{Operation: "replace", Requests: sc.PendingInputs}}
		if err := domain.ValidateRunInputUpdates(updates); err == nil {
			pendingInputs, _ = reduceRunInputs(nil, updates)
			inputPublishPending = sc.InputPublishPending
			// An older sidecar has no times: its requests opened, as far
			// as this process knows, now.
			inputOpened = stampInputs(nil, nil, time.Now().UTC(), nil, pendingInputs)
			if len(sc.InputOpenedAt) == len(sc.PendingInputs) {
				for i, request := range sc.PendingInputs {
					if _, ok := inputOpened[request]; ok {
						inputOpened[request] = sc.InputOpenedAt[i]
					}
				}
			}
		} else {
			slog.Warn("scheduler: discard invalid input sidecar", "run", r.ID, "error", err)
		}
	}
	// Nothing has been observed since the restart, so the park begins here.
	var parked, reportedAt time.Time
	if sc.agentReport().State == agentstatus.Idle {
		parked = time.Now().UTC()
	}
	// The finish deadline restarts with the server, like the park above.
	// An armed run whose turn already ended is due at once: no further
	// turn-end wait will come to finish it.
	if sc.ReportedOutcome != "" {
		reportedAt = time.Now().UTC()
		if turnEnd(sc.agentReport()) && len(pendingInputs) == 0 {
			reportedAt = reportedAt.Add(-reportFinishDeadline)
		}
	}
	var relaunched, idleAt, answeredAt, noticeAt, turnStarted time.Time
	if sc.RelaunchedAt != nil {
		relaunched = *sc.RelaunchedAt
	}
	if sc.IdleReportAt != nil {
		idleAt = *sc.IdleReportAt
	}
	if sc.IdleAnsweredAt != nil {
		answeredAt = *sc.IdleAnsweredAt
	}
	if sc.IdleNoticeAt != nil {
		noticeAt = *sc.IdleNoticeAt
	}
	if sc.TurnStartedAt != nil {
		turnStarted = *sc.TurnStartedAt
	}
	mode := sc.Mode
	if mode == "" {
		mode = r.Mode
	}
	// A start over a shell, or a switch, runs the command it writes there
	// before the swap, which the record may not follow.
	next, _ := os.ReadFile(filepath.Join(sc.CoordDir, coordtransport.NextCommandName))
	startedOnAppServer := r.Harness == "codex" && sc.CoordDir != "" && bytes.Contains(next, []byte("codex-app-server"))
	// A mode switch writes the sidecar before the run row.
	acp := r.ACP
	if mode.Interactive() {
		acp = mode == domain.LaunchACP
	}
	// Older servers armed interactive reports for terminal completion. Upgrade
	// an active owner to a nonterminal outcome instead. A boot-time watermark fences old outbox retries.
	if mode.Interactive() &&
		!r.Status.Terminal() && sc.ReportedOutcome != "" {
		sc.IdleReason = reportedClose(sc.ReportedOutcome).reason
		sc.IdleShown = false
		idleAt = time.Now().UTC()
		sc.ReportedOutcome = ""
	}
	// A crash can leave the shown sidecar durable before the parked row.
	// Reapply that pending outcome, but never mark an already reviewed one unseen.
	// A broken wait's reason, the turnEndedReason of an outranked one, or a
	// stop the server wrote, stands in for a shown wait, never for another
	// outcome: the stop outranks the wait until the session starts again.
	shownWait, _, _ := cutWaiting(sc.IdleReason)
	behindShown := sc.Stalled == domain.StallMessageBehindTurn && sc.StalledReason == r.Reason
	if sc.IdleShown && (r.Status != domain.RunNeedsAttention ||
		r.Reason != publicRunStatusReason(sc.IdleReason) &&
			(shownWait == "" || !strings.HasPrefix(r.Reason, waitBrokenReasonPrefix) && !behindShown && r.Reason != turnEndedReason && !parkedOnStop(r))) {
		sc.IdleShown = false
	}
	// An older server parked a session at its disk limit with the size it
	// reached as its start error, which no start failed.
	if r.Reason == domain.DiskLimitReasonPrefix+sc.StartError {
		sc.StartError = ""
	}
	timed := seedTimed(s.timedOn(), r, sc, time.Now().UTC(), s.cfg.PollInterval)
	var asleepSince, lastUsedSaved time.Time
	if sc.AsleepSince != nil {
		asleepSince = *sc.AsleepSince
	}
	if r.LastUsedAt != nil {
		lastUsedSaved = *r.LastUsedAt
	}
	var wakeErr error
	if sc.WakeError != "" {
		wakeErr = errors.New(sc.WakeError)
	}
	// status_changed_at is no earlier than the turn's end and survives a
	// restart, and the restart's own retry of a wake gets restartWakeGrace.
	// A run already stalled keeps its stall and the item its reason names.
	parkedSince := time.Now().UTC().Add(restartWakeGrace - owedWakeAfter)
	var owed, behind string
	var stalled domain.Stall
	if sc.StalledReason == r.Reason {
		stalled = sc.Stalled
	}
	switch {
	case stalled == domain.StallMessageBehindTurn:
		// A release before this one wrote the reason with other words; it
		// stands as stored while the stall lasts, so it is not told again.
		parkedSince, behind = time.Time{}, r.Reason
	case stalled == domain.StallOwedWake:
		parkedSince, owed = time.Time{}, strings.TrimPrefix(r.Reason, waitBrokenReasonPrefix)
	case r.StatusChangedAt != nil && r.StatusChangedAt.After(parkedSince):
		parkedSince = *r.StatusChangedAt
	}
	// An adopted Enhanced session replays the start notice of the turn a
	// stall parked, stamped a little later than the notice recorded here.
	// Any turn that started before this restart is that turn still, and
	// its notice says nothing new.
	var stallTurn time.Time
	if acp && r.Status == domain.RunNeedsAttention && (stalled == domain.StallMessageBehindTurn || strings.HasPrefix(r.Reason, stalledReasonPrefix)) {
		stallTurn = time.Now().UTC()
	}
	// Only an Enhanced session is adopted, and replays its requests.
	var inputRestored map[domain.RunInputRequest]time.Time
	if acp {
		inputRestored = maps.Clone(inputOpened)
	}
	var helper *helperSandbox
	if sc.HelperHost != "" {
		helper = &helperSandbox{host: sc.HelperHost, links: sc.HelperLinks}
	}
	entry := &supervised{
		runID:     r.ID,
		onMachine: r.ChosenMachine != "",
		helper:    helper,
		// Older sidecars have no workspace scope; the row is the source of truth.
		workspaceID: r.WorkspaceID,
		containerID: runtime.ID(sc.ContainerID),
		task:        r.Task,
		memberID:    r.HomeMember(),
		loginMember: domain.MemberID(sc.LoginMember),
		loginID:     sc.LoginID,
		account:     r.Account(),
		confined:    s.recoveredConfinement(r.ID, sc.ContainerID),
		// Reattaching makes a full-screen agent repaint; without the saved
		// report that repaint would read as work resuming.
		reporter:            sc.Reporter,
		agentReport:         sc.agentReport(),
		pendingInputs:       pendingInputs,
		inputOpened:         inputOpened,
		inputRestored:       inputRestored,
		inputPublishPending: inputPublishPending,
		parkedAt:            parked,
		reported:            sc.ReportedOutcome,
		reportedAt:          reportedAt,
		idleReason:          sc.IdleReason,
		idleShown:           sc.IdleShown,
		idleReportID:        sc.IdleReportID,
		idleReportAt:        idleAt,
		answeredAt:          answeredAt,
		noticeAt:            noticeAt,
		noticeSeen:          noticeAt,
		promptsLost:         true,
		laterReport:         sc.IdleLaterReport,
		launchMode:          mode,
		acp:                 acp,
		appServer:           sc.AppServer || mode == domain.LaunchTUI && startedOnAppServer,
		agentStartedAt:      sc.AgentStartedAt,
		serverTurn:          sc.ServerTurn,
		idleWake:            sc.IdleWake,
		harness:             r.Harness,
		status:              r.Status,
		reason:              r.Reason,
		workersReason:       sc.WorkersReason,
		activity:            r.Activity,
		startedAt:           started,
		quietFrom:           time.Now().UTC(),
		relaunchedAt:        relaunched,
		turnStartedAt:       turnStarted,
		parkedSince:         parkedSince,
		owedWake:            owed,
		stalled:             stalled,
		// A shown wait's reason is the agent's summary, whatever it reads.
		midTurn:            r.Status == domain.RunNeedsAttention && (stalled == domain.StallMessageBehindTurn || turnShown(r.Reason) && (!sc.IdleShown || shownWait == "")),
		stallTurnAt:        stallTurn,
		behindTurn:         behind,
		stalledOver:        sc.StalledOver,
		betweenTurns:       sc.BetweenTurns,
		paused:             sc.Paused,
		diskHeld:           sc.DiskHeld,
		pauseNote:          sc.PauseNote,
		pausing:            sc.PauseUnconfirmed,
		memorySaved:        sc.MemorySaved,
		killRequested:      sc.KillRequested,
		destroyPending:     sc.DestroyPending,
		evidencePending:    sc.EvidencePending,
		captureRetry:       cleanupRetry{attempts: sc.CaptureAttempts, next: sc.CaptureRetryAt},
		captureWaived:      sc.CaptureWaived,
		cleanupError:       publicCleanupError(sc.CleanupError),
		runUser:            sc.RunUser,
		home:               sc.Home,
		scoped:             sc.Scoped,
		egress:             sc.Egress,
		exitObserved:       sc.ExitObserved,
		exitCode:           sc.ExitCode,
		evidenceIdentity:   sc.EvidenceIdentity,
		bridgeDigest:       sc.BridgeDigest,
		workerLayout:       sc.WorkerLayout,
		bridgePath:         sc.BridgePath,
		coordDir:           sc.CoordDir,
		gitAuthorEmail:     sc.GitAuthorEmail,
		adapterHarness:     sc.AdapterHarness,
		harnessIntent:      sc.HarnessIntent,
		agentSessionID:     sc.AgentSessionID,
		sideBoundary:       sc.SideBoundary,
		conversationErr:    sc.ConversationError,
		resumable:          sc.Resumable,
		conversationChosen: sc.ConversationChosen,
		ownConversation:    sc.OwnConversation,
		refusedTurns:       sc.RefusedTurns,
		refusedSince:       sc.RefusedSince,
		agentCost:          sc.AgentCost,
		agentCostUnknown:   sc.AgentCostUnknown,
		agentExec:          sc.AgentExec,
		agentKeeper:        sc.AgentKeeper,
		switchIntent:       sc.Switch,
		accountSwap:        sc.AccountSwap,
		usageLimit:         sc.UsageLimit,
		asleepSince:        asleepSince,
		asleepSaved:        sc.AsleepSaved,
		wakeErr:            wakeErr,
		loadErr:            sc.LoadError,
		spare:              spareLeft(r, sc.Spare),
		done:               make(chan struct{}),
		starting:           sc.Starting,
		startErr:           sc.StartError,
		returnWaits:        sc.ReturnWaits,
		// A record an older server wrote has no person's pause of its own,
		// nor an end, whose freeze is no pause.
		personPaused:  sc.PersonPaused || sc.Paused && sc.AsleepSince == nil && !sc.DiskHeld && sc.Ending == nil,
		endedBefore:   sc.EndedBefore,
		end:           sc.Ending,
		finalizing:    sc.Ending != nil,
		lastUsed:      latest(seedLastUsed(r, sc), timed.Used),
		timed:         timed,
		lastUsedSaved: lastUsedSaved,
		withdrawn:     sc.Withdrawn,
		diskAdopted:   true,
		diskNoticed:   sc.DiskNoticed,
		diskFull:      sc.DiskFull,
		diskAllowance: sc.DiskAllowance,
		revivedAt:     sc.RevivedAt,
		helpers:       leftHelperSet(s.leftHelpers[r.ID]),
	}
	s.noteRefusals(entry)
	return entry
}
