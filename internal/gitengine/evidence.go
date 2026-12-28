package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

const (
	evidenceRefRoot = "refs/cloudfield/evidence/"

	// evidencePrunePending marks a workspace repository whose removed
	// evidence refs still await a gc. It is a file so it survives restarts.
	evidencePrunePending = "cloudfield-evidence-prune"
	// evidencePruneKeep holds, while the gc runs, a second name of each
	// loose object file that has more than one link, so the prune keeps
	// those of the objects it keeps as the startup compaction does (#1811).
	evidencePruneKeep    = "cloudfield-evidence-prune-keep"
	evidencePruneDelay   = 30 * time.Second
	evidencePruneTimeout = 5 * time.Minute
	// evidencePushWait bounds the gc's wait for pushes in flight, so a push
	// held open cannot postpone it past one attempt, and leaves it the rest
	// of evidencePruneTimeout to run.
	evidencePushWait = evidencePruneTimeout / 2

	// Evidence diff statistics are metadata, not patch content. Keep both the
	// subprocess output and the parsed facts bounded before either can grow a
	// packet-sized allocation.
	evidenceDiffBytesLimit      = 1 << 20
	evidenceDiffItemsLimit      = 512
	evidenceDiffPathBytesLimit  = 4 << 10
	evidenceDiffPathsBytesLimit = 1 << 20
)

var (
	// ErrEvidenceNotFound reports an evidence packet that has no retained ref.
	ErrEvidenceNotFound = errors.New("gitengine: evidence not found")
	// ErrInvalidEvidenceID reports a packet identifier that cannot be used as a
	// server-owned ref component.
	ErrInvalidEvidenceID = errors.New("gitengine: invalid evidence id")
)

// EvidenceRevision is the immutable repository state retained for one packet.
// The commit's first parent is BaseCommit and its tree is Tree. ChangedFiles
// is computed from those two objects, rather than from the live checkout.
// RetainedRefCreated is true only when this call created the workspace ref;
// callers must not remove a ref returned by another attempt.
type EvidenceRevision struct {
	WorkspaceID           domain.WorkspaceID    `json:"workspace_id"`
	BaseCommit            string                `json:"base_commit"`
	Commit                string                `json:"commit"`
	Tree                  string                `json:"tree"`
	ChangedFiles          []events.FileDiffStat `json:"changed_files"`
	ChangedFilesTruncated bool                  `json:"changed_files_truncated,omitempty"`
	RetainedRefCreated    bool                  `json:"retained_ref_created,omitempty"`
}

// CaptureEvidence freezes run's current checkout into packetID's private,
// workspace-scoped evidence ref. The snapshot tree is first written to the
// run's existing sidecar object store, then a commit that points at that tree
// is copied into the workspace repository with every tree and blob it names
// that the repository lacks (a VM session's commit is fetched whole), so removing the checkout and sidecar cannot
// remove the evidence.
//
// packetID is the idempotency key: a second capture for an existing packet
// returns the already-retained revision without changing it.
func (e *Engine) CaptureEvidence(ctx context.Context, run domain.RunID, packetID string) (EvidenceRevision, error) {
	return e.captureEvidence(ctx, run, packetID, "")
}

// CaptureReleaseEvidence retains a saved VM's release tree even when the
// branch moved and the release commit is only in the session's archive.
func (e *Engine) CaptureReleaseEvidence(ctx context.Context, run domain.RunID, packetID, commit string) (EvidenceRevision, error) {
	if !validObjectID(commit) {
		return EvidenceRevision{}, ErrInvalidObjectID
	}
	return e.captureEvidence(ctx, run, packetID, commit)
}

