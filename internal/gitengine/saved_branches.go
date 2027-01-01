package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// SavedBranch is one immutable local branch tip. A session can leave several
// tips of the same name across resumes.
type SavedBranch struct{ Branch, Commit string }

var ErrSavedBranchNotFound = errors.New("gitengine: no such saved branch and commit in this session")

// A local clone copies even objects behind hidden refs. Keep the private
// packs outside the workspace object database, but inside its lifetime.
func savedRepo(repo string, run domain.RunID) string {
	return filepath.Join(repo, "saved", string(run)+".git")
}

const savedRoot = "refs/cloudfield/saved/"

// Include the name length so that a later branch foo/bar can coexist with
// an earlier foo at the same commit. Ref transactions use NUL delimiters.
func savedRef(b SavedBranch) string {
	return savedRoot + b.Commit + "/" + strconv.Itoa(len(b.Branch)) + "/" + b.Branch
}

func (e *Engine) saveBranches(ctx context.Context, key domain.RunID, meta runMeta, repo string, work []UncarriedWork) error {
	run, _ := domain.ParentRun(key)
	if len(work) > maxUncarriedRefs {
		return fmt.Errorf("more than %d local branches", maxUncarriedRefs)
	}
	archive := savedRepo(repo, run)
	var previous map[SavedBranch]bool
	if isBareRepo(archive) {
		// A stash or a dirty worktree can keep a checkout across many
		// cleanup passes. Don't stream the same history on each one.
		saved, err := e.SavedBranches(ctx, meta.Workspace, run)
		if err != nil {
			return err
		}
		previous = make(map[SavedBranch]bool, len(saved))
		for _, b := range saved {
			previous[b] = true
		}
	}
	var tips []string
	var updates strings.Builder
	for _, w := range work {
		if w.Name == "" || !utf8.ValidString(w.Name) || strings.ContainsAny(w.Name, "\x00\r\n ") || !validObjectID(w.Commit) {
			return fmt.Errorf("invalid local branch %q", w.Name)
		}
		b := SavedBranch{w.Name, w.Commit}
		if previous[b] {
			if _, err := e.git(ctx, archive, "rev-list", "--objects", "--quiet", b.Commit, "^"+meta.Base); err != nil {
				return fmt.Errorf("verify saved branch %q: %w", b.Branch, err)
			}
			continue
		}
		tips = append(tips, w.Commit)
		updates.WriteString("update " + savedRef(b) + "\x00" + w.Commit + "\x00\x00")
	}
	if len(tips) == 0 {
		return nil
	}
	bound, err := e.carryBound(ctx, repo, meta)
	if err != nil {
		return err
	}
	lock := e.repoLock(meta.Workspace)
	lock.RLock()
	defer lock.RUnlock()
	if err = e.openSavedRepo(ctx, key, run, meta, repo, archive); err != nil {
		return err
	}
	if _, err = e.saveBranchPack(ctx, key, meta, archive, tips, []string{meta.Base}, bound, true, nil); err != nil {
		return err
	}
	_, err = e.gitInput(ctx, archive, e.gitEnv(), []byte(updates.String()), "update-ref", "--stdin", "-z")
	return err
}

