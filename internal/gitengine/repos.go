package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// Extra repositories are checkouts keyed by domain.RepoKey; the exported per-run
// operations act on the run's own checkout and then each extra one.

// extraKeys lists the run's extra checkouts. With history it also lists those
// whose checkout is gone but whose snapshot store is retained.
func (e *Engine) extraKeys(run domain.RunID, history bool) ([]domain.RunID, error) {
	entries, err := os.ReadDir(e.cfg.CheckoutsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: list extra repositories of session %s: %w", run, err)
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(string(run)) + `-r([0-9]+)(` + regexp.QuoteMeta(snapshotStoreSuffix) + `)?$`)
	positions := make(map[int]domain.RunID)
	for _, entry := range entries {
		m := pattern.FindStringSubmatch(entry.Name())
		if m == nil || !entry.IsDir() || m[2] != "" && !history {
			continue
		}
		position, _ := strconv.Atoi(m[1])
		positions[position] = domain.RepoKey(run, position)
	}
	order := make([]int, 0, len(positions))
	for position := range positions {
		order = append(order, position)
	}
	slices.Sort(order)
	keys := make([]domain.RunID, len(order))
	for i, position := range order {
		keys[i] = positions[position]
	}
	return keys, nil
}

func (e *Engine) eachExtra(run domain.RunID, history bool, fn func(domain.RunID) error) error {
	keys, err := e.extraKeys(run, history)
	if err != nil {
		return err
	}
	var errs []error
	for _, key := range keys {
		if err := fn(key); err != nil {
			errs = append(errs, fmt.Errorf("extra repository %s: %w", key, err))
		}
	}
	return errors.Join(errs...)
}

// ForgetFinalTrees stops taking the last commit of run and of its extra
// repositories for what their VM checkouts hold: the session runs on, so a
// capture of a stopped VM boots it instead.
func (e *Engine) ForgetFinalTrees(run domain.RunID) error {
	return errors.Join(e.forgetFinalTree(run), e.eachExtra(run, false, e.forgetFinalTree))
}

func (e *Engine) StartDiffWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID) error {
	// Nothing normally: a setup's end returned them. Their record goes below.
	back := func(key domain.RunID) error {
		_, err := e.ReturnIgnored(ctx, key)
		return err
	}
	if err := errors.Join(back(run), e.eachExtra(run, false, back)); err != nil {
		return err
	}
	// The session runs again, even when a watch below fails to start.
	if err := errors.Join(e.ForgetFinalTrees(run), e.forgetReopen(run), e.eachExtra(run, false, e.forgetReopen),
		e.forgetKeptMarks(run), e.eachExtra(run, false, e.forgetKeptMarks),
		e.forgetReturned(run), e.eachExtra(run, false, e.forgetReturned)); err != nil {
		return err
	}
	if err := e.startDiffWatch(ctx, workspace, run, false); err != nil {
		return err
	}
	return e.eachExtra(run, false, func(key domain.RunID) error { return e.startDiffWatch(ctx, workspace, key, false) })
}

func (e *Engine) LastFileChange(run domain.RunID) (time.Time, bool) {
	newest, found := e.lastFileChange(run)
	e.mu.Lock()
	var extras []domain.RunID
	for key := range e.watches {
		if parent, extra := domain.ParentRun(key); extra && parent == run {
			extras = append(extras, key)
		}
	}
	e.mu.Unlock()
	for _, key := range extras {
		if t, ok := e.lastFileChange(key); ok && t.After(newest) {
			newest, found = t, true
		}
	}
	return newest, found
}

// snapshotNowTimeout bounds SnapshotNow. A snapshot takes well under a
// second, but the watch may be busy with one that runs for up to
// snapshotTimeout.
const snapshotNowTimeout = 2 * time.Second

// SnapshotNow publishes the changes run's watch has seen in its main
// checkout before it returns, waiting at most snapshotNowTimeout or until ctx
// ends.
func (e *Engine) SnapshotNow(ctx context.Context, run domain.RunID) {
	ctx, cancel := context.WithTimeout(ctx, snapshotNowTimeout)
	defer cancel()
	e.mu.Lock()
	w := e.watches[run]
	e.mu.Unlock()
	if w != nil {
		w.snapshotNow(ctx)
	}
}

func (w *diffWatch) snapshotNow(ctx context.Context) {
	reply := make(chan struct{})
	select {
	case w.now <- reply:
	case <-w.finished:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-reply:
	case <-ctx.Done():
	}
}

