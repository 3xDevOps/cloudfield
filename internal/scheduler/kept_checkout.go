package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// errKeptBusy is why a session's kept checkout is left alone for now.
var errKeptBusy = errors.New("it has a sandbox, or one is starting or ending")

// keptCheckFailed starts the reason a checkout is kept whose check failed.
const keptCheckFailed = "Cloudfield could not check this checkout for work a commit cannot carry"

// sandboxNoneLocked reports a record whose session has no sandbox, and none
// starting or ending. The caller holds Scheduler.mu.
func (e *supervised) sandboxNoneLocked() bool {
	return e.gone && e.starting == nil && !e.endingLocked()
}

// holdKept holds run's session, which has no sandbox and none starting or
// ending, so that none starts until release: under the lifecycle lock of
// its record or, for an ended session with none, of a record that lasts as
// long as the hold, which a resume answers as still ending. It returns the
// session's row as read under the hold.
func (s *Scheduler) holdKept(ctx context.Context, run domain.RunID) (*domain.Run, func(), error) {
	busy := fmt.Errorf("%w: session %s: %w", ErrInvalidTransition, run, errKeptBusy)
	for {
		s.mu.Lock()
		entry, own := s.runs[run], false
		if entry == nil {
			r, err := s.cfg.Store.GetRun(ctx, run)
			if err == nil && (!r.Status.Terminal() || s.pending[run] != nil) {
				err = busy
			}
			switch left, readErr := s.readSidecar(run); {
			case err != nil:
			case readErr == nil && (left.ContainerID != "" || left.DestroyPending || left.EvidencePending):
				err = busy
			case readErr != nil && !os.IsNotExist(readErr):
				err = fmt.Errorf("scheduler: read session %s's record: %w", run, readErr)
			}
			if err != nil {
				s.mu.Unlock()
				return nil, nil, err
			}
			entry, own = &supervised{runID: run, workspaceID: r.WorkspaceID, status: r.Status, gone: true, done: make(chan struct{})}, true
			s.runs[run] = entry
		}
		none := entry.sandboxNoneLocked()
		s.mu.Unlock()
		if !none {
			return nil, nil, busy
		}
		drop := func() {
			if !own {
				return
			}
			s.mu.Lock()
			if s.runs[run] == entry {
				delete(s.runs, run)
			}
			s.mu.Unlock()
			s.closeDone(entry)
		}
		if err := entry.lockLifecycle(ctx); err != nil {
			drop()
			return nil, nil, err
		}
		s.mu.Lock()
		replaced := s.runs[run] != entry
		none = !replaced && entry.sandboxNoneLocked()
		s.mu.Unlock()
		if !none {
			entry.lifecycleMu.Unlock()
			drop()
			if replaced {
				continue
			}
			return nil, nil, busy
		}
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			entry.lifecycleMu.Unlock()
			drop()
			return nil, nil, err
		}
		return r, func() {
			drop()
			entry.lifecycleMu.Unlock()
		}, nil
	}
}

