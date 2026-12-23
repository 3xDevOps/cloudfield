package gitengine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Git config keys recorded in each run checkout at creation. They describe
// the checkout to whoever works inside it; the server never reads run
// identity back from them. The checkout is bind-mounted into the run
// container, so everything under it - .git/config included - is
// agent-writable. Authoritative identity lives in the sidecar (runMeta).
// Checkouts made before the rename carry them as aether.*.
const (
	cfgBase      = "cloudfield.base"      // fork-point sha (diff baseline)
	cfgBranch    = "cloudfield.branch"    // the run's branch name
	cfgWorkspace = "cloudfield.workspace" // owning workspace id
)

// Commits made before the rename carry aether@localhost.
const (
	committerName  = "Cloudfield"
	committerEmail = "cloudfield@localhost"
)

// runMeta is the server-owned identity of a run checkout: the workspace
// that owns it, the branch it publishes to, and the fork-point it diffs
// against. It is stored at <CheckoutsDir>/<runID>.json - beside the
// checkout directory, never inside it, because only
// <CheckoutsDir>/<runID> is mounted into the run container. Living on disk
// keeps every per-run operation self-describing from the run id alone, so
// the engine still needs no registration step after a restart.
type runMeta struct {
	Base          string `json:"base"`
	Branch        string `json:"branch"`
	WorkingBranch string `json:"working_branch,omitempty"`
	// BaseBranch is the branch the run forked from; empty for checkouts
	// created before it was recorded.
	BaseBranch string             `json:"base_branch,omitempty"`
	Workspace  domain.WorkspaceID `json:"workspace"`
	// VM marks a checkout on a disk of its session's VM; Origin is the
	// origin remote the VM sets on its first boot.
	VM     bool   `json:"vm,omitempty"`
	Origin string `json:"origin,omitempty"`
	// Confined marks a VM checkout whose next boot is in a confined
	// sandbox, as its creation or last reopen of a carried session set.
	Confined bool `json:"confined,omitempty"`
	// Target is where the session sees a checkout in a VM, and FinalTree
	// the tree its last commit recorded since the VM last started.
	Target    string `json:"target,omitempty"`
	FinalTree string `json:"final_tree,omitempty"`
	// Staged is the tree of the index as the last commit the server made
	// of the checkout's files found it, when the commit's own tree is
	// another: the checkout's carry takes it.
	Staged string `json:"staged,omitempty"`
	// StagedHead is the VM commit that replaced this index. Only a retry
	// on that commit may reuse it after the guest reset its index.
	StagedHead string `json:"staged_head,omitempty"`
	// Spare marks the checkout of a spare session no launch has claimed:
	// it is published to spareRef, and Branch is only its name in the
	// checkout. Claim is the branch NameRunBranch makes for it, recorded
	// before it is made.
	Spare bool   `json:"spare,omitempty"`
	Claim string `json:"claim,omitempty"`
	// Rename is the branch RenameRunBranch is moving Branch to, recorded
	// before the move.
	Rename string `json:"rename,omitempty"`
	// RecordsWatch marks a VM checkout made by a server whose diff watch
	// writes vmWatchedFile; an older server's left no record of its watch.
	RecordsWatch bool `json:"records_watch,omitempty"`
	// Head is the commit a VM checkout reopened on a new disk puts its
	// branch at on its first boot, and Cut the commit that disk is cut
	// from, Base when empty. Both stay until the session first starts there.
	Head string `json:"head,omitempty"`
	Cut  string `json:"cut,omitempty"`
	// ResetAfter is the confined sandbox whose writes to the checkout's git
	// settings a start that was not confined replaced (ResetCarriedGit).
	// ResetSettings and ResetExclude are what a VM checkout's next boot puts
	// in place, and ResetRemoved and ResetNotes what a reset did, until it
	// is noted.
	ResetAfter    string   `json:"reset_after,omitempty"`
	ResetSettings string   `json:"reset_settings,omitempty"`
	ResetExclude  string   `json:"reset_exclude,omitempty"`
	ResetRemoved  []string `json:"reset_removed,omitempty"`
	ResetNotes    []string `json:"reset_notes,omitempty"`
	// ResetToken is the token of the reset after ResetTokenFor, which its
	// plan in the checkout must carry (FreshSettings).
	ResetToken    string `json:"reset_token,omitempty"`
	ResetTokenFor string `json:"reset_token_for,omitempty"`
	// ResetAgent is the harness of the session's agent at that reset.
	ResetAgent string `json:"reset_agent,omitempty"`
	// DiskBase is the ID of the base the VM checkout's disk was created
	// over, recorded by the server when it created the disk.
	DiskBase string `json:"disk_base,omitempty"`
}

func (e *Engine) runMetaPath(run domain.RunID) (string, error) {
	path, err := e.checkoutPath(run)
	if err != nil {
		return "", err
	}
	return path + ".json", nil
}