// StopDiffWatch takes one last snapshot per checkout, so the final run.diff and
// published tree include changes still waiting on the quiet-period timer.
func (e *Engine) StopDiffWatch(run domain.RunID) {
	e.stopDiffWatch(run, true)
	e.mu.Lock()
	var extras []domain.RunID
	for key := range e.watches {
		if parent, extra := domain.ParentRun(key); extra && parent == run {
			extras = append(extras, key)
		}
	}
	e.mu.Unlock()
	for _, key := range extras {
		e.stopDiffWatch(key, true)
	}
}

// CommitAll commits the extra repositories even when the main one's commit
// fails, such as a VM's at its workspace's bound, and when the main checkout
// is missing reports ErrCheckoutNotFound unless an extra failed. Each
// repository's failure is a FinalFailure.
func (e *Engine) CommitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (string, error) {
	commit, err := e.commitAll(ctx, run, message, author, signingKey)
	err = e.finalFailure(ctx, run, domain.PublishCommitFailed, err)
	extraErr := e.eachExtra(run, false, func(key domain.RunID) error {
		_, keyErr := e.commitAll(ctx, key, message, author, signingKey)
		return e.finalFailure(ctx, key, domain.PublishCommitFailed, keyErr)
	})
	if err != nil && !errors.Is(err, ErrCheckoutNotFound) {
		return "", errors.Join(err, extraErr)
	}
	if extraErr != nil {
		return commit, extraErr
	}
	return commit, err
}

// PublishRunBranch publishes the extra repositories even when the main
// one's publish is refused at its workspace's bound; any other failure of
// the main one stops it, as before the bound. It handles a missing main
// checkout as CommitAll does. Each repository's failure other than a
// refusal is a FinalFailure.
func (e *Engine) PublishRunBranch(ctx context.Context, run domain.RunID) (string, error) {
	// Changes the watch has seen publish before this git.branch, as they do
	// before one the watch publishes.
	e.SnapshotNow(ctx, run)
	commit, err := e.publishRunBranch(ctx, run, "")
	if err != nil && !errors.Is(err, ErrCheckoutNotFound) && !errors.Is(err, errPackTooLarge) {
		return "", e.finalFailure(ctx, run, domain.PublishFailed, err)
	}
	extraErr := e.eachExtra(run, false, func(key domain.RunID) error {
		_, keyErr := e.publishRunBranch(ctx, key, "")
		return e.finalFailure(ctx, key, domain.PublishFailed, keyErr)
	})
	if err != nil && !errors.Is(err, ErrCheckoutNotFound) {
		return "", errors.Join(err, extraErr)
	}
	if extraErr != nil {
		return commit, extraErr
	}
	return commit, err
}