func (e *Engine) captureEvidence(ctx context.Context, run domain.RunID, packetID, release string) (EvidenceRevision, error) {
	if err := ctx.Err(); err != nil {
		return EvidenceRevision{}, err
	}
	if err := validateID(string(run)); err != nil {
		return EvidenceRevision{}, fmt.Errorf("gitengine: session id %q: %w", run, err)
	}
	if err := validateID(packetID); err != nil {
		return EvidenceRevision{}, fmt.Errorf("%w: packet id %q: %v", ErrInvalidEvidenceID, packetID, err)
	}

	checkout, err := e.existingCheckoutPath(run)
	if err != nil {
		return EvidenceRevision{}, err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return EvidenceRevision{}, err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return EvidenceRevision{}, err
	}
	ref := evidenceRef(packetID)
	if commit, found, refErr := e.evidenceRefCommit(ctx, repo, ref); refErr != nil {
		return EvidenceRevision{}, refErr
	} else if found {
		return e.readEvidenceRevision(ctx, repo, meta.Workspace, commit)
	}

	if !validObjectID(meta.Base) {
		return EvidenceRevision{}, fmt.Errorf("gitengine: session %s has invalid base commit", run)
	}
	base, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", meta.Base+"^{commit}")
	if err != nil || base != meta.Base {
		if err == nil {
			err = errors.New("resolved object differs")
		}
		return EvidenceRevision{}, fmt.Errorf("gitengine: evidence base for session %s is unavailable: %w", run, err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return EvidenceRevision{}, err
	}
	var tree string
	if release != "" {
		carry, archive, _, readErr := e.latestCarry(ctx, run, repo)
		if readErr != nil {
			return EvidenceRevision{}, readErr
		}
		if !meta.VM || carry.Capture == nil || carry.Head.ID != release || carry.Base != meta.Base {
			return EvidenceRevision{}, ErrCaptureStale
		}
		store, checkout = archive, ""
		if tree, err = e.git(ctx, archive, "rev-parse", "--verify", release+"^{tree}"); err != nil {
			return EvidenceRevision{}, err
		}
		held, heldErr := e.heldBy(meta)
		if heldErr != nil {
			return EvidenceRevision{}, heldErr
		}
		if err = e.checkTreeBounds(ctx, store, nil, held, tree, MaxEvidenceInputBytes, ErrEvidenceStorageLimit); err != nil {
			return EvidenceRevision{}, err
		}
	} else if meta.VM {
		// These calls reach into the guest and acquire the per-run snapshot
		// lock, so they hold no engine-wide mutex (set below) and no caller
		// lock: a stalled VM then blocks only this run's evidence, not every
		// workspace's evidence, Files and mirror work. The objects land in the
		// run's store, which the fetch below copies into the retained
		// evidence repository.
		if _, err = e.vmStore(ctx, run, meta); err != nil {
			return EvidenceRevision{}, err
		}
		if tree, err = e.vmEvidenceTree(ctx, run, meta, store); err != nil {
			return EvidenceRevision{}, fmt.Errorf("gitengine: capture evidence tree for session %s: %w", run, err)
		}
		checkout = ""
	} else {
		// Staging reads the whole checkout, so it holds only this run's
		// snapshot lock, which every writer of the checkout's files and
		// every remover of the checkout or its store also takes.
		lock := e.snapshotLock(run)
		lock.Lock()
		tree, _, _, err = e.stageSnapshotTreeLocked(ctx, run, checkout, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
		lock.Unlock()
		if err != nil {
			return EvidenceRevision{}, fmt.Errorf("gitengine: capture evidence tree for session %s: %w", run, err)
		}
	}

	e.fileWriteMu.Lock()
	defer e.fileWriteMu.Unlock()
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	ctx = underEngineLocks(ctx)
	if err = ctx.Err(); err != nil {
		return EvidenceRevision{}, err
	}
	// A capture that raced ahead while we staged, in this or another process,
	// already retained the packet.
	if commit, found, refErr := e.evidenceRefCommit(ctx, repo, ref); refErr != nil {
		return EvidenceRevision{}, refErr
	} else if found {
		return e.readEvidenceRevision(ctx, repo, meta.Workspace, commit)
	}

	if checkout != "" {
		// The checkout may have been removed since it was staged; its store
		// then holds the tree on its own.
		if _, statErr := os.Stat(checkout); statErr != nil {
			checkout = ""
		}
	}
	staging, err := os.MkdirTemp("", "cloudfield-evidence-")
	if err != nil {
		return EvidenceRevision{}, fmt.Errorf("gitengine: stage evidence: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if _, initErr := e.git(ctx, "", "init", "--bare", "--quiet", staging); initErr != nil {
		return EvidenceRevision{}, fmt.Errorf("gitengine: stage evidence: %w", initErr)
	}
	// The staging repo reads base from the workspace repository directly, so
	// it survives a concurrent checkout removal detaching the run's store.
	if alternatesErr := writeEvidenceAlternates(staging, store, repo); alternatesErr != nil {
		return EvidenceRevision{}, alternatesErr
	}
	commit, err := e.commitEvidence(ctx, staging, tree, base, run, packetID)
	if err != nil {
		return EvidenceRevision{}, err
	}
	if err = ctx.Err(); err != nil {
		return EvidenceRevision{}, err
	}
	if meta.VM {
		err = e.retainVMEvidence(ctx, staging, repo, commit, ref)
	} else {
		var held heldContent
		if held, err = e.heldRepo(run); err == nil {
			err = e.retainNewObjects(ctx, run, store, checkout, staging, held, commit, base, ref)
		}
	}
	if err != nil {
		// A concurrent server process may have won the same idempotency key.
		if existing, found, refErr := e.evidenceRefCommit(ctx, repo, ref); refErr == nil && found {
			return e.readEvidenceRevision(ctx, repo, meta.Workspace, existing)
		}
		return EvidenceRevision{}, fmt.Errorf("gitengine: retain evidence: %w", err)
	}
	revision, readErr := e.readEvidenceRevision(ctx, repo, meta.Workspace, commit)
	revision.RetainedRefCreated = true
	return revision, readErr
}

// RenderEvidence renders the retained revision's patch without opening or
// reconstructing its run checkout. commit must be the object directly named
// by a private evidence ref in workspaceID.
func (e *Engine) RenderEvidence(ctx context.Context, workspaceID domain.WorkspaceID, commit string, maxBytes int) (Patch, error) {
	if err := ctx.Err(); err != nil {
		return Patch{}, err
	}
	if !validObjectID(commit) {
		return Patch{}, fmt.Errorf("%w: %q", ErrInvalidObjectID, commit)
	}
	repo, err := e.existingRepoPath(workspaceID)
	if err != nil {
		return Patch{}, err
	}
	refs, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname)", evidenceRefRoot+"*")
	if err != nil {
		return Patch{}, err
	}
	retained := false
	for refCommit := range strings.SplitSeq(refs, "\n") {
		if strings.TrimSpace(refCommit) == commit {
			retained = true
			break
		}
	}
	if !retained {
		return Patch{}, fmt.Errorf("%w: %s", ErrEvidenceNotFound, commit)
	}
	revision, err := e.readEvidenceRevision(ctx, repo, workspaceID, commit)
	if err != nil {
		return Patch{}, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultPatchBytes
	}
	text, truncated, err := e.gitBareBounded(ctx, repo, maxBytes,
		"diff", "--no-color", "--no-renames", revision.BaseCommit, revision.Commit, "--")
	if err != nil {
		return Patch{}, err
	}
	return Patch{Base: revision.BaseCommit, Text: trimToLastLine(text, truncated), Truncated: truncated}, nil
}

// RemoveEvidence deletes only packetID's exact private evidence ref and
// schedules the workspace's object prune. Missing refs are intentionally
// harmless so retention GC can retry safely.
func (e *Engine) RemoveEvidence(ctx context.Context, workspaceID domain.WorkspaceID, packetID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateID(packetID); err != nil {
		return fmt.Errorf("%w: packet id %q: %v", ErrInvalidEvidenceID, packetID, err)
	}
	repo, err := e.existingRepoPath(workspaceID)
	if err != nil {
		return err
	}
	e.fileWriteMu.Lock()
	defer e.fileWriteMu.Unlock()
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Marked before the ref goes, so a crash in between still leaves the
	// prune pending.
	if err := os.WriteFile(filepath.Join(repo, evidencePrunePending), nil, 0o600); err != nil {
		return fmt.Errorf("gitengine: mark evidence prune pending: %w", err)
	}
	// update-ref -d succeeds on a missing ref, so any failure, such as a
	// stale packed-refs.lock, means the ref is still there.
	if _, err := e.git(ctx, repo, "update-ref", "-d", evidenceRef(packetID)); err != nil {
		return fmt.Errorf("gitengine: remove evidence: %w", err)
	}
	e.mu.Lock()
	e.scheduleEvidencePruneLocked(workspaceID)
	e.mu.Unlock()
	return nil
}

// evidencePrune is one workspace's debounced object prune. A removal while
// the gc runs sets again, which schedules one more gc after it.
type evidencePrune struct {
	timer   *time.Timer
	running bool
	again   bool
}

// RetryEvidencePrunes schedules pending prunes and collects expired source
// pins, including after a restart.
func (e *Engine) RetryEvidencePrunes() error {
	entries, err := os.ReadDir(e.cfg.ReposDir)
	if err != nil {
		return fmt.Errorf("gitengine: list workspace repositories: %w", err)
	}
	var pending []domain.WorkspaceID
	now := time.Now()
	for _, entry := range entries {
		ws, ok := strings.CutSuffix(entry.Name(), ".git")
		if !ok || validateID(ws) != nil {
			continue
		}
		repo := filepath.Join(e.cfg.ReposDir, entry.Name())
		_, statErr := os.Stat(filepath.Join(repo, evidencePrunePending))
		if statErr == nil {
			pending = append(pending, domain.WorkspaceID(ws))
			continue
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("gitengine: inspect pending evidence prune: %w", statErr)
		}
		if due, dueErr := sourcePinsDue(repo, now); dueErr != nil {
			return dueErr
		} else if due {
			pending = append(pending, domain.WorkspaceID(ws))
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ws := range pending {
		e.scheduleEvidencePruneLocked(ws)
	}
	return nil
}

// scheduleEvidencePruneLocked restarts ws's debounce, so a burst of removals
// costs one gc. The caller holds e.mu.
func (e *Engine) scheduleEvidencePruneLocked(ws domain.WorkspaceID) {
	if e.closed {
		return
	}
	p := e.evidencePrunes[ws]
	switch {
	case p == nil:
		p = &evidencePrune{}
		p.timer = time.AfterFunc(e.evidencePruneDelay, func() { e.runEvidencePrune(ws, p) })
		e.evidencePrunes[ws] = p
	case p.running:
		p.again = true
	// Stop fails only once the timer fired. That callback is waiting for
	// e.mu and its gc starts after this request's ref removal, so it covers
	// this request too.
	case p.timer.Stop():
		p.timer.Reset(e.evidencePruneDelay)
	}
}

func (e *Engine) runEvidencePrune(ws domain.WorkspaceID, p *evidencePrune) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	p.running, p.again = true, false
	e.prunesRunning.Add(1)
	e.mu.Unlock()
	defer e.prunesRunning.Done()

	ctx, cancel := context.WithTimeout(e.pruneCtx, evidencePruneTimeout)
	err := e.pruneEvidence(ctx, ws)
	cancel()
	if err != nil && !errors.Is(err, ErrRepoNotFound) && e.pruneCtx.Err() == nil {
		slog.Warn("gitengine: evidence prune failed; the next evidence retention sweep retries it", "workspace", string(ws), "error", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	p.running = false
	if p.again && !e.closed {
		p.timer.Reset(e.evidencePruneDelay)
		return
	}
	delete(e.evidencePrunes, ws)
}

// pruneEvidence reclaims removed evidence with git gc. Git's reachability
// walk preserves every live branch and object reachable from a checkout.
// It holds RemoveEvidence's locks, so clearing the pending marker cannot
// drop a removal made while the gc ran.
func (e *Engine) pruneEvidence(ctx context.Context, ws domain.WorkspaceID) error {
	// The prune never waits for the workspace's clones while it holds an
	// engine-wide lock, nor for an engine-wide lock while it holds back the
	// workspace's launches. It waits for each kind holding nothing, only
	// tries the other, and goes round again until one try succeeds: a
	// stream of launches leaves the engine locks to try, and a busy engine
	// lock leaves the moments the workspace has no clone running.
	// Once it holds them all, it waits for the pushes in flight holding
	// nothing, up to evidencePushWait, then runs anyway; a push takes none
	// of these locks, and waits only for a running gc (startGC).
	lock := e.repoLock(ws)
	pushWait := time.NewTimer(e.evidencePushWait)
	defer pushWait.Stop()
	overdue := false
	var end func()
	for {
		for {
			lock.Lock()
			if e.fileWriteMu.TryLock() {
				if e.repoMaintenanceMu.TryLock() {
					break
				}
				e.fileWriteMu.Unlock()
			}
			lock.Unlock()
			e.fileWriteMu.Lock()
			e.repoMaintenanceMu.Lock()
			if lock.TryLock() {
				break
			}
			e.repoMaintenanceMu.Unlock()
			e.fileWriteMu.Unlock()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
		}
		var pushed <-chan struct{}
		if pushed, end = e.startGC(ws, overdue); end != nil {
			break
		}
		e.repoMaintenanceMu.Unlock()
		e.fileWriteMu.Unlock()
		lock.Unlock()
		select {
		case <-pushed:
		case <-pushWait.C:
			overdue = true
		case <-ctx.Done():
			return fmt.Errorf("gitengine: wait for the pushes into %s: %w", ws, ctx.Err())
		}
	}
	defer end()
	defer e.fileWriteMu.Unlock()
	defer e.repoMaintenanceMu.Unlock()
	defer lock.Unlock()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	release, err := e.fenceRepo(ctx, repo)
	if err != nil {
		return err
	}
	defer release()
	if err = e.pinRecordedTreesOnce(ctx, repo); err != nil {
		return err
	}
	if err = e.expireSourcePins(ctx, repo, time.Now()); err != nil {
		return err
	}
	keep := filepath.Join(repo, evidencePruneKeep)
	if err = holdLinkedLoose(repo, keep); err != nil {
		return errors.Join(err, e.restoreLinkedLoose(ctx, repo, keep))
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*", "gc", "--prune=now", "--quiet")
	cmd.Env = e.gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// gc's repack, pack-objects and prune children outlive a killed gc and
	// would keep rewriting the repository after the locks are released.
	runErr := runInProcessGroup(cmd)
	if runErr != nil {
		runErr = fmt.Errorf("gitengine: prune evidence objects: %w: %s", runErr, strings.TrimSpace(stderr.String()))
	}
	if err = errors.Join(runErr, e.restoreLinkedLoose(ctx, repo, keep)); err != nil {
		return err
	}
	if removeErr := os.Remove(filepath.Join(repo, evidencePrunePending)); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return fmt.Errorf("gitengine: clear pending evidence prune: %w", removeErr)
	}
	return nil
}

// holdLinkedLoose links each of repo's loose object files that has more
// than one link into keep, named by its object id. A name a stopped prune
// left in keep stays.
func holdLinkedLoose(repo, keep string) error {
	if err := os.MkdirAll(keep, 0o700); err != nil {
		return fmt.Errorf("gitengine: keep linked loose objects: %w", err)
	}
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return fmt.Errorf("gitengine: keep linked loose objects: %w", err)
	}
	for _, dir := range dirs {
		name := dir.Name()
		if !dir.IsDir() || len(name) != 2 {
			continue
		}
		files, readErr := os.ReadDir(filepath.Join(objects, name))
		if readErr != nil {
			return fmt.Errorf("gitengine: keep linked loose objects: %w", readErr)
		}
		for _, file := range files {
			id := name + file.Name()
			if !validObjectID(id) {
				continue
			}
			info, infoErr := file.Info()
			if errors.Is(infoErr, fs.ErrNotExist) {
				continue
			}
			if infoErr != nil {
				return fmt.Errorf("gitengine: keep linked loose objects: %w", infoErr)
			}
			if linkCount(info) <= 1 {
				continue
			}
			linkErr := os.Link(filepath.Join(objects, name, file.Name()), filepath.Join(keep, id))
			if linkErr != nil && !errors.Is(linkErr, fs.ErrExist) {
				return fmt.Errorf("gitengine: keep linked loose objects: %w", linkErr)
			}
		}
	}
	return nil
}

// restoreLinkedLoose gives each file in keep whose object repo still has
// back its name in repo's objects where that name is gone, then removes
// keep. Objects gc prunes are not restored.
func (e *Engine) restoreLinkedLoose(ctx context.Context, repo, keep string) error {
	held, err := os.ReadDir(keep)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("gitengine: restore linked loose objects: %w", err)
	}
	var ids []string
	for _, file := range held {
		if id := file.Name(); validObjectID(id) {
			ids = append(ids, id)
		}
	}
	var present []string
	if len(ids) > 0 {
		var listing bytes.Buffer
		if err = e.runGroupGit(ctx, repo, strings.NewReader(strings.Join(ids, "\n")+"\n"), &listing,
			"cat-file", "--batch-check=%(objectname)"); err != nil {
			return fmt.Errorf("gitengine: restore linked loose objects: %w", err)
		}
		for line := range strings.SplitSeq(listing.String(), "\n") {
			if validObjectID(line) {
				present = append(present, line)
			}
		}
	}
	for _, id := range present {
		dir := filepath.Join(repo, "objects", id[:2])
		if err = os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("gitengine: restore linked loose objects: %w", err)
		}
		if err = os.Link(filepath.Join(keep, id), filepath.Join(dir, id[2:])); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("gitengine: restore linked loose objects: %w", err)
		}
	}
	if err = os.RemoveAll(keep); err != nil {
		return fmt.Errorf("gitengine: restore linked loose objects: %w", err)
	}
	return nil
}

func evidenceRef(packetID string) string { return evidenceRefRoot + packetID }

func (e *Engine) evidenceRefCommit(ctx context.Context, repo, ref string) (string, bool, error) {
	if _, err := e.git(ctx, repo, "show-ref", "--verify", "--quiet", ref); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	commit, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", false, fmt.Errorf("gitengine: malformed evidence ref: %w", err)
	}
	if !validObjectID(commit) {
		return "", false, errors.New("gitengine: malformed evidence ref object")
	}
	return commit, true, nil
}