// removeCheckoutByRule removes each checkout of r's session, its own and
// each extra repository's, that holds nothing its branch lacks, once it has
// checked them for work a commit cannot carry and captured evidence, none
// with no evidenceKey; a check that fails keeps them all, as does an open
// session that works in r's checkout. A kept one is a checkout-kept row of
// r with why; once none is kept, every row of r goes and r's checkout is
// forgotten. The caller holds the session, so nothing starts in a checkout
// meanwhile. The evidence service keeps one packet per evidenceKey and
// holds the session from that capture through the removal. check is
// checkUncarried, but for a caller that has just made the check pass.
func (s *Scheduler) removeCheckoutByRule(ctx context.Context, r *domain.Run, evidenceKey string, check func(context.Context, domain.RunID) error) error {
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: list the open sessions before removing session %s's checkout: %w", r.ID, err)
	}
	for _, a := range active {
		if a.ID != r.ID && a.Worktree != "" && a.Worktree == r.Worktree {
			return fmt.Errorf("scheduler: session %s's checkout is kept: open session %s works in it", r.ID, a.ID)
		}
	}
	s.mu.Lock()
	var park *parkRequest
	var captured *capturedRelease
	if entry := s.runs[r.ID]; entry != nil && entry.end != nil {
		park, captured = entry.end.Park, entry.end.Captured
	}
	s.mu.Unlock()
	switch {
	case park != nil:
		if s.images == nil || s.parks == nil {
			return errors.New("scheduler: cannot verify parked disks")
		}
		if err = s.checkParkSelection(ctx, r.ID, *park); err != nil {
			return err
		}
	case captured != nil:
		if !s.capturing() {
			return errors.New("scheduler: cannot verify captured work")
		}
		// The VM is gone: the receipts its removal checked name the disks,
		// and are all that the release keeps of them.
		if err = s.captures.ReleaseCapture(ctx, r.ID, captured.Generation, captured.Wake, checkoutKeys(r)); err != nil {
			return err
		}
	default:
		if checkErr := check(ctx, r.ID); checkErr != nil {
			err = fmt.Errorf("scheduler: check session %s's checkout for work a commit cannot carry: %w", r.ID, checkErr)
			held, listErr := s.cfg.Store.ListPublishRefusals(ctx, r.ID)
			if listErr != nil {
				return errors.Join(err, fmt.Errorf("scheduler: read session %s's unpublished branches: %w", r.ID, listErr))
			}
			kept := slices.DeleteFunc(held, func(h domain.PublishRefusal) bool { return h.Outcome != domain.PublishCheckoutKept || h.Key == r.ID })
			failure := boundedError(keptCheckFailed + ": " + gitengine.ReasonText(checkErr))
			s.recordKeptCheckouts(ctx, r, append(kept, domain.PublishRefusal{Key: r.ID, Outcome: domain.PublishCheckoutKept, Failure: failure}))
			return err
		}
		if err = s.retireCheckoutSelection(ctx, r); err != nil {
			return err
		}
	}
	remove := func(cleanupCtx context.Context) error {
		cleanupCtx, cancel := context.WithTimeout(cleanupCtx, checkoutCleanupTimeout)
		defer cancel()
		if devErr := s.deleteDevelopment(cleanupCtx, r.ID); devErr != nil {
			return devErr
		}
		if park != nil || captured != nil {
			return s.images.RemoveParkedCheckouts(cleanupCtx, r.ID, checkoutKeys(r))
		}
		if rmErr := s.cfg.Git.RemoveRunCheckout(cleanupCtx, r.ID); rmErr != nil {
			return fmt.Errorf("scheduler: remove session checkout: %w", rmErr)
		}
		return nil
	}
	if evidenceKey == "" {
		err = remove(ctx)
	} else {
		err = s.captureEvidence(ctx, r.ID, store.EvidenceFinish, evidenceKey, remove)
	}
	var kept []domain.PublishRefusal
	for _, f := range gitengine.FinalFailures(err) {
		if f.Outcome == domain.PublishCheckoutKept {
			row := f.PublishRefusal
			row.Failure = boundedError(row.Failure)
			kept = append(kept, row)
		}
	}
	if len(kept) > 0 {
		s.recordKeptCheckouts(ctx, r, kept)
	}
	if err != nil {
		return err
	}
	s.publishRefusedMu.Lock()
	delete(s.publishRefused, r.ID)
	held, err := s.cfg.Store.ListPublishRefusals(ctx, r.ID)
	for _, h := range held {
		note := publishedNote
		if h.Outcome == domain.PublishCheckoutKept {
			note = keptRemovedNote
		}
		s.dropPublishRefusalLocked(ctx, r.WorkspaceID, h, note)
	}
	s.publishRefusedMu.Unlock()
	if err != nil {
		err = fmt.Errorf("scheduler: read session %s's unpublished branches: %w", r.ID, err)
	}
	return errors.Join(err, s.clearWorktree(ctx, r))
}

