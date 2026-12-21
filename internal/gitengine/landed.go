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

type landedKey struct{ repo, base, tip, since string }

// landedSeen is how far along the base branch a tip was tried, and whether
// the branch held the work tip started from by then.
type landedSeen struct {
	through string
	landed  bool
	proven  bool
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
// work did not fork from. Only what changed from since to tip counts then,
// and work that changes nothing is not landed. Where it changes a file that
// since had changed before it, base must have held since's work first: until
// then it can read as tip does because it never had what tip undid.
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
	if baseTip == "" || readRefBestEffort(ctx, e, repo, tip+"^{commit}") == "" {
		return false, nil
	}
	key := landedKey{repo: repo, base: base, tip: tip, since: since}
	seen := e.landed.get(key)
	if seen.landed || seen.through == baseTip {
		return seen.landed, nil
	}
	seen, err = e.landedSince(ctx, repo, baseTip, tip, since, seen)
	if seen.through != "" {
		e.landed.put(key, seen)
	}
	if err != nil && ctx.Err() != nil {
		return false, nil
	}
	return seen.landed, err
}

// errNoMergeTree is Git before 2.38, which has no merge-tree --write-tree
// and so cannot tell a squash from unmerged work.
var errNoMergeTree = errors.New("gitengine: git merge-tree has no --write-tree")

// landedSince tries the tip of the base branch, then its commits after
// seen.through, oldest first, and returns how far it got.
func (e *Engine) landedSince(ctx context.Context, repo, baseTip, tip, since string, seen landedSeen) (landedSeen, error) {
	none := landedSeen{}
	// A member can push refs/replace. Prove the original commits landed,
	// never the replacements, including in merge-tree's scratch store.
	env := append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1", "GIT_LITERAL_PATHSPECS=1")
	git := func(args ...string) (string, error) { return e.gitIn(ctx, repo, env, args...) }
	if _, ancestorErr := git("merge-base", "--is-ancestor", tip, baseTip); ancestorErr == nil {
		return landedSeen{through: baseTip, landed: true}, nil
	}
	mergeBases := func(a, b string) ([]string, error) {
		out, err := git("merge-base", "--all", a, b)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, nil
		}
		return strings.Fields(out), err
	}
	changes := func(from, to string) ([]string, error) {
		out, err := git("diff", "--no-renames", "--name-only", "-z", from, to)
		return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), err
	}
	started := tip
	if since != "" {
		// tip rebased off since starts where the two part.
		bases, err := mergeBases(since, tip)
		if err != nil {
			return none, err
		}
		if len(bases) == 0 {
			return landedSeen{through: baseTip}, nil
		}
		since = bases[0]
		started = since
	}
	forks, err := mergeBases(started, baseTip)
	if err != nil {
		return none, err
	}
	if len(forks) == 0 {
		return landedSeen{through: baseTip}, nil
	}
	fork := forks[0]
	work := fork
	if since != "" {
		work = since
	}
	paths, err := changes(work, tip)
	if err != nil {
		return none, err
	}
	if len(paths) == 0 {
		return landedSeen{through: baseTip, landed: since == ""}, nil
	}
	guarded := false
	if since != "" {
		before, changesErr := changes(fork, since)
		if changesErr != nil {
			return none, changesErr
		}
		guarded = len(forks) > 1 || slices.ContainsFunc(paths, func(p string) bool { return slices.Contains(before, p) })
		if guarded {
			paths = append(paths, before...)
		}
	}
	// A base branch rewritten since then starts over at the fork.
	if seen.through != "" {
		if _, ancestorErr := git("merge-base", "--is-ancestor", seen.through, baseTip); ancestorErr != nil {
			seen = none
		}
	}
	if seen.through == "" {
		seen.through = fork
	}
	args := []string{"log", "--first-parent", "--reverse", "--format=%H %T", seen.through + ".." + baseTip}
	if len(paths) <= landedPathLimit {
		// A squash after a rename may touch only the new path. Limit the
		// walk to the original paths only if none disappeared since the fork.
		removed, logErr := git(append([]string{"log", "--first-parent", "--no-renames", "--diff-filter=D", "-1", "--format=%H", fork + ".." + baseTip, "--"}, paths...)...)
		if logErr != nil {
			return none, logErr
		}
		if removed == "" {
			args = append(append(args, "--"), paths...)
		}
	}
	commits, err := git(args...)
	if err != nil {
		return none, err
	}
	// A commit from before the base branch merged part of since's history
	// never had that part, which nothing here would tell from its undo.
	var after map[string]bool
	if since != "" && commits != "" {
		descends, listErr := git("rev-list", "--ancestry-path", fork+".."+baseTip)
		if listErr != nil {
			return none, listErr
		}
		after = make(map[string]bool)
		for _, commit := range strings.Fields(descends) {
			after[commit] = true
		}
	}
	baseTree, err := git("rev-parse", baseTip+"^{tree}")
	if err != nil {
		return none, err
	}
	// The merges are written to a store of their own, so the repository
	// keeps none of them.
	scratch, err := os.MkdirTemp("", "cloudfield-landed-")
	if err != nil {
		return none, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	objects, err := filepath.Abs(filepath.Join(repo, "objects"))
	if err != nil {
		return none, err
	}
	// An alternates file, not GIT_ALTERNATE_OBJECT_DIRECTORIES, which git
	// splits on ':', a character a data directory may hold.
	if err = os.Mkdir(filepath.Join(scratch, "info"), 0o700); err != nil {
		return none, err
	}
	if err = os.WriteFile(filepath.Join(scratch, "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return none, err
	}
	env = append(env, "GIT_OBJECT_DIRECTORY="+scratch)
	unchanged := func(commit, tree, by string) (bool, error) {
		merged, mergeErr := git("merge-tree", "--write-tree", "--no-messages", commit, by)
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
		if since == "" {
			return unchanged(commit, tree, tip)
		}
		// The same files as a child of since make since the merge base;
		// merge-tree takes one only from Git 2.40.
		onto, commitErr := git("-c", "user.name=Cloudfield", "-c", "user.email=cloudfield@localhost", "commit-tree", tree, "-p", since, "-m", "landed")
		if commitErr != nil {
			return false, commitErr
		}
		return unchanged(onto, tree, tip)
	}
	// try reports whether commit holds the work, and then or before it that
	// of since where that has to come first.
	try := func(commit, tree string, proven bool) (held, nowProven bool, err error) {
		if guarded && !proven {
			if proven, err = unchanged(commit, tree, since); err != nil {
				return false, false, err
			}
		}
		held, err = holds(commit, tree)
		return held, proven, err
	}
	// Work merged a moment ago is in the newest commit, the last the walk
	// would reach. It may hold the work with only an earlier commit to prove
	// that since's came first.
	tipHeld, tipProven, err := try(baseTip, baseTree, seen.proven)
	seen.landed = tipHeld && (tipProven || !guarded)
	for _, line := range strings.Split(commits, "\n") {
		commit, tree, ok := strings.Cut(line, " ")
		if seen.landed || err != nil {
			break
		}
		if !ok || commit == baseTip || after != nil && !after[commit] {
			continue
		}
		var held, proven bool
		if held, proven, err = try(commit, tree, seen.proven); err == nil {
			seen.through, seen.proven = commit, proven
			seen.landed = (held || tipHeld) && (proven || !guarded)
		}
	}
	switch {
	case seen.landed, errors.Is(err, errNoMergeTree):
		seen.through = baseTip
		return seen, nil
	case err != nil:
		return seen, err
	}
	return landedSeen{through: baseTip, proven: seen.proven || tipProven}, nil
}