func (e *Engine) writeRunMeta(run domain.RunID, meta runMeta) error {
	path, err := e.runMetaPath(run)
	if err != nil {
		return err
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("gitengine: encode session metadata for %s: %w", run, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("gitengine: write session metadata for %s: %w", run, err)
	}
	return nil
}

// readRunMeta loads a run's identity record. Checkouts created before the
// sidecar existed have none: their identity is only in the agent-writable
// checkout, so there is no safe fallback and the run can no longer publish
// or be watched. Its checkout and any already-published branch are kept.
func (e *Engine) readRunMeta(run domain.RunID) (runMeta, error) {
	path, err := e.runMetaPath(run)
	if err != nil {
		return runMeta{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return runMeta{}, fmt.Errorf("%w: %w", ErrRunMetadataNotFound, err)
		}
		return runMeta{}, fmt.Errorf("gitengine: session %s has no identity record: %w", run, err)
	}
	var meta runMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return runMeta{}, fmt.Errorf("gitengine: decode session metadata for %s: %w", run, err)
	}
	if meta.Base == "" || meta.Branch == "" || meta.Workspace == "" {
		return runMeta{}, fmt.Errorf("gitengine: session %s has an incomplete identity record", run)
	}
	return meta, nil
}

// checkBranchName defers to git for ref-name validity so a damaged identity
// record can never reach a refspec.
func (e *Engine) checkBranchName(ctx context.Context, branch string) error {
	if _, err := e.git(ctx, "", "check-ref-format", "refs/heads/"+branch); err != nil {
		return fmt.Errorf("gitengine: invalid session branch %q: %w", branch, err)
	}
	return nil
}

// CreateRunCheckout resolves baseBranch in the workspace and delegates to
// CreateRunCheckoutAt with the exact commit currently at that branch. The
// exact method is what callers that already captured a base must use: a
// branch can move between capture and checkout.
func (e *Engine) CreateRunCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseBranch, task, origin string) (checkoutPath, branch string, err error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", "", err
	}
	base, err := e.git(ctx, repo, "rev-parse", "--verify", "refs/heads/"+baseBranch)
	if err != nil {
		return "", "", fmt.Errorf("gitengine: base branch %q has no commits: %w", baseBranch, err)
	}
	return e.CreateRunCheckoutAt(ctx, ws, run, base, baseBranch, domain.DefaultBranchPrefix, task, origin, false)
}

// CreateRunCheckoutAt clones the workspace bare repo into the run's
// checkout (a fully self-contained .git that works identically inside the run
// container). The clone hard-links the objects (git clone --local), or with
// copyObjects copies them (--no-hardlinks) so the checkout holds its own object
// files. It then creates the run branch from the exact baseCommit. Errors if
// baseCommit is not a full commit id, if the commit is not present in the
// workspace repository, or if the checkout already exists.
//
// A non-empty origin repoints the clone's `origin` remote at the workspace's
// upstream, so a push or a pull request from inside the run reaches it. The
// clone leaves origin pointing at the server-side bare repo path, which does
// not exist inside the run container; an empty origin leaves that as git made
// it.
func (e *Engine) CreateRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, task, origin string, copyObjects bool) (checkoutPath, branch string, err error) {
	return e.createRunCheckout(ctx, ws, run, baseCommit, baseBranch, prefix, task, "", "", origin, copyObjects, false)
}

// CreateContinuingCheckout checks out an existing name in the isolated clone.
// Automatic publication reserves its own ref, never the developer's branch.
func (e *Engine) CreateContinuingCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, working, origin string, copyObjects bool) (checkoutPath, backup string, err error) {
	if !validWorkingBranch(working) || working == "HEAD" || e.checkBranchName(ctx, working) != nil {
		return "", "", fmt.Errorf("%w %q: cannot check out this branch", ErrBranchName, working)
	}
	return e.createRunCheckout(ctx, ws, run, baseCommit, baseBranch, prefix, "", "", working, origin, copyObjects, false)
}

func validWorkingBranch(name string) bool {
	return name == "HEAD" || len(name) <= 1024 && validStartBranch(name) && name != PreparedBranch && !strings.HasPrefix(name, PreparedBranch+"/")
}