func (e *Engine) readEvidenceRevision(ctx context.Context, repo string, workspace domain.WorkspaceID, commit string) (EvidenceRevision, error) {
	if !validObjectID(commit) {
		return EvidenceRevision{}, fmt.Errorf("%w: %q", ErrInvalidObjectID, commit)
	}
	parents, err := e.git(ctx, repo, "rev-list", "--parents", "-n1", commit)
	if err != nil {
		return EvidenceRevision{}, err
	}
	parts := strings.Fields(parents)
	if len(parts) != 2 || parts[0] != commit || !validObjectID(parts[1]) {
		return EvidenceRevision{}, fmt.Errorf("gitengine: evidence commit %s has no single base parent", commit)
	}
	tree, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", commit+"^{tree}")
	if err != nil || !validObjectID(tree) {
		if err == nil {
			err = errors.New("invalid tree object")
		}
		return EvidenceRevision{}, fmt.Errorf("gitengine: evidence commit %s has no tree: %w", commit, err)
	}
	files, truncated, err := e.evidenceDiffStatsBounded(ctx, repo, parts[1], commit)
	if err != nil {
		return EvidenceRevision{}, err
	}
	return EvidenceRevision{
		WorkspaceID:           workspace,
		BaseCommit:            parts[1],
		Commit:                commit,
		Tree:                  tree,
		ChangedFiles:          files,
		ChangedFilesTruncated: truncated,
	}, nil
}