// openSavedRepo makes archive, run's private archive beside repo, when it is
// not there, and has it borrow repo's objects. The caller holds repo's lock.
func (e *Engine) openSavedRepo(ctx context.Context, key, run domain.RunID, meta runMeta, repo, archive string) error {
	made := !isBareRepo(archive)
	if made {
		if err := os.MkdirAll(archive, 0o700); err != nil {
			return err
		}
		format, err := e.git(ctx, repo, "rev-parse", "--show-object-format")
		if err != nil {
			return err
		}
		if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, archive); err != nil {
			return err
		}
	}
	// Git resolves this from saved/<run>.git/objects. The workspace
	// and its saved repositories move together on restore.
	if _, err := borrowObjects(archive, "../../../objects", key); err != nil {
		return err
	}
	settled := filepath.Join(archive, "objects", "info")
	if made {
		settled = archive
	}
	if err := e.syncUnder(repo, settled); err != nil {
		return err
	}
	// The fork is the only history left out of the private pack. Keep it
	// through a rewrite of the workspace and through removal of diff history.
	base := savedBaseRef(run, meta.Base)
	if _, err := e.git(ctx, repo, "update-ref", base, meta.Base); err != nil {
		return err
	}
	// A pin the workspace packed has no file of its own.
	if err := e.syncUnder(repo, pinsPath(repo, base)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// savedBaseRef pins, in a workspace repository, the fork point base of the
// session run: a commit of the workspace's own, under no branch.
func savedBaseRef(run domain.RunID, base string) string {
	return "refs/cloudfield/saved-base/" + string(run) + "/" + base
}

// forgetForkPoint removes the pin of key's fork point from its workspace
// repository when the session is deleted, unless the session's private
// archive is there: its packs leave the fork out and go on needing it.
func (e *Engine) forgetForkPoint(ctx context.Context, key domain.RunID) error {
	run, _ := domain.ParentRun(key)
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		// The checkout's removal took its record. Its store, which stays
		// until now, borrows the workspace repository the archive is beside.
		store, storeErr := e.snapshotStorePath(key)
		if storeErr != nil {
			return storeErr
		}
		repo, repoErr := e.borrowedRepo(store)
		if repoErr != nil || repo == "" {
			return repoErr
		}
		return e.pruneCarries(ctx, savedRepo(repo, run), key)
	}
	if err != nil {
		return err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	archive := savedRepo(repo, run)
	if _, err = os.Stat(archive); err == nil {
		return e.pruneCarries(ctx, archive, key)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ref := savedBaseRef(run, meta.Base)
	if !validObjectID(meta.Base) || readRefBestEffort(ctx, e, repo, ref) == "" {
		return nil
	}
	return e.updateRefs(ctx, repo, "", deleteRefLines(ref, "")...)
}

// saveBranchPack streams from the same confined object reader on either
// runtime. One bound covers all tips, including unrelated roots. haves are
// left out of the pack: the fork point, and commits archive itself holds.
// commits requires every tip to be one. It returns the bytes it added to
// archive.
func (e *Engine) saveBranchPack(ctx context.Context, key domain.RunID, meta runMeta, archive string, tips, haves []string, bound int64, commits bool, transfer *captureTransfer) (int64, error) {
	if transfer != nil {
		haves = append(haves, transfer.prior...)
		if allHeld(tips, haves) {
			return 0, nil
		}
	}
	grant, err := e.reserveVMReceive(archive, bound)
	if err != nil {
		return 0, err
	}
	defer e.releaseVMReceive(grant)
	quarantine, err := os.MkdirTemp(filepath.Join(archive, "objects"), "tmp_objdir-incoming-")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	if err = os.Mkdir(filepath.Join(quarantine, "info"), 0o700); err != nil {
		return 0, err
	}
	if err = os.WriteFile(filepath.Join(quarantine, "info", "alternates"), []byte(filepath.Join(archive, "objects")+"\n"), 0o600); err != nil {
		return 0, err
	}
	env := append(guestReceiveEnv(e.gitEnv()), "GIT_OBJECT_DIRECTORY="+quarantine, "GIT_NO_REPLACE_OBJECTS=1")
	args := append([]string{"-C", archive, "-c", "safe.directory=*"}, guestReceiveConfig...)
	index := exec.CommandContext(ctx, e.cfg.GitPath, append(args, "index-pack", "--strict", "--stdin", "--max-input-size="+strconv.FormatInt(grant, 10))...)
	var stderr bytes.Buffer
	index.Env, index.Stderr = env, &stderr
	in, err := index.StdinPipe()
	if err != nil {
		return 0, err
	}
	if err = index.Start(); err != nil {
		return 0, err
	}
	var dst io.Writer = in
	if transfer != nil {
		dst = capturePackWriter{in, transfer.counts}
	}
	var packErr error
	if meta.VM {
		g, guestErr := e.vmGit(ctx, key)
		packErr = guestErr
		if guestErr == nil {
			copyCtx, cancel := context.WithCancel(ctx)
			idle := time.AfterFunc(guestReceiveIdleTimeout, cancel)
			progress := &idleResetWriter{w: dst, reset: func() { idle.Reset(guestReceiveIdleTimeout) }}
			packErr = vmErr(g.Objects(copyCtx, string(key), tips, haves, progress, grant))
			idle.Stop()
			cancel()
		}
	} else {
		packErr = e.PackObjects(ctx, key, tips, haves, dst)
	}
	_ = in.Close()
	if err = index.Wait(); err != nil {
		return 0, errors.Join(packErr, fmt.Errorf("index saved branches (limit %s): %w: %s", describeBound(grant), err, strings.TrimSpace(stderr.String())))
	}
	if packErr != nil {
		return 0, packErr
	}
	// A forged loose object can claim another object's ID. Require every
	// object outside the pinned history by its actual hash in this pack,
	// never by finding an unrelated object in the workspace alternate.
	sent, err := e.readSentPack(ctx, archive, filepath.Join(quarantine, "pack"), maxHeldIDs*sentObjectBytes, ErrSnapshotStorageLimit)
	if err != nil {
		return 0, err
	}
	if meta.VM {
		if err = e.checkSentReached(ctx, archive, env, sent, tips, haves); err != nil {
			return 0, err
		}
	}
	for _, tip := range tips {
		if commits && e.objectTypeIn(ctx, archive, env, tip) != "commit" {
			return 0, fmt.Errorf("%w: local branch tip %s is not a commit", ErrInvalidObjectID, tip)
		}
	}
	err = e.gitStream(ctx, archive, env, func(w io.Writer) error {
		_, writeErr := io.WriteString(w, strings.Join(tips, "\n")+"\n^"+strings.Join(haves, "\n^")+"\n")
		return writeErr
	}, func(id string) error {
		if sent.find(id) < 0 {
			return fmt.Errorf("%w: saved branches lack object %s", ErrInvalidObjectID, id)
		}
		return nil
	}, "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return 0, err
	}
	store := filepath.Join(archive, "objects", "pack")
	var size, changed int64
	packed, err := os.ReadDir(filepath.Join(quarantine, "pack"))
	if err != nil {
		return 0, err
	}
	for _, file := range packed {
		info, infoErr := file.Info()
		if infoErr != nil {
			return 0, infoErr
		}
		size += info.Size()
		if transfer != nil && sent.len() > 0 && filepath.Ext(file.Name()) == ".pack" {
			if _, statErr := os.Lstat(filepath.Join(store, file.Name())); errors.Is(statErr, fs.ErrNotExist) {
				changed = info.Size()
			} else if statErr != nil {
				return 0, statErr
			}
		}
	}
	if err = migrateQuarantine(quarantine, store); err != nil {
		return 0, err
	}
	if transfer != nil {
		transfer.counts.Changed += changed
	}
	moved := make([]string, len(packed))
	for i, file := range packed {
		moved[i] = filepath.Join(store, file.Name())
	}
	return size, e.syncUnder(archive, moved...)
}

// SavedBranches lists the branch tips in the session's private archive.
func (e *Engine) SavedBranches(ctx context.Context, ws domain.WorkspaceID, run domain.RunID) ([]SavedBranch, error) {
	if err := validateID(string(run)); err != nil {
		return nil, err
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return nil, err
	}
	var out []SavedBranch
	archive := savedRepo(repo, run)
	if _, err = os.Stat(archive); errors.Is(err, os.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	refs, err := e.git(ctx, archive, "for-each-ref", "--format=%(objectname) %(refname)", savedRoot)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(refs, "\n") {
		id, ref, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(ref, savedRoot+id+"/"), "/")
		b := SavedBranch{name, id}
		if !validObjectID(id) || ref != savedRef(b) {
			return nil, fmt.Errorf("gitengine: invalid saved ref %q", ref)
		}
		out = append(out, b)
	}
	return out, nil
}

// RestoreBranch copies only the selected history, never the whole archive.
// The final create is conditional even if another writer won the name during
// the copy. No session marker is attached to a member's new workspace branch.
func (e *Engine) RestoreBranch(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, saved SavedBranch, name string) error {
	branches, err := e.SavedBranches(ctx, ws, run)
	if err != nil {
		return err
	}
	if !slices.Contains(branches, saved) {
		return ErrSavedBranchNotFound
	}
	if len(name) > MaxLaunchBranchLen || !validStartBranch(name) {
		return fmt.Errorf("%w: %q", ErrBranchName, name)
	}
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	if why := e.reservedBranch(ctx, repo, name, ""); why != "" {
		return &branchRefusal{name, why}
	}
	if err = e.launchBranchTaken(ctx, repo, name); err != nil {
		return err
	}
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		return err
	}
	if err = e.receiveSessionPack(ctx, run, repo, savedRepo(repo, run), saved.Commit, "", bound, packFromSavedBranch); err != nil {
		return err
	}
	if _, err = e.git(ctx, repo, "--no-replace-objects", "rev-list", "--objects", "--quiet", saved.Commit, "--not", "--branches", "--tags"); err != nil {
		return err
	}
	_, err = e.git(ctx, repo, "update-ref", "--no-deref", "-m", "restore saved branch", "refs/heads/"+name, saved.Commit, "")
	return err
}