func (e *Engine) createRunCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, task, named, working, origin string, copyObjects, spare bool) (checkoutPath, branch string, err error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", "", err
	}
	checkoutPath, err = e.checkoutPath(run)
	if err != nil {
		return "", "", err
	}
	if _, statErr := os.Stat(checkoutPath); statErr == nil {
		return "", "", fmt.Errorf("gitengine: checkout for session %s already exists", run)
	}
	if len(baseCommit) != 40 || !isSHA(baseCommit) {
		return "", "", fmt.Errorf("gitengine: base commit %q for branch %q is not a full object id", baseCommit, baseBranch)
	}
	resolved, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", baseCommit+"^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("gitengine: base commit %q for branch %q is unavailable: %w", baseCommit, baseBranch, err)
	}
	if resolved != baseCommit {
		return "", "", fmt.Errorf("gitengine: base commit %q for branch %q is not a commit", baseCommit, baseBranch)
	}
	if e.cfg.VM != nil {
		return e.createVMCheckout(ctx, repo, ws, run, checkoutPath, baseCommit, baseBranch, prefix, task, named, working, origin, spare)
	}

	if cloneErr := e.cloneCheckout(ctx, ws, repo, checkoutPath, copyObjects); cloneErr != nil {
		return "", "", cloneErr
	}
	cleanup := func() { _ = os.RemoveAll(checkoutPath) }

	branch, ref, err := e.reserveRunRef(ctx, repo, baseCommit, baseBranch, prefix, run, task, named, spare)
	if err != nil {
		cleanup()
		return "", "", err
	}
	// The name is reserved in the bare repo from here on, so every later
	// failure has to give it back. Leaving it claimed would push the next
	// run of the same task onto the full-ID form forever.
	cleanup = func() {
		_ = os.RemoveAll(checkoutPath)
		if delErr := e.updateRefs(ctx, repo, "", deleteRefLines(ref, baseCommit)...); delErr != nil {
			slog.Warn("gitengine: release reserved run branch",
				"run", run, "branch", branch, "error", delErr)
		}
	}
	if err := e.checkOutAt(ctx, run, checkoutPath, baseCommit, origin, runMeta{Base: baseCommit, Branch: branch, WorkingBranch: working, BaseBranch: baseBranch, Workspace: ws, Spare: spare}); err != nil {
		cleanup()
		return "", "", err
	}
	return checkoutPath, branch, nil
}

// cloneCheckout clones repo, the repository of ws, into checkout with no
// files checked out, its objects hard-linked or, with copyObjects, copied.
func (e *Engine) cloneCheckout(ctx context.Context, ws domain.WorkspaceID, repo, checkout string, copyObjects bool) error {
	objects := "--local"
	if copyObjects {
		objects = "--no-hardlinks"
	}
	return e.cloneRepo(ctx, ws, checkout, objects, "--no-checkout", repo, checkout)
}

// NoCheckoutOrigin removes the clone's origin instead of leaving it in
// place (the empty string). Older VM helpers also cannot push to this URL.
const NoCheckoutOrigin = os.DevNull

// SetCheckoutOrigin configures a fresh clone or prepared VM disk, never
// a kept checkout. A workspace branch under origin/ need not be the
// selected source branch. Keep advances from the captured commit so a
// recreated checkout still excludes upstream work it already integrated.
func SetCheckoutOrigin(git func(...string) (string, error), origin, baseBranch, base string) error {
	if origin == NoCheckoutOrigin {
		// First boot may retry after removing the remote.
		remotes, err := git("remote")
		if err != nil || !slices.Contains(strings.Fields(remotes), "origin") {
			return err
		}
		_, err = git("remote", "remove", "origin")
		return err
	}
	if baseBranch != "" {
		ref := "refs/remotes/origin/" + baseBranch
		line, err := git("for-each-ref", "--count=1", "--format=%(refname) %(objectname)", ref)
		if err != nil {
			return err
		}
		if name, tip, _ := strings.Cut(line, " "); name == ref && tip != base {
			if _, ancestorErr := git("merge-base", "--is-ancestor", base, tip); ancestorErr != nil {
				if _, err = git("update-ref", "--no-deref", "-d", ref, tip); err != nil {
					return err
				}
			}
		}
	}
	if origin != "" {
		if _, err := git("remote", "set-url", "origin", origin); err != nil {
			// Git may repeat credentials in both the command and the message.
			return errors.New(strings.ReplaceAll(err.Error(), origin, "<origin>"))
		}
	}
	return nil
}

// checkOutAt puts the clone on the working branch at commit, records
// meta in its git config and as run's identity, and points its origin
// remote at origin when that is set.
func (e *Engine) checkOutAt(ctx context.Context, run domain.RunID, checkout, commit, origin string, meta runMeta) error {
	working := cmp.Or(meta.WorkingBranch, meta.Branch)
	args := []string{"checkout", "-B", working, commit}
	if working == "HEAD" {
		args = []string{"checkout", "--detach", commit}
	}
	if _, err := e.git(ctx, checkout, args...); err != nil {
		return err
	}
	if err := e.applySettings(ctx, checkout, checkoutSettings(meta)); err != nil {
		return err
	}
	git := func(args ...string) (string, error) { return e.git(ctx, checkout, args...) }
	if err := SetCheckoutOrigin(git, origin, meta.BaseBranch, meta.Base); err != nil {
		return fmt.Errorf("gitengine: point session %s at its workspace's origin: %w", run, err)
	}
	return e.writeRunMeta(run, meta)
}

// checkoutSettings are the git configuration steps a checkout on the
// server's disk gets after its clone, in order, before SetCheckoutOrigin.
func checkoutSettings(meta runMeta) [][]string {
	return [][]string{
		{"config", cfgBase, meta.Base},
		{"config", cfgBranch, cmp.Or(meta.WorkingBranch, meta.Branch)},
		{"config", cfgWorkspace, string(meta.Workspace)},
		// git flushes no loose object by default, so a sandbox that stops
		// uncleanly can leave one cut short, which the server then refuses.
		{"config", "core.fsync", "objects,derived-metadata"},
		{"config", "core.fsyncMethod", "batch"},
	}
}