// checkUncarried checks run's checkouts for work a commit cannot carry on
// the check's budget: git over the files the session wrote can run for
// ever. It counts the checks of run in a row that ran out of it.
func (s *Scheduler) checkUncarried(ctx context.Context, run domain.RunID) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.uncarriedCheck)
	defer cancel()
	err := s.cfg.Git.CheckUncarried(ctx, run)
	s.publishRefusedMu.Lock()
	if errors.Is(err, context.DeadlineExceeded) {
		s.slowChecks[run]++
	} else {
		delete(s.slowChecks, run)
	}
	s.publishRefusedMu.Unlock()
	return err
}

// clearWorktree forgets r's checkout, which is gone, unless r's row has
// moved on to another.
func (s *Scheduler) clearWorktree(ctx context.Context, r *domain.Run) error {
	if r.Worktree == "" {
		return nil
	}
	if clearer, ok := s.cfg.Store.(store.RunWorktreeStore); ok {
		return clearer.ClearRunWorktree(ctx, r.ID, r.Worktree, r.Status)
	}
	cleared := *r
	cleared.Worktree = ""
	return s.cfg.Store.UpdateRun(ctx, &cleared)
}

// goRetryKept runs, off the supervisor's loop, one pass over the checkouts
// Cloudfield keeps, unless a pass is still running: of every ended session
// with an unpublished branch or whose checkout is still on this server. For
// one session at a time that has no sandbox, and none starting or ending,
// it publishes what it can, commits again a failed commit of a checkout on
// the server, and removes each checkout that holds nothing its branch
// lacks. A session whose checks ran out their budget goes after the others.
// Shutdown cancels it.
func (s *Scheduler) goRetryKept(ctx context.Context) {
	runs, err := s.keptRuns(ctx)
	if err != nil {
		slog.Warn("scheduler: list kept checkouts", "error", err)
		return
	}
	s.publishRefusedMu.Lock()
	busy := s.publishRetrying
	s.publishRetrying = len(runs) > 0 || busy
	slices.SortStableFunc(runs, func(a, b domain.RunID) int { return cmp.Compare(s.slowChecks[a], s.slowChecks[b]) })
	s.publishRefusedMu.Unlock()
	if busy || len(runs) == 0 {
		return
	}
	s.wg.Go(func() {
		defer func() {
			s.publishRefusedMu.Lock()
			s.publishRetrying = false
			s.publishRefusedMu.Unlock()
		}()
		for _, run := range runs {
			if s.superCtx.Err() != nil {
				return
			}
			if retryErr := s.retryKept(s.superCtx, run); retryErr != nil && !errors.Is(retryErr, errKeptBusy) && !errors.Is(retryErr, store.ErrNotFound) {
				slog.Warn("scheduler: retry a kept checkout", "run", run, "error", retryErr)
			}
		}
	})
}

// keptRuns are the sessions goRetryKept retries, each once.
func (s *Scheduler) keptRuns(ctx context.Context) ([]domain.RunID, error) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, "")
	if err != nil {
		return nil, err
	}
	workspaces, err := s.cfg.Store.ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	var runs []domain.RunID
	seen := make(map[domain.RunID]bool)
	add := func(run domain.RunID) {
		if !seen[run] {
			seen[run] = true
			runs = append(runs, run)
		}
	}
	for _, row := range rows {
		add(row.Run)
	}
	for _, ws := range workspaces {
		listed, listErr := s.cfg.Store.ListRunsByWorkspace(ctx, ws.ID)
		if listErr != nil {
			slog.Warn("scheduler: list a workspace's sessions for their kept checkouts", "workspace", ws.ID, "error", listErr)
			continue
		}
		for _, r := range listed {
			if r.Status.Terminal() && r.Worktree != "" && !elsewhere(r) {
				add(r.ID)
			}
		}
	}
	return runs, nil
}

// hourlyPassKey marks retryKept's context: a publish in it leaves the kept
// checkout rows to the removal that follows in the same pass, so a reader
// never finds a kept checkout gone and then kept anew.
type hourlyPassKey struct{}