func (e *Engine) evidenceDiffStatsBounded(ctx context.Context, repo, base, commit string) ([]events.FileDiffStat, bool, error) {
	numstat, truncated, err := e.gitBareBounded(ctx, repo, evidenceDiffBytesLimit,
		"diff", "--numstat", "--no-renames", "-z", base, commit, "--")
	if err != nil {
		return nil, false, err
	}
	files, parsedTruncated, err := parseEvidenceDiffStats(numstat, truncated)
	return files, truncated || parsedTruncated, err
}

func parseEvidenceDiffStats(numstat string, truncated bool) ([]events.FileDiffStat, bool, error) {
	files := make([]events.FileDiffStat, 0, 8)
	pathBytes := 0
	for start := 0; start < len(numstat); {
		end := strings.IndexByte(numstat[start:], 0)
		if end < 0 {
			if truncated {
				return files, true, nil
			}
			return nil, false, errors.New("gitengine: malformed evidence diff stats")
		}
		record := numstat[start : start+end]
		start += end + 1
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return nil, false, errors.New("gitengine: malformed evidence diff stats")
		}
		if len(files) >= evidenceDiffItemsLimit {
			return files, true, nil
		}
		if len(parts[2]) > evidenceDiffPathBytesLimit {
			truncated = true
			continue
		}
		if pathBytes > evidenceDiffPathsBytesLimit-len(parts[2]) {
			return files, true, nil
		}
		add, addErr := parseDiffCount(parts[0])
		if addErr != nil {
			return nil, false, fmt.Errorf("gitengine: malformed evidence additions: %w", addErr)
		}
		del, delErr := parseDiffCount(parts[1])
		if delErr != nil {
			return nil, false, fmt.Errorf("gitengine: malformed evidence deletions: %w", delErr)
		}
		pathBytes += len(parts[2])
		files = append(files, events.FileDiffStat{Path: parts[2], Additions: add, Deletions: del})
	}
	slices.SortFunc(files, func(a, b events.FileDiffStat) int { return strings.Compare(a.Path, b.Path) })
	return files, truncated, nil
}