// applySettings runs steps, git arguments, in the checkout at dir.
func (e *Engine) applySettings(ctx context.Context, dir string, steps [][]string) error {
	for _, step := range steps {
		if _, err := e.git(ctx, dir, step...); err != nil {
			return err
		}
	}
	return nil
}

// uniqueRunBranch picks and reserves the run's branch name: the first of
// branchNames that no ref of the workspace holds (prefix<slug>, then
// with the short id, then with the full one, unique by construction), or
// named alone (runBranchNames).
//
// The reservation is a ref write in the workspace bare repo rather than a
// read-then-use check. Publication is a forced fetch, so two runs that
// both saw the name free would not fail: the later one would silently
// overwrite the earlier one's branch, and the branch is the artifact.
// git update-ref --create-reflog with an all-zero old value fails when
// the ref already exists, which makes the claim atomic across concurrent
// provisioning.
func (e *Engine) uniqueRunBranch(ctx context.Context, repo, base, baseBranch, prefix string, run domain.RunID, task, named string) (string, error) {
	names, err := e.runBranchNames(ctx, repo, baseBranch, prefix, run, task, named)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		claimed, claimErr := e.claimBranch(ctx, repo, name, base)
		if claimErr != nil {
			return "", claimErr
		}
		if claimed {
			return name, nil
		}
	}
	if named != "" {
		if err = e.launchBranchTaken(ctx, repo, names[0]); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("gitengine: branch %s already exists for session %s", names[len(names)-1], run)
}

// claimBranch creates refs/heads/<branch> at base, with its owned marker,
// reporting false when the branch already exists. The create is
// create-only: git rejects it rather than moving an existing ref.
func (e *Engine) claimBranch(ctx context.Context, repo, branch, base string) (bool, error) {
	marker, err := e.markerObject(ctx, repo)
	if err != nil {
		return false, err
	}
	if err = e.updateRefs(ctx, repo, "", createRefLines("refs/heads/"+branch, base, marker)...); err == nil {
		return true, nil
	}
	exists, existsErr := e.branchExists(ctx, repo, branch)
	if existsErr != nil {
		return false, err
	}
	// Taken, or a branch nests with it (x for x/y), which git refuses too.
	if exists || e.nestingBranch(ctx, repo, branch) != "" {
		return false, nil
	}
	return false, err
}

// branchExists reports whether repo holds the exact branch ref. git
// rev-parse exits 1 for an unknown ref, which is an answer, not a failure.
func (e *Engine) branchExists(ctx context.Context, repo, branch string) (bool, error) {
	return e.refExists(ctx, repo, "refs/heads/"+branch)
}