// retryKept is goRetryKept's pass over run.
func (s *Scheduler) retryKept(ctx context.Context, run domain.RunID) error {
	r, release, err := s.holdKept(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	// An open session's checkout holds work no end has committed yet: its
	// own end commits, publishes and removes it.
	if elsewhere(r) || !r.Status.Terminal() {
		return nil
	}
	ctx = context.WithValue(ctx, hourlyPassKey{}, true)
	if err = s.retryHeld(ctx, r); err != nil {
		return err
	}
	if r.Worktree == "" || ctx.Err() != nil {
		return ctx.Err()
	}
	return s.removeCheckoutByRule(ctx, r, s.cleanupEvidenceKey(r), s.checkUncarried)
}

// cleanupEvidenceKey is the evidence key of a removal of r's checkouts
// after its end.
func (s *Scheduler) cleanupEvidenceKey(r *domain.Run) string {
	identity := r.LastCommit
	s.mu.Lock()
	if entry := s.runs[r.ID]; entry != nil && entry.evidenceIdentity != "" {
		identity = entry.evidenceIdentity
	}
	s.mu.Unlock()
	return "cleanup:" + string(r.ID) + ":" + cmp.Or(identity, "none")
}

// copyForParent copies, for KeepForParent, what the check of an ending
// attached subsession found on its VM's disks, which nothing reads once the
// VM is gone, while its parent is open to ask for it. It changes nothing
// for the end: without a copy, KeepForParent refuses.
func (s *Scheduler) copyForParent(ctx context.Context, run domain.RunID) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err == nil && r.OutcomeHeld() {
		var parent *domain.Run
		if parent, err = s.cfg.Store.GetRun(ctx, r.ParentRunID); err == nil && !parent.Status.Terminal() {
			copyCtx, cancel := context.WithTimeout(ctx, s.cfg.uncarriedCheck)
			defer cancel()
			err = s.cfg.Git.CopyUncarried(copyCtx, run)
		}
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("scheduler: copy what a subsession's checkout holds for its parent", "run", run, "error", err)
	}
}

// keepRefusalTimeout bounds KeepRefusal, which the message to a parent
// waits for: one that says nothing leaves the answer to the keep.
const keepRefusalTimeout = 15 * time.Second

// maxBranchesNoted bounds the branches a keep names on a timeline.
const maxBranchesNoted = 20

// KeepForParent puts what the kept checkouts of run, an ended subsession,
// hold on workspace branches on its parent's say-so, has the rule every
// removal goes by remove them, and notes both sessions. attached is as for
// DiscardKeptForParent. When it refuses, or the rule still keeps one, the
// checkouts stay.
func (s *Scheduler) KeepForParent(ctx context.Context, run, parent domain.RunID, attached func() error) ([]protocol.ChildKeptBranch, error) {
	r, release, err := s.holdKept(ctx, run)
	if err != nil {
		return nil, keptBusyForParent(run, err)
	}
	defer release()
	if err = attached(); err != nil {
		return nil, err
	}
	refuse := func(format string, args ...any) error {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: boundedError(fmt.Sprintf(format, args...))}
	}
	if !r.Status.Terminal() {
		return nil, refuse("session %s was resumed, and its checkout is its own", run)
	}
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read session %s's unpublished branches: %w", run, err)
	}
	if !slices.ContainsFunc(rows, checkoutKept) {
		return nil, refuse("session %s has no kept checkout", run)
	}
	// A failed publish is tried again below; no branch can hold what a
	// failed commit left.
	if err = s.unsaved(ctx, r, slices.DeleteFunc(rows, func(row domain.PublishRefusal) bool { return row.Outcome != domain.PublishCommitFailed })); err != nil {
		return nil, err
	}
	keepCtx, cancel := context.WithTimeout(ctx, protocol.RunRepublishTimeout)
	defer cancel()
	made, err := s.cfg.Git.KeepWork(keepCtx, run)
	branches := make([]protocol.ChildKeptBranch, len(made))
	var list strings.Builder
	for i, b := range made {
		branches[i] = protocol.ChildKeptBranch{Branch: b.Branch, Commit: b.Commit, Holds: b.Holds, Repository: s.repositoryName(ctx, r, b.Key)}
		if i < maxBranchesNoted {
			list.WriteString("\nbranch " + b.Branch + ": " + b.Holds)
		}
	}
	if more := len(made) - maxBranchesNoted; more > 0 {
		fmt.Fprintf(&list, "\nand %d more under %s%s/", more, gitengine.KeptBranchRoot, run)
	}
	if err != nil {
		return nil, refuse("the checkout of session %s stays, with all it holds: %s", run, gitengine.ReasonText(err))
	}
	// The rule goes over one repository's checkout at a time: none goes
	// unless it would let every one go.
	if err = s.cfg.Git.PublishKept(ctx, run); err == nil {
		err = s.removeCheckoutByRule(ctx, r, s.cleanupEvidenceKey(r), func(context.Context, domain.RunID) error { return nil })
	}
	if err != nil {
		if len(made) > 0 {
			return nil, refuse("the work of session %s is on branches, but its checkout stays: %s%s", run, gitengine.ReasonText(err), list.String())
		}
		return nil, refuse("the checkout of session %s stays: %s", run, gitengine.ReasonText(err))
	}
	s.publishAgentNote(ctx, r.WorkspaceID, run, "", fmt.Sprintf("Put the work in the checkout Cloudfield kept for this session on branches and removed the checkout, as its parent session %s asked.", parent)+list.String())
	s.publishAgentNote(ctx, r.WorkspaceID, parent, "", fmt.Sprintf("This session put the work in the checkout Cloudfield kept for its subsession %s on branches and removed the checkout.", run)+list.String())
	return branches, nil
}

