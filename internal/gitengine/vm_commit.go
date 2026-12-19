package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// vmCommit is commitAll for a checkout in a VM. The VM stages the checkout
// as commitAll stages it; the server builds and signs the commit from the
// staged tree, so the signing key never enters the VM, and the VM installs
// it as the checkout's HEAD with the staged index. As commitAll, it has no
// bound on the checkout's size; only the new objects are bounded, as a
// moved HEAD's are.
func (e *Engine) vmCommit(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (_ string, err error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, e.markFailedCommit(run, err))
		}
	}()
	stage, err := g.StageCommit(ctx, string(run))
	if err != nil {
		return "", vmErr(err)
	}
	tree, head, before := stage.Tree, stage.Head, ""
	if e.cfg.CarryGitWork {
		if stage.IndexError != "" {
			return "", fmt.Errorf("%w: %s", ErrStagingUnkept, stage.IndexError)
		}
		// The tree stays in the VM until the checkout's carry asks for it.
		if validObjectID(stage.Index) && stage.Index != tree {
			before = stage.Index
		}
	}
	for _, id := range []string{tree, head} {
		if !validObjectID(id) {
			return "", fmt.Errorf("%w: session %s staged %q", ErrInvalidObjectID, run, id)
		}
	}
	store, err := e.vmStore(ctx, run, meta)
	if err != nil {
		return "", err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		return "", err
	}
	limit := min(bound, maxVMHistoryBytes)
	// The tree of a HEAD the store already holds, such as one the VM
	// published, is a have, so the VM sends only what the staged tree adds to
	// it: for a tree it sends, pack-objects leaves out what a have tree
	// reaches, not what a have commit's tree does. So are the HEAD the VM
	// last staged and its tree, for a HEAD that moved on from it and has not
	// reached the store.
	staged, _, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	last, err := e.refTip(ctx, store, staged)
	if err != nil {
		return "", err
	}
	haves := []string{meta.Base, e.lastSnapshotTree(run), last}
	for _, commit := range []string{head, last} {
		if !validObjectID(commit) {
			continue
		}
		if out, _, treeErr := e.gitBareBounded(ctx, store, 256, "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false", "rev-parse", "--verify", "--quiet", commit+"^{tree}"); treeErr == nil {
			haves = append(haves, strings.TrimSpace(out))
		}
	}
	if err = e.fetchVMObjects(ctx, run, run, meta, store, []string{tree, head}, haves, limit); err != nil {
		if limit < bound && errors.Is(err, errPackTooLarge) {
			return "", fmt.Errorf("gitengine: session %s: %w: its changes are over the %d bytes one copy from a VM may bring: %v", run, ErrSnapshotStorageLimit, limit, err)
		}
		return "", e.refuseCommit(ctx, run, meta, repo, head, bound, err)
	}
	if e.objectType(ctx, store, tree) != "tree" || e.objectType(ctx, store, head) != "commit" {
		return "", fmt.Errorf("%w: session %s staged %s on %s, not a tree on a commit", ErrInvalidObjectID, run, tree, head)
	}
	headTree, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(headTree) == tree {
		if head != meta.Base {
			if err = recordVMHead(run, store, head); err != nil {
				return "", err
			}
		}
		installed := ""
		if e.cfg.CarryGitWork && head == meta.StagedHead && stage.Index == tree {
			before, installed = meta.Staged, head
		}
		return "", errors.Join(e.forgetRefusedCommit(store), e.recordFinalTree(run, tree), e.recordStaged(run, before, installed))
	}
	commit, subject, err := e.commitTree(ctx, store, tree, []string{head}, message, author, "", signingKey)
	if err != nil {
		return "", err
	}
	// The VM holds the tree it staged; it gets the commit object alone.
	var pack bytes.Buffer
	if err = e.packObjects(ctx, store, []string{commit}, []string{head, tree}, &pack); err != nil {
		return "", err
	}
	if err = recordVMHead(run, store, commit); err != nil {
		return "", err
	}
	// Record the old index before replacing it, including when the
	// guest installs the commit but its reply never reaches us.
	if err = e.recordStaged(run, before, commit); err != nil {
		return "", err
	}
	err = g.Install(ctx, string(run), []guest.RefUpdate{{Ref: "HEAD", New: commit, Old: head}}, "commit: "+subject, tree, &pack)
	if err != nil {
		return "", vmErr(err)
	}
	return commit, errors.Join(e.forgetRefusedCommit(store), e.recordFinalTree(run, tree))
}