// PublishKept publishes what the kept checkouts of run, and of its extra
// repositories, hold that their branches lack, as checkout cleanup does: a
// branch moves only from the tip checked, never over one a member moved
// elsewhere or deleted. It fails, saying why, while a checkout holds
// commits it cannot publish, and does nothing for a checkout that is gone.
// A running VM's HEAD, such as the one its final commit made, may not be
// staged on the server yet, so it is published first, as before the bound.
func (e *Engine) PublishKept(ctx context.Context, run domain.RunID) error {
	one := func(key domain.RunID) error {
		if e.IsVMCheckout(key) {
			if _, err := e.publishRunBranch(ctx, key, ""); err != nil && !errors.Is(err, ErrCheckoutNotFound) && !errors.Is(err, guest.ErrVMNotRunning) {
				return err
			}
		}
		return e.PublishKeptBranch(ctx, key)
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
}

// PublishKeptBranch publishes the kept checkout of run alone, not of its
// extra repositories, as checkout cleanup does.
func (e *Engine) PublishKeptBranch(ctx context.Context, run domain.RunID) error {
	checkout, err := e.checkoutPath(run)
	if err != nil {
		return err
	}
	return e.keepUnpublished(ctx, run, checkout)
}

func (e *Engine) RemoveRunCheckout(ctx context.Context, run domain.RunID) error {
	return e.removeCheckouts(ctx, run, true)
}

// DiscardRunCheckout removes the checkout of run and of each of its extra
// repositories whatever they hold, and forgets why cleanup kept each.
func (e *Engine) DiscardRunCheckout(ctx context.Context, run domain.RunID) error {
	return e.removeCheckouts(ctx, run, false)
}

func (e *Engine) removeCheckouts(ctx context.Context, run domain.RunID, keep bool) error {
	one := func(key domain.RunID) error {
		if err := e.removeRunCheckout(ctx, key, keep); err != nil || keep {
			return err
		}
		store, err := e.snapshotStorePath(key)
		if err != nil {
			return err
		}
		if err = os.RemoveAll(filepath.Join(store, ignoredAsideDir)); err != nil {
			return fmt.Errorf("gitengine: discard the ignored files session %s kept: %w", key, err)
		}
		return e.forgetKeptMarks(key)
	}
	return errors.Join(one(run), e.eachExtra(run, true, func(key domain.RunID) error {
		checkout, err := e.checkoutPath(key)
		if err != nil {
			return err
		}
		store, err := e.snapshotStorePath(key)
		if err != nil {
			return err
		}
		// An extra whose checkout went before its reader did is finished
		// here; one with only its history left is not touched.
		if _, err = os.Lstat(checkout); errors.Is(err, os.ErrNotExist) {
			if _, err = os.Lstat(filepath.Join(store, checkoutReaderDir)); errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
		return one(key)
	}))
}

func (e *Engine) RemoveRunHistory(ctx context.Context, run domain.RunID) error {
	return errors.Join(e.removeRunHistory(ctx, run), e.eachExtra(run, true, func(key domain.RunID) error {
		return e.removeRunHistory(ctx, key)
	}))
}

// FetchRunBranch copies branch of workspace ws into run into's checkout as
// ref, and returns the commit. The branch outlives the run that made it.
// It waits, within ctx, for the check of the checkout's objects.
func (e *Engine) FetchRunBranch(ctx context.Context, ws domain.WorkspaceID, branch string, into domain.RunID, ref string) (string, error) {
	dst, err := e.readRunMeta(into)
	if err != nil {
		return "", err
	}
	if dst.Workspace != ws {
		return "", fmt.Errorf("gitengine: session %s is not in workspace %s", into, ws)
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", err
	}
	commit, err := e.git(ctx, repo, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	return e.fetchCommit(ctx, repo, repo, commit, branch, into, dst, ref)
}

// fetchCommit copies commit, which errors name branch, from source into
// run into's checkout as ref. source is repo, into's workspace repository,
// or a repository that borrows it.
func (e *Engine) fetchCommit(ctx context.Context, repo, source, commit, branch string, into domain.RunID, dst runMeta, ref string) (string, error) {
	if dst.VM {
		return e.vmFetchCommit(ctx, repo, source, commit, branch, into, dst, ref)
	}
	checkout, err := e.existingCheckoutPath(into)
	if err != nil {
		return "", err
	}
	if !validCheckoutRef(ref) {
		return "", fmt.Errorf("gitengine: invalid ref %q for session %s", ref, into)
	}
	if _, err = e.git(ctx, "", "check-ref-format", ref); err != nil {
		return "", fmt.Errorf("gitengine: invalid ref %q for session %s: %w", ref, into, err)
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return "", err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	old, err := resolveRefIn(gitDir, ref)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	if commit == old {
		return commit, nil
	}
	scratch, err := e.scratchBeside(into, "fetch")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	reader := filepath.Join(scratch, "reader")
	if err = e.ensureScratchGitDir(ctx, reader, checkout); err != nil {
		return "", err
	}
	if err = e.untilChecked(ctx, into, func() error {
		_, readerErr := e.scratchObjects(ctx, reader, checkout, into)
		return readerErr
	}); err != nil {
		return "", err
	}
	shallow, err := checkoutShallow(gitDir)
	if err != nil {
		return "", err
	}
	// The pack leaves out what the checkout already holds: its fork point,
	// the ref's current commit and the published tip, each when both the
	// workspace repository and the checkout have it. A shallow checkout
	// lacks history behind those, so it gets the whole history instead.
	var haves, candidates []string
	if shallow == nil {
		candidates = []string{dst.Base, old}
		if tip, tipErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+dst.Branch); tipErr == nil {
			candidates = append(candidates, tip)
		}
	}
	for _, have := range candidates {
		if !validObjectID(have) {
			continue
		}
		if _, inRepo := e.git(ctx, source, "cat-file", "-e", have+"^{commit}"); inRepo != nil {
			continue
		}
		if _, held := e.git(ctx, reader, "cat-file", "-e", have+"^{commit}"); held == nil {
			haves = append(haves, have)
		}
	}
	release, err := e.installPack(ctx, objects, filepath.Join(scratch, "pack"), source, []string{commit}, haves)
	if err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	defer release()
	check := filepath.Join(scratch, "check")
	if err = e.ensureScratchGitDir(ctx, check, checkout); err != nil {
		return "", err
	}
	// The check reads what the checkout holds now, and the ref goes in only
	// while .git and its objects are still the ones the pack went into.
	same := func() error { return e.sameCheckoutDirs(checkout, gitDir, objects) }
	if err = same(); err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	if err = e.untilChecked(ctx, into, func() error {
		_, readerErr := e.scratchObjects(ctx, check, checkout, into)
		return readerErr
	}); err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	if _, err = e.git(ctx, check, "cat-file", "-e", commit+"^{tree}"); err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: the checkout cannot read %s after the fetch: %w", branch, into, commit, err)
	}
	if err = writeCheckoutRef(gitDir, ref, commit, old, same); err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	return commit, nil
}