// repositoryName names the repository of r whose checkout key is, "" for a
// session of one.
func (s *Scheduler) repositoryName(ctx context.Context, r *domain.Run, key domain.RunID) string {
	if len(r.Extras) == 0 {
		return ""
	}
	if i := slices.IndexFunc(r.Extras, func(x domain.RunRepo) bool { return x.Key == key }); i >= 0 {
		return r.Extras[i].Name
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		slog.Warn("scheduler: read the name of a session's repository", "run", r.ID, "error", err)
		return ""
	}
	return ws.Name
}

// KeepRefusal is why KeepForParent would refuse run, as far as a look of
// keepRefusalTimeout at its checkouts says, or "".
func (s *Scheduler) KeepRefusal(ctx context.Context, run domain.RunID) string {
	ctx, cancel := context.WithTimeout(ctx, keepRefusalTimeout)
	defer cancel()
	if err := s.cfg.Git.KeepRefusal(ctx, run); err != nil {
		return boundedError(gitengine.ReasonText(err))
	}
	return ""
}

// DiscardKept deletes, whatever they hold, the checkouts Cloudfield keeps
// for run's unpublished branches, for a session with no sandbox and none
// starting or ending, and notes on the session what was in them that its
// branches lack. Its branches and history stay. An open session qualifies
// only while no sandbox has started since its resume: once one has, its
// checkout may hold work no end has committed.
func (s *Scheduler) DiscardKept(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	_, err := s.discardKept(ctx, run, actor, "", func() error { return nil })
	return err
}

// DiscardKeptForParent is DiscardKept for an ended subsession on its
// parent's say-so, noted on both sessions, and returns what was in each
// checkout. attached is asked while the session is held, and its error
// refuses it.
func (s *Scheduler) DiscardKeptForParent(ctx context.Context, run, parent domain.RunID, attached func() error) ([]protocol.ChildKept, error) {
	held, err := s.discardKept(ctx, run, "", parent, attached)
	return held, keptBusyForParent(run, err)
}

// unsaved refuses to settle r's checkouts for its parent while rows name
// work of another outcome than checkout-kept, which the parent was not told
// of.
func (s *Scheduler) unsaved(ctx context.Context, r *domain.Run, rows []domain.PublishRefusal) error {
	var named []string
	for _, row := range rows {
		if checkoutKept(row) {
			continue
		}
		name := "branch " + row.Branch + " (" + string(row.Outcome) + ")"
		if repo := s.repositoryName(ctx, r, row.Key); repo != "" {
			name = fmt.Sprintf("repository %q, ", repo) + name
		}
		named = append(named, name)
	}
	if len(named) == 0 {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
		"session %s also has work that was never saved, so nothing is removed: %s. A person can settle it on the session's page", r.ID, strings.Join(named, "; "))}
}

