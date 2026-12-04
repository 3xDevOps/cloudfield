package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// vmCommit is commitAll for a checkout in a VM. The VM stages the checkout
// as commitAll stages it; the server builds and signs the commit from the
// staged tree, so the signing key never enters the VM, and the VM installs
// it as the checkout's HEAD with the staged index. As commitAll, it has no
// bound on the checkout's size; only the new objects are bounded, as a
// moved HEAD's are. The checkout of a VM that does not run has nothing left
// to commit once its final commit is recorded.
func (e *Engine) vmCommit(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (string, error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	g, err := e.vmGit(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) && meta.FinalTree != "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	tree, head, err := g.Stage(ctx, string(run), false)
	if err != nil {
		return "", vmErr(err)
	}
	store, err := e.vmStore(ctx, run, meta)
	if err != nil {
		return "", err
	}
	if err = e.fetchVMObjects(ctx, run, store, []string{tree, head}, []string{meta.Base, e.lastSnapshotTree(run)}, maxVMHistoryBytes); err != nil {
		return "", err
	}
	if e.objectType(ctx, store, tree) != "tree" || e.objectType(ctx, store, head) != "commit" {
		return "", fmt.Errorf("%w: session %s staged %s on %s, not a tree on a commit", ErrInvalidObjectID, run, tree, head)
	}
	headTree, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(headTree) == tree {
		return "", e.recordFinal(run, tree, head)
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
	err = g.Install(ctx, string(run), []guest.RefUpdate{{Ref: "HEAD", New: commit, Old: head}}, "commit: "+subject, tree, &pack)
	if err != nil {
		return "", vmErr(err)
	}
	return commit, e.recordFinal(run, tree, commit)
}

// recordFinal records tree, committed into the checkout as head, as what a
// stopped VM's checkout holds: once the VM is down, evidence may retain the
// tree and the run branch is published at head. Empty values take the
// record back.
func (e *Engine) recordFinal(run domain.RunID, tree, head string) error {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	meta.FinalTree, meta.FinalHead = tree, head
	return e.writeRunMeta(run, meta)
}

// CheckoutSettled reports, without asking the VM, whether SealCheckout is
// worth its staging: the diff watch of every checkout of run stopped with
// its last snapshot recorded, and that tree is the tree of the commit its
// branch is published at. A checkout the server already knows holds
// uncommitted work, or knows nothing recent about, is not.
func (e *Engine) CheckoutSettled(ctx context.Context, run domain.RunID) bool {
	keys, err := e.extraKeys(run, false)
	if err != nil {
		return false
	}
	for _, key := range append([]domain.RunID{run}, keys...) {
		meta, metaErr := e.readRunMeta(key)
		if metaErr != nil || !meta.VM || meta.Spare {
			return false
		}
		e.mu.Lock()
		tree := e.settled[key]
		e.mu.Unlock()
		repo, repoErr := e.existingRepoPath(meta.Workspace)
		if tree == "" || repoErr != nil {
			return false
		}
		if published, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+meta.Branch+"^{tree}"); published != tree {
			return false
		}
	}
	return true
}

// SealCheckout is for a session whose VM is about to be saved with the
// session's processes frozen in it, so nothing can change a checkout
// afterwards. It reports whether every checkout of run holds nothing
// uncommitted, and then records each one's final commit and publishes its
// branch, so ending the session needs nothing from the saved VM. Otherwise
// it records nothing.
func (e *Engine) SealCheckout(ctx context.Context, run domain.RunID) (bool, error) {
	keys, err := e.extraKeys(run, false)
	if err != nil {
		return false, err
	}
	for _, key := range append([]domain.RunID{run}, keys...) {
		sealed, sealErr := e.sealVM(ctx, key)
		if sealErr != nil || !sealed {
			return false, errors.Join(sealErr, e.UnsealCheckout(run))
		}
	}
	return true, nil
}

func (e *Engine) sealVM(ctx context.Context, run domain.RunID) (bool, error) {
	meta, err := e.readRunMeta(run)
	if err != nil || !meta.VM || meta.Spare {
		return false, err
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return false, err
	}
	tree, head, err := g.Stage(ctx, string(run), false)
	if err != nil {
		return false, vmErr(err)
	}
	// Only HEAD's commit is copied from the VM: a staged tree that is not
	// HEAD's holds uncommitted content, which stays there.
	if err = e.publishVMHead(ctx, run, meta, head); err != nil {
		return false, err
	}
	store, err := e.vmStore(ctx, run, meta)
	if err != nil {
		return false, err
	}
	headTree, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", head+"^{tree}")
	if err != nil || strings.TrimSpace(headTree) != tree {
		return false, err
	}
	return true, e.recordFinal(run, tree, head)
}

// CheckoutSealed reports whether every checkout of run has its final commit
// recorded, so its VM holds nothing uncommitted or unpublished.
func (e *Engine) CheckoutSealed(run domain.RunID) bool {
	keys, err := e.extraKeys(run, false)
	if err != nil {
		return false
	}
	for _, key := range append([]domain.RunID{run}, keys...) {
		if meta, metaErr := e.readRunMeta(key); metaErr != nil || !meta.VM || meta.FinalTree == "" || meta.FinalHead == "" {
			return false
		}
	}
	return true
}

// UnsealCheckout takes back the final commit recorded for each checkout of
// run, for a caller about to run the session again, which may change them.
func (e *Engine) UnsealCheckout(run domain.RunID) error {
	keys, err := e.extraKeys(run, false)
	if err != nil {
		return err
	}
	var errs []error
	for _, key := range append([]domain.RunID{run}, keys...) {
		meta, metaErr := e.readRunMeta(key)
		if errors.Is(metaErr, ErrRunMetadataNotFound) || metaErr == nil && meta.FinalTree == "" {
			continue
		}
		if metaErr == nil {
			metaErr = e.recordFinal(key, "", "")
		}
		errs = append(errs, metaErr)
	}
	return errors.Join(errs...)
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
	commit, err := e.gitInput(ctx, store, env, []byte(cleaned+"\n"), args...)
	if err != nil {
		return "", "", fmt.Errorf("gitengine: build the session commit: %w", err)
	}
	if !validObjectID(commit) {
		return "", "", fmt.Errorf("gitengine: commit-tree returned %q", commit)
	}
	return commit, subject, nil
}

// packObjects writes a pack of what wants reach in repo and haves do not.
func (e *Engine) packObjects(ctx context.Context, repo string, wants, haves []string, w io.Writer) error {
	var input strings.Builder
	for _, id := range wants {
		input.WriteString(id + "\n")
	}
	for _, id := range haves {
		input.WriteString("^" + id + "\n")
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*", "pack-objects", "--revs", "--stdout", "-q")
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
// commit it fails, so cleanup keeps the checkout. The VM counts the tree's
// new content, asking the server what the workspace repository holds, and
// refuses before it sends anything; the server counts it again before the
// objects leave quarantine. A guest older than that question counts, and
// the server checks, every blob, as before. The caller must hold no
// engine-wide mutex, because it reaches into the guest, and no per-run
// snapshot lock, because lastSnapshotTree takes that lock and the guest's
// own diff watch holds it while awaiting the server ack that needs it.
func (e *Engine) vmEvidenceTree(ctx context.Context, run domain.RunID, meta runMeta, store string) (string, error) {
	g, err := e.vmGit(ctx, run)
	if errors.Is(err, guest.ErrVMNotRunning) {
		if meta.FinalTree == "" {
			return "", fmt.Errorf("gitengine: session %s has uncommitted work its VM holds: %w", run, err)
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
	tree, _, err := g.StageEvidence(ctx, string(run), e.vmHeld(meta))
	if errors.Is(err, guest.ErrGuestOutdated) {
		if tree, _, err = g.Stage(ctx, string(run), true); err != nil {
			return "", outdatedGuest(vmErr(err))
		}
		if err = e.fetchVMObjects(ctx, run, store, []string{tree}, haves, maxVMPackBytes); err != nil {
			return "", err
		}
		if kind := e.objectType(ctx, store, tree); kind != "tree" {
			return "", fmt.Errorf("%w: session %s staged a %s, not a tree", ErrInvalidObjectID, run, kind)
		}
		return tree, outdatedGuest(e.checkTreeBounds(ctx, store, nil, heldContent{}, tree, MaxEvidenceInputBytes, ErrEvidenceStorageLimit))
	}
	if err != nil {
		return "", vmErr(err)
	}
	err = e.receiveVMCounted(ctx, run, meta, store, []string{tree}, haves, ErrEvidenceStorageLimit, func(env []string, held heldContent) error {
		if kind := e.objectTypeIn(ctx, store, env, tree); kind != "tree" {
			return fmt.Errorf("%w: session %s staged a %s, not a tree", ErrInvalidObjectID, run, kind)
		}
		return e.checkTreeBounds(ctx, store, env, held, tree, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
	})
	return tree, err
}