// commitRefusedFile, in a session's store, marks a commit of the session's
// changes that failed, such as one refused at the workspace's bound, and
// holds its error: the changes are in the checkout alone, which cleanup
// keeps until a commit of them succeeds, as a person reads it. A server
// older than the error left it empty.
const commitRefusedFile = "commit-refused"

// markFailedCommit records cause, the failure of a commit of run's changes
// in its running VM. A session with no store yet has nothing to record it
// in.
func (e *Engine) markFailedCommit(run domain.RunID, cause error) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(store, commitRefusedFile), []byte(ReasonText(cause)), 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: record the failed commit of session %s: %w", run, err)
	}
	return nil
}

// recordDirCommit records the outcome of a commit of run's checkout on the
// server's disk, err when it failed, as markFailedCommit and
// forgetRefusedCommit do for one in a VM. A failed commit makes the store
// first: a checkout no diff watch has reached has none yet.
func (e *Engine) recordDirCommit(run domain.RunID, err error) error {
	store, storeErr := e.snapshotStorePath(run)
	switch {
	case storeErr != nil:
		return storeErr
	case err == nil:
		return e.forgetRefusedCommit(store)
	}
	if storeErr = os.MkdirAll(store, 0o700); storeErr != nil {
		return fmt.Errorf("gitengine: record the failed commit of session %s: %w", run, storeErr)
	}
	return e.markFailedCommit(run, err)
}

