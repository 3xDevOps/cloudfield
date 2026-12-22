package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// landedPathLimit is how many changed paths narrow the walk of the base
// branch; past it every commit of the branch is tried.
const landedPathLimit = 500

// landedCacheLimit bounds the remembered answers; past it they are
// dropped and read again.
const landedCacheLimit = 4096

// landedKey names a base branch for Landed, or a holder commit for Holds.
type landedKey struct{ repo, base, holder, tip, since string }

// landedSeen is how far along the base branch a tip was tried, or the holder
// commit once it was.
type landedSeen struct {
	through string
	landed  bool
}

type landedCache struct {
	mu   sync.Mutex
	seen map[landedKey]landedSeen
}

func (c *landedCache) get(key landedKey) landedSeen {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[key]
}

func (c *landedCache) put(key landedKey, seen landedSeen) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil || len(c.seen) >= landedCacheLimit {
		c.seen = make(map[landedKey]landedSeen)
	}
	c.seen[key] = seen
}

// Landed reports whether branch base of ws holds everything commit tip
// changed: tip is in its history, or merging tip into one of its commits
// changes nothing, which is how a squash, a rebase or a merge queue lands
// it. It reads the server's repository only, so it knows what the last
// mirror refresh or push brought. A repository, branch or commit the
// server does not have is not landed.
//
// since, when set, is the commit tip's own work starts at, for a base that
// work did not fork from. One commit of base must then hold both all tip
// changed and what it changed from since, and tip may have put no file since
// had changed back to what base forked from: nothing on base would show it.
//
// When ctx ends first the answer is false and the next call goes on from
// where this one stopped.
func (e *Engine) Landed(ctx context.Context, ws domain.WorkspaceID, base, tip, since string) (bool, error) {
	ref, err := workspaceBranchRef(base)
	if err != nil || !isSHA(tip) || since != "" && !isSHA(since) {
		return false, nil
	}
	repo, err := e.existingRepoPath(ws)
	if errors.Is(err, ErrRepoNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	baseTip := readRefBestEffort(ctx, e, repo, ref)
	if baseTip == "" {
		return false, nil
	}
	key := landedKey{repo: repo, base: base, tip: tip, since: since}
	seen := e.landed.get(key)
	if seen.landed || seen.through == baseTip {
		return seen.landed, nil
	}
	if readRefBestEffort(ctx, e, repo, tip+"^{commit}") == "" {
		return false, nil
	}
	landed, through, err := e.landedSince(ctx, repo, baseTip, tip, since, seen.through)
	if through != "" {
		e.landed.put(key, landedSeen{through: through, landed: landed})
	}
	if err != nil && ctx.Err() != nil {
		return false, nil
	}
	return landed, err
}

// Holds reports whether commit holder of ws holds everything commit tip
// changed since commit since, where tip's own work starts, as Landed reads
// it from the newest commit of a branch. The answer for the two commits never
// changes, so it is remembered; a commit the server does not have proves
// nothing. When ctx ends first the answer is false.
func (e *Engine) Holds(ctx context.Context, ws domain.WorkspaceID, holder, tip, since string) (bool, error) {
	if !isSHA(holder) || !isSHA(tip) || !isSHA(since) {
		return false, nil
	}
	repo, err := e.existingRepoPath(ws)
	if errors.Is(err, ErrRepoNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	key := landedKey{repo: repo, holder: holder, tip: tip, since: since}
	if seen := e.landed.get(key); seen.through != "" {
		return seen.landed, nil
	}
	if _, missing := e.git(ctx, repo, "rev-parse", holder+"^{commit}", tip+"^{commit}", since+"^{commit}"); missing != nil {
		return false, nil
	}
	held, _, err := e.landedSince(ctx, repo, holder, tip, since, holder)
	if ctx.Err() != nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.landed.put(key, landedSeen{through: holder, landed: held})
	return held, nil
}

// errNoMergeTree is Git before 2.38, which has no merge-tree --write-tree
// and so cannot tell a squash from unmerged work.
var errNoMergeTree = errors.New("gitengine: git merge-tree has no --write-tree")

// landedSince tries the tip of the base branch, then its commits after
// from, oldest first, and returns the last one it tried.
func (e *Engine) landedSince(ctx context.Context, repo, baseTip, tip, since, from string) (bool, string, error) {
	// A member can push refs/replace. Prove the original commits landed,
	// never the replacements, including in merge-tree's scratch store.
	env := append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1", "GIT_LITERAL_PATHSPECS=1")
	git := func(args ...string) (string, error) { return e.gitIn(ctx, repo, env, args...) }
	if _, ancestorErr := git("merge-base", "--is-ancestor", tip, baseTip); ancestorErr == nil {
		return true, baseTip, nil
	}
	// mergeBase is "" for no common history, or more than one merge base.
	mergeBase := func(a, b string) (string, error) {
		bases, err := git("merge-base", "--all", a, b)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 || strings.Contains(bases, "\n") {
			return "", nil
		}
		return bases, err
	}
	changes := func(a, b string) ([]string, error) {
		out, err := git("diff", "--no-renames", "--name-only", "-z", a, b)
		return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), err
	}
	// A refusal here is not remembered: what base forked from moves with it.
	if since != "" {
		var err error
		if since, err = mergeBase(since, tip); err != nil {
			return false, "", err
		}
		if since == "" {
			return false, "", nil
		}
		forked, err := mergeBase(since, baseTip)
		if err != nil {
			return false, "", err
		}
		if forked == "" {
			return false, "", nil
		}
		own, err := changes(since, tip)
		if err != nil {
			return false, "", err
		}
		all, err := changes(forked, tip)
		if err != nil {
			return false, "", err
		}
		undone := func(path string) bool { return !slices.Contains(all, path) }
		if len(own) == 0 || slices.ContainsFunc(own, undone) {
			return false, "", nil
		}
	}
	fork, err := git("merge-base", tip, baseTip)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return false, baseTip, nil
		}
		return false, "", err
	}
	paths, err := changes(fork, tip)
	if err != nil {
		return false, "", err
	}
	if len(paths) == 0 {
		return since == "", baseTip, nil
	}
	// A base branch rewritten since from starts over at the fork.
	if from != "" && from != baseTip {
		if _, ancestorErr := git("merge-base", "--is-ancestor", from, baseTip); ancestorErr != nil {
			from = ""
		}
	}
	if from == "" {
		from = fork
	}
	var commits string
	missing := map[string]bool{}
	// From the tip itself, as Holds asks, there is nothing to walk.
	if from != baseTip {
		args := []string{"log", "--first-parent", "--reverse", "--format=%H %T", from + ".." + baseTip}
		if len(paths) <= landedPathLimit {
			// A squash after a rename may touch only the new path. Limit the
			// walk to the original paths only if none disappeared since the fork.
			removed, logErr := git(append([]string{"log", "--first-parent", "--no-renames", "--diff-filter=D", "-1", "--format=%H", fork + ".." + baseTip, "--"}, paths...)...)
			if logErr != nil {
				return false, "", logErr
			}
			if removed == "" {
				args = append(append(args, "--"), paths...)
			}
		}
		commits, err = git(args...)
		if err != nil {
			return false, "", err
		}
		// A commit base had before it merged some of tip's history never held
		// what tip may have undone, so one counts only if it has every merge base.
		if since != "" {
			forks, baseErr := git("merge-base", "--all", tip, baseTip)
			if baseErr != nil {
				return false, "", baseErr
			}
			for _, base := range strings.Fields(forks) {
				descends, listErr := git("rev-list", "--ancestry-path", base+".."+baseTip)
				if listErr != nil {
					return false, "", listErr
				}
				after := map[string]bool{}
				for _, commit := range strings.Fields(descends) {
					after[commit] = true
				}
				for _, line := range strings.Split(commits, "\n") {
					if commit, _, _ := strings.Cut(line, " "); !after[commit] {
						missing[commit] = true
					}
				}
			}
		}
	}
	baseTree, err := git("rev-parse", baseTip+"^{tree}")
	if err != nil {
		return false, "", err
	}
	// The merges are written to a store of their own, so the repository
	// keeps none of them.
	scratch, err := os.MkdirTemp("", "cloudfield-landed-")
	if err != nil {
		return false, "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	objects, err := filepath.Abs(filepath.Join(repo, "objects"))
	if err != nil {
		return false, "", err
	}
	// An alternates file, not GIT_ALTERNATE_OBJECT_DIRECTORIES, which git
	// splits on ':', a character a data directory may hold.
	if err = os.Mkdir(filepath.Join(scratch, "info"), 0o700); err != nil {
		return false, "", err
	}
	if err = os.WriteFile(filepath.Join(scratch, "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return false, "", err
	}
	env = append(env, "GIT_OBJECT_DIRECTORY="+scratch)
	unchanged := func(commit, tree string) (bool, error) {
		merged, mergeErr := git("merge-tree", "--write-tree", "--no-messages", commit, tip)
		var exit *exec.ExitError
		switch {
		case mergeErr == nil:
			return merged == tree, nil
		case !errors.As(mergeErr, &exit) || ctx.Err() != nil:
			return false, mergeErr
		case exit.ExitCode() == 1:
			return false, nil
		case exit.ExitCode() == 129:
			return false, errNoMergeTree
		}
		return false, mergeErr
	}
	holds := func(commit, tree string) (bool, error) {
		held, mergeErr := unchanged(commit, tree)
		if !held || mergeErr != nil || since == "" {
			return held, mergeErr
		}
		// The same files as a child of since make since the merge base;
		// merge-tree takes one only from Git 2.40.
		onto, commitErr := git("-c", "user.name=Cloudfield", "-c", "user.email=cloudfield@localhost", "commit-tree", tree, "-p", since, "-m", "landed")
		if commitErr != nil {
			return false, commitErr
		}
		return unchanged(onto, tree)
	}
	// Work merged a moment ago is in the newest commit, the last the walk
	// would reach.
	through := from
	held, err := holds(baseTip, baseTree)
	for _, line := range strings.Split(commits, "\n") {
		commit, tree, ok := strings.Cut(line, " ")
		if held || err != nil {
			break
		}
		if !ok || commit == baseTip || missing[commit] {
			continue
		}
		if held, err = holds(commit, tree); err == nil {
			through = commit
		}
	}
	switch {
	case held, errors.Is(err, errNoMergeTree):
		return held, baseTip, nil
	case err != nil:
		return false, through, err
	}
	return false, baseTip, nil
}