func parseDiffCount(value string) (int, error) {
	if value == "-" {
		return 0, nil
	}
	if value == "" {
		return 0, errors.New("invalid diff count")
	}
	var count int
	maxInt := int(^uint(0) >> 1)
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, errors.New("invalid diff count")
		}
		digit := int(r - '0')
		if count > (maxInt-digit)/10 {
			return 0, errors.New("diff count overflows int")
		}
		count = count*10 + digit
	}
	return count, nil
}

// writeEvidenceAlternates points the staging repository at the objects it
// needs: the run's store (the snapshot tree and its blobs, with the checkout
// reader the store borrows while the checkout is on disk) and the workspace
// repository (the base commit).
func writeEvidenceAlternates(staging, store, workspaceRepo string) error {
	objects := filepath.Join(staging, "objects")
	if err := os.MkdirAll(filepath.Join(objects, "info"), 0o700); err != nil {
		return fmt.Errorf("gitengine: stage evidence alternates: %w", err)
	}
	sources := []string{filepath.Join(store, "objects"), filepath.Join(workspaceRepo, "objects")}
	alternates := []byte(strings.Join(sources, "\n") + "\n")
	if err := os.WriteFile(filepath.Join(objects, "info", "alternates"), alternates, 0o600); err != nil {
		return fmt.Errorf("gitengine: stage evidence alternates: %w", err)
	}
	return nil
}