func (e *Engine) refExists(ctx context.Context, repo, ref string) (bool, error) {
	_, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// commitAll stages and commits everything in the run's checkout, authored
// as author and committed as Cloudfield. Returns "", nil when the tree is
// clean; a zero author leaves Cloudfield as both. A non-empty signingKey is
// the OpenSSH private key the commit is signed with.
//
// The checkout - .git included - is agent-writable, so git never runs with
// it as its repository and never writes to it: no config, hook or attribute
// of its own applies. A private scratch repository, reader, borrows the
// run's checkout reader (checkoutReader): the commit waits, within ctx, for
// a pack check, and a refused object, or one still being checked when ctx
// ends, fails it before git reads the checkout's objects, with nothing
// written; source borrows the workspace repository and
// receives as a pack the commits the checkout names. work stages and writes
// the tree under the fork point's attributes, as a diff snapshot does. In a
// view, work borrows only reader, which the view holds read-only, the tree
// comes to source as a pack, where the commit is made, and the commit alone
// comes back to work, so the checkout's pack holds only what work reads.
// Without one, git would refresh the times of reader's files, which the
// checkout's share, so work borrows source, the blobs the index names come
// to source as a pack first, and the commit is made in work.
// A pack of the new objects, the branch and the index are then written into
// the checkout's .git through handles opened without following a link, with
// git's lock files.
func (e *Engine) commitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (commit string, err error) {
	checkout, err := e.existingCheckoutPath(run)
	if err != nil {
		return "", err
	}
	if e.IsVMCheckout(run) {
		return e.vmCommit(ctx, run, message, author, signingKey)
	}
	defer func() {
		if markErr := e.recordDirCommit(run, err); markErr != nil {
			err = errors.Join(err, markErr)
		}
	}()
	// A checkout without its identity record still commits; everything it
	// reaches then comes from the checkout.
	var repo string
	if meta, metaErr := e.readRunMeta(run); metaErr == nil {
		if repo, err = e.existingRepoPath(meta.Workspace); err != nil {
			return "", err
		}
	} else if !errors.Is(metaErr, ErrRunMetadataNotFound) {
		return "", metaErr
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return "", err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	lock, err := lockCheckoutFile(gitDir, "index")
	if err != nil {
		return "", err
	}
	defer lock.release()
	if err = refuseUnfinishedOperation(gitDir); err != nil {
		return "", err
	}
	scratch, err := e.scratchBeside(run, "commit")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	reader, source, work := filepath.Join(scratch, "reader"), filepath.Join(scratch, "source"), filepath.Join(scratch, "work")
	staged := reader
	if e.view == nil {
		staged = source
	}
	borrows := map[string]string{reader: "", source: "", work: filepath.Join(staged, "objects")}
	if repo != "" {
		borrows[source] = filepath.Join(repo, "objects")
	}
	shallow, err := checkoutShallow(gitDir)
	if err != nil {
		return "", err
	}
	for _, dir := range []string{reader, source, work} {
		if err = e.ensureScratchGitDir(ctx, dir, checkout); err != nil {
			return "", err
		}
		if borrows[dir] != "" {
			if _, err = borrowObjects(dir, borrows[dir], run); err != nil {
				return "", err
			}
		}
		// A shallow checkout's history ends where its .git/shallow says;
		// each repository needs the same boundary to walk it.
		if shallow != nil {
			if err = os.WriteFile(filepath.Join(dir, "shallow"), shallow, 0o600); err != nil {
				return "", fmt.Errorf("gitengine: copy checkout shallow: %w", err)
			}
		}
	}
	index := filepath.Join(work, "index")
	if err = e.untilChecked(ctx, run, func() error {
		_, seedErr := e.seedCheckoutIndex(ctx, run, checkout, index)
		return seedErr
	}); err != nil {
		return "", err
	}
	ref, head, err := e.checkoutHEADRef(checkout)
	if err != nil {
		return "", err
	}
	merges, err := checkoutMergeHeads(gitDir)
	if err != nil {
		return "", err
	}
	pick, err := checkoutPick(gitDir)
	if err != nil {
		return "", err
	}
	wanted := append([]string{head}, merges...)
	if pick != "" {
		wanted = append(wanted, pick)
	}
	// Taken after the index and the refs are read, so the objects they name,
	// which git writes first, are there.
	if err = e.untilChecked(ctx, run, func() error {
		_, readerErr := e.scratchObjects(ctx, reader, checkout, run)
		return readerErr
	}); err != nil {
		return "", err
	}
	commits, err := e.fetchCheckoutCommits(ctx, reader, source, repo, wanted)
	if err != nil {
		return "", err
	}
	merges = commits[1 : 1+len(merges)]
	if e.view == nil {
		// Line-ending conversion compares with the blobs the index names.
		blobs, blobsErr := e.missingIndexBlobs(ctx, checkout, work, index)
		if blobsErr != nil {
			return "", blobsErr
		}
		if len(blobs) > 0 {
			if err = e.fetchFromReader(ctx, reader, source, blobs, nil); err != nil {
				return "", err
			}
		}
	}
	env := append(e.gitEnv(), "GIT_INDEX_FILE="+index)
	var before string
	if e.cfg.CarryGitWork {
		if before, err = e.gitIn(ctx, work, env, "write-tree"); err != nil {
			return "", fmt.Errorf("%w: %w", ErrStagingUnkept, err)
		}
	}
	if _, _, err = e.gitWorktree(ctx, checkout, work, index, 0, "add", "-A"); err != nil {
		return "", err
	}
	// Only the index decides whether there is work: a worktree comparison
	// here would run without the fork point's attributes.
	var unchanged *exec.ExitError
	if _, diffErr := e.gitIn(ctx, work, env, "diff-index", "--cached", "--quiet", head, "--"); diffErr == nil {
		if e.cfg.CarryGitWork && repo != "" {
			same, treeErr := e.gitIn(ctx, work, env, "write-tree")
			if treeErr != nil {
				return "", treeErr
			}
			if before == same {
				before = ""
			} else {
				release, packErr := e.installPack(ctx, objects, filepath.Join(scratch, "pack"), work, []string{before}, []string{head})
				if packErr != nil {
					return "", packErr
				}
				defer release()
			}
			if err = e.recordStaged(run, before, ""); err != nil {
				return "", err
			}
		}
		if err = writeIndex(lock, index); err != nil {
			return "", err
		}
		return "", lock.commit()
	} else if !errors.As(diffErr, &unchanged) || unchanged.ExitCode() != 1 {
		return "", diffErr
	}
	parents, err := e.commitParents(ctx, gitDir, work, commits[0], merges)
	if err != nil {
		return "", err
	}
	// A resolved cherry-pick keeps the picked commit's date, and its author
	// too when none is given and the commit is unsigned: a signature
	// vouches for the given author alone.
	var authorDate string
	if pick != "" {
		ident, identErr := e.git(ctx, work, "show", "-s", "--date=raw", "--format=%an%x00%ae%x00%ad", commits[len(commits)-1])
		if identErr != nil {
			return "", identErr
		}
		name, rest, _ := strings.Cut(ident, "\x00")
		email, date, _ := strings.Cut(rest, "\x00")
		if (author.Name == "" || author.Email == "") && len(signingKey) == 0 {
			author = domain.GitIdentity{Name: name, Email: email}
		}
		authorDate = "@" + date
	}
	tree, err := e.gitIn(ctx, work, env, "write-tree")
	if err != nil {
		return "", err
	}
	committer := work
	if e.view != nil {
		if err = e.fetchFromReader(ctx, work, source, []string{tree}, commits); err != nil {
			return "", err
		}
		committer = source
	}
	commit, _, err = e.commitTree(ctx, committer, tree, parents, message, author, authorDate, signingKey)
	if err != nil {
		return "", err
	}
	if committer != work {
		if err = e.sendObjects(ctx, source, work, []string{commit}, append([]string{tree}, parents...)); err != nil {
			return "", err
		}
	}
	if repo != "" {
		if err = e.refuseCommitUnheld(ctx, run, checkout, repo, reader, work, source, index, commit); err != nil {
			return "", err
		}
	}
	wants := []string{commit}
	if before == tree {
		before = ""
	} else if before != "" {
		wants = append(wants, before)
	}
	release, err := e.installPack(ctx, objects, filepath.Join(scratch, "pack"), work, wants, parents)
	if err != nil {
		return "", err
	}
	defer release()
	if e.cfg.CarryGitWork && repo != "" {
		if err = e.recordStaged(run, before, ""); err != nil {
			return "", err
		}
	}
	if err = writeIndex(lock, index); err != nil {
		return "", err
	}
	same := func() error { return e.sameCheckoutDirs(checkout, gitDir, objects) }
	if err = writeCheckoutRef(gitDir, ref, commit, head, same); err != nil {
		return "", err
	}
	for _, name := range commitStateFiles {
		if rmErr := gitDir.Remove(name); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return "", fmt.Errorf("gitengine: remove checkout %s: %w", name, rmErr)
		}
	}
	return commit, lock.commit()
}

// commitStateFiles are the files git commit removes once it has recorded a
// pending merge, squash, cherry-pick or revert.
var commitStateFiles = []string{"MERGE_HEAD", "MERGE_MSG", "MERGE_MODE", "SQUASH_MSG", "CHERRY_PICK_HEAD", "REVERT_HEAD", "AUTO_MERGE"}

// refuseUnfinishedOperation refuses a checkout in the middle of an operation
// whose finish git commit would carry on and this commit cannot: a
// cherry-pick or revert of several commits, or a merge that stashed local
// changes to put back.
func refuseUnfinishedOperation(gitDir *os.Root) error {
	exists := func(name string) (bool, error) {
		_, err := gitDir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("gitengine: inspect checkout %s: %w", name, err)
		}
		return true, nil
	}
	refuse := func(operation, name string) error {
		return fmt.Errorf("gitengine: the checkout has %s in progress (.git/%s); finish or abort it, then commit", operation, name)
	}
	if found, err := exists("MERGE_AUTOSTASH"); found || err != nil {
		return errors.Join(err, refuse("a merge with stashed changes", "MERGE_AUTOSTASH"))
	}
	sequencer, err := exists("sequencer")
	if !sequencer || err != nil {
		return err
	}
	for _, name := range []string{"CHERRY_PICK_HEAD", "REVERT_HEAD"} {
		if found, foundErr := exists(name); found || foundErr != nil {
			return errors.Join(foundErr, refuse("a cherry-pick or revert of several commits", "sequencer"))
		}
	}
	return nil
}

