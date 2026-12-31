package gitengine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// MaxBranchNameLen caps the part of a session branch name after its prefix
// that an agent or a person chooses.
const MaxBranchNameLen = 48

var branchNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*(/[a-z0-9]+(-[a-z0-9]+)*)*$`)

// ErrBranchName refuses a name a session branch may not take.
var ErrBranchName = errors.New("gitengine: invalid branch name")

// branchRefusal is ErrBranchName for a well-formed name that is taken,
// reserved or in the way of another branch, so it does not call the name
// invalid.
type branchRefusal struct{ name, why string }

func (e *branchRefusal) Error() string {
	return fmt.Sprintf("gitengine: cannot name the branch %q: %s. Choose another name.", e.name, e.why)
}

func (e *branchRefusal) Is(target error) bool { return target == ErrBranchName }

// errBranchMoved fails a publish that read the session's branch before a
// rename moved it.
var errBranchMoved = errors.New("its branch was renamed")

// NormalizeBranchName lowercases name and checks it is a session branch
// name: words of a-z and 0-9 joined by "-", with "/" between words, at
// most MaxBranchNameLen characters.
func NormalizeBranchName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || len(name) > MaxBranchNameLen || !branchNamePattern.MatchString(name) {
		return "", fmt.Errorf("%w %q: use 1 to %d characters of a-z, 0-9 and -, with / between words", ErrBranchName, name, MaxBranchNameLen)
	}
	return name, nil
}

// agentReservedNames are refused as an agent's own branch name with no
// prefix: the branch it names is a session branch, which nobody can delete.
var agentReservedNames = []string{"release", "develop", "staging", "production", "trunk"}

// reservedBranch reports why branch, a full name under refs/heads, may not
// be a session's, or "" when it may.
func (e *Engine) reservedBranch(ctx context.Context, repo, branch, baseBranch string) string {
	switch {
	case branch == "main" || branch == "master" || branch == "HEAD":
		return "it is a protected branch name"
	case reservedStart(branch) != "":
		return reservedStart(branch)
	case branch == PreparedBranch:
		return "it is the branch a session VM's checkout is prepared on"
	case strings.HasPrefix(branch, "refs/"):
		return "it starts with refs/"
	case baseBranch != "" && branch == baseBranch:
		return "it is the session's base branch"
	}
	if mirror, _ := e.git(ctx, repo, "config", "--local", "--get", "cloudfield.mirror.base"); mirror == "refs/heads/"+branch {
		return "it is the workspace's mirrored base branch"
	}
	if err := e.checkBranchName(ctx, branch); err != nil {
		return err.Error()
	}
	return ""
}

// reservedStart reports why no session branch may start as name does, or
// "" when one may.
func reservedStart(name string) string {
	switch {
	case strings.HasPrefix(name, "HEAD/"):
		return "it starts with HEAD/, which nests with origin/HEAD in every clone of the repository"
	case strings.HasPrefix(name, PreparedBranch+"/"):
		return "it starts with " + PreparedBranch + "/, which nests with the branch a session VM's checkout is prepared on"
	}
	return ""
}

// RenameRunBranch moves the branch of session run to the first of
// prefix+name, then with the session's short id, then with its full id,
// that no ref of the workspace holds, at the tip the branch is at, and
// returns the new name. name is normalized by NormalizeBranchName; a
// prefix the repository cannot hold gives way as at launch (runPrefix).
// A reserved prefix+name is refused, or, for an automatic name, skipped
// as at launch.
//
// One ref transaction creates the new branch and deletes the old one at
// that tip, each with its owned marker, so the old branch is never
// overwritten or left behind and no other ref moves. The new name is
// recorded in the session's identity first: a server that stops before
// the identity names it finds it there (settleRename). inCheckout renames
// the branch in the session's checkout once the repository's has moved;
// when it fails the repository's branch moves back and the name is "",
// unless moving back failed too, when the new name is returned beside
// both errors.
func (e *Engine) RenameRunBranch(ctx context.Context, run domain.RunID, prefix, name string, automatic bool, inCheckout func(old, renamed string) error) (branch string, err error) {
	if name, err = NormalizeBranchName(name); err != nil {
		return "", err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	if meta.Spare {
		return "", fmt.Errorf("gitengine: session %s is a spare", run)
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	if meta, err = e.settleRename(ctx, run, meta, repo); err != nil {
		return "", err
	}
	if prefix, err = e.runPrefix(ctx, repo, prefix); err != nil {
		return "", err
	}
	old := meta.Branch
	candidates := renameNames(prefix, name, run)
	if candidates[0] == old {
		return old, nil
	}
	why := e.reservedBranch(ctx, repo, candidates[0], meta.BaseBranch)
	if why == "" && !automatic && prefix == "" && slices.ContainsFunc(agentReservedNames, func(n string) bool { return strings.EqualFold(n, candidates[0]) }) {
		why = "it is a protected branch name"
	}
	if why != "" && automatic {
		candidates, why = candidates[1:], ""
	}
	if why != "" {
		return "", &branchRefusal{candidates[0], why}
	}
	// Git cannot hold x and x/y at once, and one ref transaction cannot
	// move a branch to a name below or above its own.
	if strings.HasPrefix(candidates[0], old+"/") || strings.HasPrefix(old, candidates[0]+"/") {
		return "", &branchRefusal{candidates[0], "it nests with the session's branch " + old}
	}
	e.mu.Lock()
	info := e.registry[run]
	_, watched := e.watches[run]
	e.mu.Unlock()
	if watched {
		e.stopDiffWatch(run, false)
		// With catch-up: an edit saved while no watch ran has no event.
		defer func() {
			if startErr := e.startDiffWatch(ctx, info.workspace, run, true); err == nil {
				err = startErr
			}
		}()
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	publishing := e.publishLock(run)
	publishing.Lock()
	defer publishing.Unlock()
	if branch, err = e.moveBranch(ctx, run, repo, meta, candidates); err != nil {
		return "", err
	}
	if inCheckout != nil && branch != old {
		if checkoutErr := inCheckout(old, branch); checkoutErr != nil {
			// The checkout keeps the old name, so the repository does too.
			err = fmt.Errorf("gitengine: rename the branch of session %s in its checkout: %w", run, checkoutErr)
			moved, readErr := e.readRunMeta(run)
			if readErr == nil {
				_, readErr = e.moveBranch(ctx, run, repo, moved, []string{old})
			}
			if readErr != nil {
				e.setRegistryBranch(run, branch)
				return branch, errors.Join(err, fmt.Errorf("gitengine: move it back to %s: %w", old, readErr))
			}
			return "", err
		}
	}
	e.setRegistryBranch(run, branch)
	return branch, nil
}

// renameNames are the names RenameRunBranch tries, in order, for session
// run's branch named name under prefix.
func renameNames(prefix, name string, run domain.RunID) []string {
	return []string{prefix + name, prefix + name + "-" + shortID(run), prefix + name + "-" + string(run)}
}

// RenamedTo reports whether branch is a name RenameRunBranch gives session
// run's branch for name, normalized, under prefix or a prefix that gives
// way to (runPrefix).
func RenamedTo(run domain.RunID, prefix, name, branch string) bool {
	for _, p := range []string{prefix, fallbackBranchPrefix, ""} {
		if slices.Contains(renameNames(p, name, run), branch) {
			return true
		}
	}
	return false
}

func (e *Engine) setRegistryBranch(run domain.RunID, branch string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if info, ok := e.registry[run]; ok {
		info.branch = branch
		e.registry[run] = info
	}
}

// moveBranch renames meta's branch in repo to the first of candidates no
// ref holds, as RenameRunBranch says, with the session's publish lock held.
func (e *Engine) moveBranch(ctx context.Context, run domain.RunID, repo string, meta runMeta, candidates []string) (string, error) {
	oldRef := "refs/heads/" + meta.Branch
	tip, err := e.git(ctx, repo, "rev-parse", "--verify", oldRef)
	if err != nil {
		return "", fmt.Errorf("gitengine: rename the branch of session %s: %w", run, err)
	}
	marker, err := e.markerObject(ctx, repo)
	if err != nil {
		return "", err
	}
	// Deleting the old ref deletes its reflog. Carry the publish record
	// across the rename only for our own tip, never a member's push.
	message := "cloudfield: rename session " + string(run) + " branch"
	entry, readErr := e.git(ctx, repo, "--no-replace-objects", "reflog", "show", "-n", "1", "--format=%H %gs", oldRef, "--")
	if readErr == nil && entry == tip+" "+publishMessage(run) {
		message = publishMessage(run)
	}
	for _, name := range candidates {
		if name == meta.Branch {
			meta.Rename = ""
			return name, e.writeRunMeta(run, meta)
		}
		if e.checkBranchName(ctx, name) != nil {
			continue
		}
		meta.Rename = name
		if err = e.writeRunMeta(run, meta); err != nil {
			return "", err
		}
		lines := append(createRefLines("refs/heads/"+name, tip, marker), deleteRefLines(oldRef, tip)...)
		if err = e.updateRefs(ctx, repo, message, lines...); err != nil {
			// Taken, or a directory or file of that name is in the way.
			if taken, existsErr := e.refExists(ctx, repo, "refs/heads/"+name); existsErr == nil && (taken || e.nestingBranch(ctx, repo, name) != "") {
				continue
			}
			meta.Rename = ""
			return "", errors.Join(fmt.Errorf("gitengine: rename the branch of session %s: %w", run, err), e.writeRunMeta(run, meta))
		}
		e.renameStaged(ctx, run, meta.Branch, name)
		meta.Branch, meta.Rename = name, ""
		return name, e.writeRunMeta(run, meta)
	}
	meta.Rename = ""
	return "", errors.Join(&branchRefusal{candidates[0], "it and its forms with the session's id are taken, or another branch is in their way"}, e.writeRunMeta(run, meta))
}

// nestingBranch is a branch of repo that is a directory or file in the way
// of name, x when name is x/y or x/y when name is x, or "".
func (e *Engine) nestingBranch(ctx context.Context, repo, name string) string {
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		above := strings.Join(parts[:i], "/")
		if held, err := e.refExists(ctx, repo, "refs/heads/"+above); err == nil && held {
			return above
		}
	}
	under, err := e.git(ctx, repo, "for-each-ref", "--count=1", "--format=%(refname:lstrip=2)", "refs/heads/"+name+"/")
	if err != nil {
		return ""
	}
	return under
}

// renameStaged moves the branch ref in run's own snapshot store, which
// publication stages under the branch's name, to the new name. A store
// without it stages under the new name on its next publish.
func (e *Engine) renameStaged(ctx context.Context, run domain.RunID, old, renamed string) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); statErr != nil {
		return
	}
	if tip := readRefBestEffort(ctx, e, store, "refs/heads/"+old); tip != "" {
		_ = e.updateRefs(ctx, store, "", "update refs/heads/"+renamed+" "+tip, "delete refs/heads/"+old+" "+tip)
	}
}

// settleRename ends a rename of run's branch that a server stopped in: the
// identity takes the recorded name when repo holds it and no longer holds
// the old one, and keeps the old name otherwise.
func (e *Engine) settleRename(ctx context.Context, run domain.RunID, meta runMeta, repo string) (runMeta, error) {
	if meta.Rename == "" {
		return meta, nil
	}
	moved, err := e.branchExists(ctx, repo, meta.Rename)
	if err != nil {
		return meta, err
	}
	kept, err := e.branchExists(ctx, repo, meta.Branch)
	if err != nil {
		return meta, err
	}
	if moved && !kept {
		e.renameStaged(ctx, run, meta.Branch, meta.Rename)
		meta.Branch = meta.Rename
		e.setRegistryBranch(run, meta.Branch)
	}
	meta.Rename = ""
	return meta, e.writeRunMeta(run, meta)
}

// RunBranch returns the branch of session run as its identity records it,
// first ending a rename a server stopped in.
func (e *Engine) RunBranch(ctx context.Context, run domain.RunID) (string, error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	if meta.Rename == "" {
		return meta.Branch, nil
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	meta, err = e.settleRename(ctx, run, meta, repo)
	return meta.Branch, err
}

// SettleRenames ends every rename a stopped server left, before anything
// can launch a session or push a branch: a later launch or push could
// take the old name back, and the session would then hold another's
// branch. It returns the branch each session's identity names after,
// spares left out, for the store to follow.
func (e *Engine) SettleRenames(ctx context.Context) map[domain.RunID]string {
	paths, err := filesIn(e.cfg.CheckoutsDir, func(name string) bool { return strings.HasSuffix(name, ".json") })
	if err != nil {
		slog.Warn("gitengine: list sessions to settle their renames", "error", err)
		return nil
	}
	branches := make(map[domain.RunID]string, len(paths))
	for _, path := range paths {
		run := domain.RunID(strings.TrimSuffix(filepath.Base(path), ".json"))
		meta, err := e.readRunMeta(run)
		if err != nil {
			continue
		}
		if meta.Rename != "" {
			repo, repoErr := e.existingRepoPath(meta.Workspace)
			if repoErr == nil {
				meta, repoErr = e.settleRename(ctx, run, meta, repo)
			}
			if repoErr != nil {
				slog.Warn("gitengine: settle a stopped rename", "run", string(run), "error", repoErr)
				continue
			}
		}
		if !meta.Spare {
			branches[run] = meta.Branch
		}
	}
	return branches
}