// retainVMEvidence fetches commit, with every tree and blob it names, into
// the workspace repository. The staged tree came from the VM, so the fetch
// carries the guest-receive limits too.
func (e *Engine) retainVMEvidence(ctx context.Context, staging, repo, commit, ref string) error {
	if _, err := e.git(ctx, staging, "update-ref", ref, commit); err != nil {
		return fmt.Errorf("gitengine: stage evidence ref: %w", err)
	}
	return e.gitReceive(ctx, repo, "fetch", "--quiet", "--no-tags", staging, ref+":"+ref)
}

func (e *Engine) commitEvidence(ctx context.Context, repo, tree, base string, run domain.RunID, packetID string) (string, error) {
	env := append(e.gitEnv(),
		"GIT_AUTHOR_NAME="+committerName,
		"GIT_AUTHOR_EMAIL="+committerEmail,
		"GIT_COMMITTER_NAME="+committerName,
		"GIT_COMMITTER_EMAIL="+committerEmail,
	)
	commit, err := e.gitIn(ctx, repo, env, "commit-tree", tree, "-p", base,
		"-m", fmt.Sprintf("cloudfield evidence %s for session %s", packetID, run))
	if err != nil {
		return "", fmt.Errorf("gitengine: create evidence commit: %w", err)
	}
	if !validObjectID(commit) {
		return "", fmt.Errorf("gitengine: create evidence commit returned %q", commit)
	}
	return commit, nil
}

func (e *Engine) gitBareBounded(ctx context.Context, repo string, limit int, args ...string) (string, bool, error) {
	return e.gitBareBoundedEnv(ctx, repo, e.gitEnv(), limit, args...)
}

func (e *Engine) gitBareBoundedEnv(ctx context.Context, repo string, env []string, limit int, args ...string) (string, bool, error) {
	cmd, err := e.repoCommand(ctx, repo, append([]string{"-C", repo, "-c", "safe.directory=*", "-c", "core.quotePath=false"}, args...)...)
	if err != nil {
		return "", false, err
	}
	cmd.Env = env
	out := &boundedBuffer{limit: limit}
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("gitengine: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out.buf), out.over, nil
}