// checkoutShallow reads the checkout's .git/shallow, nil when there is none.
func checkoutShallow(gitDir *os.Root) ([]byte, error) {
	data, err := readGitFile(gitDir, "shallow", maxCheckoutShallowBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for id := range strings.Lines(string(data)) {
		if !validObjectID(strings.TrimSuffix(id, "\n")) {
			return nil, fmt.Errorf("gitengine: checkout shallow holds %q, not a commit id", id)
		}
	}
	return data, nil
}

// checkoutPick reads the commit a resolved cherry-pick took, if any.
func checkoutPick(gitDir *os.Root) (string, error) {
	data, err := readGitFile(gitDir, "CHERRY_PICK_HEAD", maxCheckoutRefBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !validObjectID(id) {
		return "", fmt.Errorf("gitengine: checkout CHERRY_PICK_HEAD holds %q, not a commit id", id)
	}
	return id, nil
}

// checkoutMergeHeads reads the commits of a pending merge, if any.
func checkoutMergeHeads(gitDir *os.Root) ([]string, error) {
	merge, err := readGitFile(gitDir, "MERGE_HEAD", maxCheckoutMergeHeadBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var heads []string
	for _, id := range strings.Split(strings.TrimSuffix(string(merge), "\n"), "\n") {
		if !validObjectID(id) {
			return nil, fmt.Errorf("gitengine: checkout MERGE_HEAD holds %q, not a commit id", id)
		}
		heads = append(heads, id)
	}
	return heads, nil
}

// commitParents is head followed by the commits of a pending merge, as git
// commit records them: reduced to the independent ones unless the merge was
// made with --no-ff.
func (e *Engine) commitParents(ctx context.Context, gitDir *os.Root, work, head string, merges []string) ([]string, error) {
	parents := append([]string{head}, merges...)
	if len(merges) == 0 {
		return parents, nil
	}
	mode, err := readGitFile(gitDir, "MERGE_MODE", maxCheckoutHeadBytes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if string(mode) == "no-ff" {
		return parents, nil
	}
	independent, err := e.git(ctx, work, append([]string{"merge-base", "--independent"}, parents...)...)
	if err != nil {
		return nil, fmt.Errorf("gitengine: checkout MERGE_HEAD: %w", err)
	}
	return strings.Fields(independent), nil
}

// missingIndexBlobs lists the blobs the staged index names that work cannot
// read: those the checkout holds and no commit of the workspace reaches.
func (e *Engine) missingIndexBlobs(ctx context.Context, checkout, work, index string) ([]string, error) {
	staged, _, err := e.gitWorktree(ctx, checkout, work, index, -1, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	var ids strings.Builder
	for entry := range strings.SplitSeq(staged, "\x00") {
		fields := strings.Fields(entry)
		if len(fields) >= 2 && fields[0] != "160000" {
			ids.WriteString(fields[1] + "\n")
		}
	}
	if ids.Len() == 0 {
		return nil, nil
	}
	out, err := e.gitInput(ctx, work, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	var missing []string
	for line := range strings.SplitSeq(out, "\n") {
		if id, ok := strings.CutSuffix(line, " missing"); ok {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing), nil
}

// writeIndex fills the index lock with the staged index and gives it the
// staged index's modification time, which git compares its entries with.
func writeIndex(lock *checkoutLock, index string) error {
	data, err := os.ReadFile(index)
	if err != nil {
		return fmt.Errorf("gitengine: read staged index: %w", err)
	}
	info, err := os.Stat(index)
	if err != nil {
		return fmt.Errorf("gitengine: read staged index: %w", err)
	}
	return lock.write(data, info.ModTime())
}

// writeTempSigningKey copies key into a private file of the server's own
// so ssh-keygen has a path to read it from. The returned cleanup removes
// it; callers defer it so the key never outlives the commit.
func writeTempSigningKey(key []byte) (path string, cleanup func(), err error) {
	f, err := os.CreateTemp("", "cloudfield-signing-*")
	if err != nil {
		return "", nil, fmt.Errorf("gitengine: stage signing key: %w", err)
	}
	cleanup = func() { _ = os.Remove(f.Name()) }
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, fmt.Errorf("gitengine: stage signing key: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("gitengine: stage signing key: %w", err)
	}
	return f.Name(), cleanup, nil
}

// cloneAttempts bounds the clones of one launch that lose their walk.
const cloneAttempts = 3

// lostCloneWalk matches the errors git clone dies with when an object file
// it listed vanishes or changes before it links or copies the file, as a
// receive-pack quarantine, a tmp_obj_* or a tmp_pack_* does while a push,
// publish or fetch writes it (builtin/clone.c, copy_or_link_directory).
// Ubuntu's git resolves each file it links with strbuf_realpath first,
// which dies with "Invalid path" when the quarantine directory is gone.
// gitEnv sets LC_ALL=C, so the messages are git's English ones.
var lostCloneWalk = regexp.MustCompile(`fatal: (hardlink different from source at '[^\n]*'|failed to (create link|copy file to) '[^\n]*': No such file or directory|Invalid path '[^\n]*/objects/[^\n]*': No such file or directory)`)

// cloneRepo runs git clone with args, the last of them dest, from the
// repository of ws under the shared workspace lock, retrying a clone that
// lost its walk to a concurrent write.
func (e *Engine) cloneRepo(ctx context.Context, ws domain.WorkspaceID, dest string, args ...string) error {
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	args = append([]string{"clone"}, args...)
	_, err := e.git(ctx, "", args...)
	for attempt := 1; attempt < cloneAttempts && err != nil && lostCloneWalk.MatchString(err.Error()); attempt++ {
		if removeErr := os.RemoveAll(dest); removeErr != nil {
			return fmt.Errorf("%w; remove the partial clone: %w", err, removeErr)
		}
		_, err = e.git(ctx, "", args...)
	}
	return err
}

// publishRunBranch brings the run's branch from its checkout into the
// workspace bare repo, making it fetchable by clients. Returns the branch
// tip sha. Publishes git.branch when the ref moved and the run's workspace
// is known from the watch registry. A want other than "" is the HEAD the
// caller read, and a checkout on the server's disk whose HEAD has moved
// from it since is not published.
func (e *Engine) publishRunBranch(ctx context.Context, run domain.RunID, want string) (string, error) {
	commit, err := e.publishRunBranchOnce(ctx, run, want)
	if errors.Is(err, errBranchMoved) {
		return e.publishRunBranchOnce(ctx, run, want)
	}
	return commit, err
}

// publishRunBranchOnce is publishRunBranch under the name the session's
// identity holds when it starts; a rename meanwhile fails it with
// errBranchMoved.
func (e *Engine) publishRunBranchOnce(ctx context.Context, run domain.RunID, want string) (commit string, err error) {
	checkout, err := e.existingCheckoutPath(run)
	if err != nil {
		return "", err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	if returned, atErr := e.atReturned(ctx, run, meta, checkout); atErr != nil {
		return "", atErr
	} else if returned {
		return e.returnedCommit(run)
	}
	if meta.VM {
		return e.publishVM(ctx, run, meta)
	}
	if nameErr := e.checkBranchName(ctx, meta.Branch); nameErr != nil {
		return "", nameErr
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	_, ref, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	before, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	// The store's published tip is read through its alternates, so they
	// name the up-to-date checkout reader first.
	if _, err = e.scratchObjects(ctx, store, checkout, run); err != nil {
		return "", err
	}
	// The branch moves only from the tip the session published, or forward.
	return e.publishCheckout(ctx, run, meta, checkout, repo, before, want, !e.publishedBySession(ctx, run, meta, store, before))
}

// publishCheckout publishes the HEAD of run's checkout on the server's disk
// into repo, moving the branch only if it is still at before. A want other
// than "" is the HEAD the caller checked, and the publish fails if the
// checkout has moved from it since. With fastForward the branch moves only
// to a HEAD that descends from before.
func (e *Engine) publishCheckout(ctx context.Context, run domain.RunID, meta runMeta, checkout, repo, before, want string, fastForward bool) (string, error) {
	staged, ref, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	head, scratch, err := e.checkoutHeadSource(ctx, run, checkout, staged)
	if err != nil {
		return "", err
	}
	if want != "" && head != want {
		return "", fmt.Errorf("gitengine: publish session branch %s: its HEAD moved from %s to %s", run, want, head)
	}
	if head == before {
		e.forgetRefusal(run)
		return head, nil
	}
	bound, err := e.publishBound(ctx, run, repo, head)
	if err != nil {
		return "", err
	}
	after, err := e.publishPack(ctx, run, meta.Workspace, repo, scratch, ref, head, before, bound, fastForward, packFromCheckout)
	if err != nil {
		return "", e.refusePublish(ctx, run, meta, repo, head, before, bound, err)
	}
	e.forgetRefusal(run)
	// Cleanup may later rewrite the branch from this tip, which the session
	// itself published, as when it amended a commit after the publish. A
	// later publish's tip, which the branch went on to, is not this one's.
	if after == head {
		if _, err = e.git(ctx, scratch, "update-ref", publishedTipRef, head); err != nil {
			return "", fmt.Errorf("gitengine: record the tip session %s published: %w", run, err)
		}
	}
	if after != before {
		e.publishBranch(ctx, run, before, after)
	}
	return after, nil
}

// publishedTipRef, in a session's store, names the last tip a publish of
// the session moved its branch to. Members cannot write the store. It is
// outside refs/aether/, which the diff history owns: the snapshots and the
// retention of that history must not read or pack the commit it names.
const publishedTipRef = "refs/cloudfield/published-tip"

// publishingTipRef, beside it, names the tip the session's last publish set
// out to move its branch to.
const publishingTipRef = "refs/cloudfield/publishing-tip"

// removeRunCheckout deletes the checkout and identity, not recorded diff
// history or source branches, once keepUnpublished lets it go, or at once
// without keep. Snapshot objects are detached from the checkout's alternate
// object database before removal. Idempotent on missing paths.
func (e *Engine) removeRunCheckout(ctx context.Context, run domain.RunID, keep bool) error {
	checkout, err := e.checkoutPath(run)
	if err != nil {
		return err
	}
	meta, err := e.runMetaPath(run)
	if err != nil {
		return err
	}
	e.stopDiffWatch(run, true)
	if keep {
		if err = e.keepUnpublished(ctx, run, checkout); err != nil {
			return err
		}
	}
	e.forgetChecks(run)
	if e.IsVMCheckout(run) {
		if err = e.removeVMCheckout(ctx, run, checkout, meta); err != nil {
			return err
		}
		return e.forgetNotCurrent(ctx, run)
	}
	// The checkout goes while source/evidence maintenance is excluded.
	release, detachErr := e.detachSnapshotStore(ctx, run, checkout)
	defer release()
	if detachErr != nil {
		return detachErr
	}
	if checkoutErr := e.cfg.RemoveCheckout(ctx, checkout); checkoutErr != nil {
		return fmt.Errorf("gitengine: remove checkout for session %s: %w", run, checkoutErr)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	if err = e.dropCheckoutReader(ctx, run, store); err != nil {
		return fmt.Errorf("gitengine: remove the checkout reader of session %s: %w", run, err)
	}
	e.mu.Lock()
	delete(e.captureIDs, run)
	e.mu.Unlock()
	if metaErr := os.Remove(meta); metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) {
		return fmt.Errorf("gitengine: remove session metadata for %s: %w", run, metaErr)
	}
	return e.forgetNotCurrent(ctx, run)
}