func (e *Engine) forgetRefusedCommit(store string) error {
	if err := os.Remove(filepath.Join(store, commitRefusedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: forget a refused commit: %w", err)
	}
	return nil
}

// recordFinalTree records tree, committed into the checkout, as what a
// stopped VM's checkout holds: evidence may retain it once the VM is down.
func (e *Engine) recordFinalTree(run domain.RunID, tree string) error {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	meta.FinalTree = tree
	return e.writeRunMeta(run, meta)
}

// ErrStagingUnkept refuses a commit of a checkout's files that would lose
// what the checkout has staged.
var ErrStagingUnkept = errors.New("the checkout's index cannot be written as a tree, as with unresolved conflicts, so a commit of its files would lose what is staged; resolve them, then commit")

// recordStaged records tree, the index as a commit of run's files found it
// when it is not the commit's own tree, for the checkout's carry. An empty
// tree forgets the one recorded.
func (e *Engine) recordStaged(run domain.RunID, tree, installed string) error {
	if tree == "" {
		installed = ""
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(run)
	if err != nil || meta.Staged == tree && meta.StagedHead == installed {
		return err
	}
	meta.Staged, meta.StagedHead = tree, installed
	return e.writeRunMeta(run, meta)
}

// forgetFinalTree clears the tree recorded for run's VM checkout, on a
// server that runs VMs.
func (e *Engine) forgetFinalTree(run domain.RunID) error {
	meta, err := e.readRunMeta(run)
	if err != nil || meta.FinalTree == "" || e.cfg.VM == nil {
		return nil
	}
	return e.recordFinalTree(run, "")
}

// commitTree builds the commit commitAll would: the message cleaned up as
// git commit -m does, authored by author (at authorDate when it is given),
// committed by Aether, and signed with signingKey when one is given.
func (e *Engine) commitTree(ctx context.Context, store, tree string, parents []string, message string, author domain.GitIdentity, authorDate string, signingKey []byte) (string, string, error) {
	cleaned, err := e.gitInput(ctx, store, e.gitEnv(), []byte(message), "stripspace")
	if err != nil {
		return "", "", err
	}
	subject, _, _ := strings.Cut(cleaned, "\n")
	name, email := committerName, committerEmail
	if author.Name != "" && author.Email != "" {
		name, email = author.Name, author.Email
	}
	env := append(e.gitEnv(),
		"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+committerName, "GIT_COMMITTER_EMAIL="+committerEmail,
	)
	if authorDate != "" {
		env = append(env, "GIT_AUTHOR_DATE="+authorDate)
	}
	args := []string{"-c", "gpg.format=ssh", "-c", "gpg.ssh.program=ssh-keygen"}
	if len(signingKey) > 0 {
		keyPath, cleanup, keyErr := writeTempSigningKey(signingKey)
		if keyErr != nil {
			return "", "", keyErr
		}
		defer cleanup()
		args = append(args, "-c", "user.signingkey="+keyPath, "commit-tree", "-S")
	} else {
		args = append(args, "commit-tree")
	}
	args = append(args, tree)
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	args = append(args, "-F", "-")
	// commit-tree reads only the tree and the parents, objects the server's
	// own git wrote into store and what it borrows, and signs with
	// ssh-keygen and a key file no view holds, so it runs without one.
	cmd := e.gitCommand(ctx, nil, append([]string{"-C", store, "-c", "safe.directory=*"}, args...)...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(cleaned + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err = cmd.Run(); err != nil {
		return "", "", fmt.Errorf("gitengine: build the session commit: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	commit := strings.TrimSpace(stdout.String())
	if !validObjectID(commit) {
		return "", "", fmt.Errorf("gitengine: commit-tree returned %q", commit)
	}
	return commit, subject, nil
}

// packObjects writes a pack of what wants reach in repo and haves do not;
// args go to git pack-objects.
func (e *Engine) packObjects(ctx context.Context, repo string, wants, haves []string, w io.Writer, args ...string) error {
	var input strings.Builder
	for _, id := range wants {
		input.WriteString(id + "\n")
	}
	for _, id := range haves {
		input.WriteString("^" + id + "\n")
	}
	cmd, err := e.repoCommand(ctx, repo, append([]string{"-C", repo, "-c", "safe.directory=*", "pack-objects", "--revs", "--stdout", "-q"}, args...)...)
	if err != nil {
		return err
	}
	cmd.Env = e.gitEnv()
	cmd.Stdin = strings.NewReader(input.String())
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gitengine: pack objects: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// vmFetchBranch is FetchRunBranch into a checkout in a VM: the server packs
// the branch's new objects and the VM indexes them and sets ref.
func (e *Engine) vmFetchBranch(ctx context.Context, repo, branch string, into domain.RunID, dst runMeta, ref string) (string, error) {
	commit, err := e.git(ctx, repo, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, err)
	}
	g, err := e.vmGit(ctx, into)
	if err != nil {
		return "", err
	}
	haves := []string{dst.Base}
	if tip, tipErr := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+dst.Branch); tipErr == nil {
		haves = append(haves, tip)
	}
	install := func(haves []string) error {
		pack, writer := io.Pipe()
		go func() { _ = writer.CloseWithError(e.packObjects(ctx, repo, []string{commit}, haves, writer)) }()
		installErr := g.Install(ctx, string(into), []guest.RefUpdate{{Ref: ref, New: commit}}, "fetch: "+branch, "", pack)
		_ = pack.CloseWithError(io.ErrClosedPipe)
		return installErr
	}
	// The VM may have dropped the commits of a branch it rewrote since it
	// published them; then only the fork point is known to be there.
	if err = install(haves); err != nil && len(haves) > 1 {
		err = install(haves[:1])
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: fetch %s into session %s: %w", branch, into, vmErr(err))
	}
	return commit, nil
}

// vmEvidenceTree is the tree evidence of a checkout in a VM retains: staged
// now while the VM runs, or the tree the session's last commit recorded
// while it does not, which nothing can have changed since. Without such a
// commit, or while the VM's HEAD is not staged on the server, it fails, so
// cleanup keeps the checkout and boots the VM to commit and publish it. The VM counts the tree's
// new content, asking the server what the workspace repository holds, and
// refuses before it sends anything; the server counts it again before the
// objects leave quarantine. A guest older than that question would count
// every blob, so it stages as for a commit, which it does not bound, and
// sends every object the haves do not reach; the server alone counts the
// new content, in quarantine, and refuses a pack past its bound as past
// the evidence limit, as a newer guest's is. That staging replaces the index a commit
// in flight on the guest installs, which then fails if the checkout
// changed in between. The caller must hold no
// engine-wide mutex, because it reaches into the guest, and no per-run
// snapshot lock, because lastSnapshotTree takes that lock and the guest's
// own diff watch holds it while awaiting the server ack that needs it.
func (e *Engine) vmEvidenceTree(ctx context.Context, run domain.RunID, meta runMeta, store string) (string, error) {
	g, err := e.vmGit(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) {
		if meta.FinalTree == "" {
			return "", fmt.Errorf("gitengine: session %s has uncommitted work its VM holds: %w", run, err)
		}
		_, staged, reported, stagedErr := e.stagedHead(ctx, run, meta)
		if stagedErr != nil {
			return "", stagedErr
		}
		if reported != "" && reported != staged {
			return "", fmt.Errorf("gitengine: session %s has commits its VM holds that never reached the server: %w", run, err)
		}
		held, heldErr := e.heldBy(meta)
		if heldErr != nil {
			return "", heldErr
		}
		return meta.FinalTree, e.checkTreeBounds(ctx, store, nil, held, meta.FinalTree, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
	}
	if err != nil {
		return "", err
	}
	haves := []string{meta.Base, e.lastSnapshotTree(run)}
	var tree string
	check := func(env []string, sent *sentPack, held heldContent) error {
		if kind := e.objectTypeIn(ctx, store, env, tree); kind != "tree" {
			return fmt.Errorf("%w: session %s staged a %s, not a tree", ErrInvalidObjectID, run, kind)
		}
		if boundErr := e.checkTreeBounds(ctx, store, env, held, tree, MaxEvidenceInputBytes, ErrEvidenceStorageLimit); boundErr != nil {
			return boundErr
		}
		return e.checkSentBounds(ctx, store, env, held, sent, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
	}
	tree, _, err = g.StageEvidence(ctx, string(run), e.vmHeld(meta))
	if errors.Is(err, guest.ErrGuestOutdated) {
		if tree, _, err = g.Stage(ctx, string(run), false); err != nil {
			return "", vmErr(err)
		}
		held, heldErr := e.heldBy(meta)
		if heldErr != nil {
			return "", heldErr
		}
		if err = e.pinBorrowed(ctx, held.repo, run, meta, []string{tree}, haves); err != nil {
			return "", err
		}
		err = e.receiveVMObjects(ctx, 0, run, store, []string{tree}, haves, maxVMPackBytes, MaxEvidenceInputBytes, nil, ErrEvidenceStorageLimit, func(env []string, sent *sentPack) error {
			return check(env, sent, held)
		})
		var over *packOverBound
		if errors.As(err, &over) {
			return "", fmt.Errorf("%w: %s", ErrEvidenceStorageLimit, over.detail)
		}
		return tree, err
	}
	if err != nil {
		return "", vmErr(err)
	}
	return tree, e.receiveVMCounted(ctx, 0, run, meta, store, []string{tree}, haves, MaxEvidenceInputBytes, ErrEvidenceStorageLimit, check)
}