func checkoutKept(row domain.PublishRefusal) bool { return row.Outcome == domain.PublishCheckoutKept }

// keptBusyForParent words errKeptBusy for the parent of run, which can only
// try again.
func keptBusyForParent(run domain.RunID, err error) error {
	if !errors.Is(err, errKeptBusy) {
		return err
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is still ending or is being resumed; try again in a few seconds", run)}
}

// discardKept is DiscardKept for actor or, when set, for the session by,
// run's parent.
func (s *Scheduler) discardKept(ctx context.Context, run domain.RunID, actor domain.MemberID, by domain.RunID, allowed func() error) ([]protocol.ChildKept, error) {
	r, release, err := s.holdKept(ctx, run)
	if err != nil {
		return nil, err
	}
	defer release()
	if err = allowed(); err != nil {
		return nil, err
	}
	if by != "" && !r.Status.Terminal() {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s was resumed, and its checkout is its own", run)}
	}
	if !r.Status.Terminal() {
		s.mu.Lock()
		entry := s.runs[run]
		ran := entry == nil || entry.endedBefore == nil
		s.mu.Unlock()
		if ran {
			return nil, fmt.Errorf("%w: session %s has run since its resume, so its checkout may hold work no end has saved: close the session, whose end commits and publishes that work, then discard what it keeps", ErrInvalidTransition, run)
		}
	}
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read session %s's unpublished branches: %w", run, err)
	}
	if len(rows) == 0 {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s has no kept checkout to discard", run)}
	}
	// The parent was told of a kept checkout alone, not of a commit or a
	// publish that failed, which the server tries again.
	if by != "" && !slices.ContainsFunc(rows, checkoutKept) {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s has no kept checkout", run)}
	}
	if by != "" {
		if err = s.unsaved(ctx, r, rows); err != nil {
			return nil, err
		}
	}
	// Discard removes every checkout, even one without a refusal row.
	// Commit the selection change first so a restart between removals
	// cannot restore an earlier disk. The images stay available for export.
	selected, err := s.selectedParks(ctx, run)
	if err != nil {
		return nil, err
	}
	if len(selected) != 0 {
		if s.parks == nil {
			return nil, errRecoveryOff
		}
		if err = s.parks.UnselectParks(ctx, run, slices.Collect(maps.Keys(selected))); err != nil {
			return nil, err
		}
	}
	if err = s.cfg.Git.DiscardRunCheckout(ctx, run); err != nil {
		return nil, fmt.Errorf("scheduler: discard session %s's kept checkout: %w", run, err)
	}
	held := make([]protocol.ChildKept, 0, len(rows))
	var lost strings.Builder
	s.publishRefusedMu.Lock()
	delete(s.publishRefused, run)
	for _, row := range rows {
		if deleteErr := s.cfg.Store.DeletePublishRefusal(ctx, row.Run, row.Key); deleteErr != nil {
			err = errors.Join(err, fmt.Errorf("scheduler: drop session %s's row for branch %s: %w", run, row.Branch, deleteErr))
		}
		reason := row.Failure
		if reason == "" {
			reason = "commit " + row.Head + ", which the branch does not hold"
		}
		held = append(held, protocol.ChildKept{Branch: row.Branch, Reason: reason})
		lost.WriteString("\nbranch " + row.Branch + ": " + reason)
	}
	s.publishRefusedMu.Unlock()
	const gone = " What it held that the branches lack is gone:"
	if by == "" {
		s.publishAgentNote(ctx, r.WorkspaceID, run, actor, "Discarded the checkout Cloudfield kept for this session."+gone+lost.String())
	} else {
		s.publishAgentNote(ctx, r.WorkspaceID, run, "", fmt.Sprintf("Discarded the checkout Cloudfield kept for this session, as its parent session %s asked.", by)+gone+lost.String())
		s.publishAgentNote(ctx, r.WorkspaceID, by, "", fmt.Sprintf("This session discarded the checkout Cloudfield kept for its subsession %s.", run)+gone+lost.String())
	}
	return held, errors.Join(err, s.clearWorktree(ctx, r))
}
