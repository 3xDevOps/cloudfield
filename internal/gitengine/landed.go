package gitengine

import (
	"context"
	"errors"
	"os/exec"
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

type landedKey struct{ repo, base, tip string }

// landedSeen is how far along the base branch a tip was tried.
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
// When ctx ends first the answer is false and the next call goes on from
// where this one stopped.
func (e *Engine) Landed(ctx context.Context, ws domain.WorkspaceID, base, tip string) (bool, error) {
	ref, err := workspaceBranchRef(base)
	if err != nil || !isSHA(tip) {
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
	key := landedKey{repo: repo, base: base, tip: tip}
	seen := e.landed.get(key)
	if seen.landed || seen.through == baseTip {
		return seen.landed, nil
	}
	landed, through, err := e.landedSince(ctx, repo, baseTip, tip, seen.through)
	if through != "" {
		e.landed.put(key, landedSeen{through: through, landed: landed})
	}
	return landed, err
}

// landedSince tries the commits of the base branch after from, oldest
// first, and returns the last one it tried.
func (e *Engine) landedSince(ctx context.Context, repo, baseTip, tip, from string) (bool, string, error) {
	if e.isAncestorGit(ctx, repo, tip, baseTip) {
		return true, baseTip, nil
	}
	fork, err := e.git(ctx, repo, "merge-base", tip, baseTip)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return false, baseTip, nil
		}
		return false, "", err
	}
	changed, err := e.git(ctx, repo, "diff", "--no-renames", "--name-only", "-z", fork, tip)
	if err != nil {
		return false, "", err
	}
	if changed == "" {
		return true, baseTip, nil
	}
	paths := strings.Split(strings.TrimSuffix(changed, "\x00"), "\x00")
	// A base branch rewritten since from starts over at the fork.
	if from == "" || !e.isAncestorGit(ctx, repo, from, baseTip) {
		from = fork
	}
	// Only a commit that touches what tip changed can change the outcome.
	args := []string{"log", "--first-parent", "--reverse", "--format=%H %T", from + ".." + baseTip}
	if len(paths) <= landedPathLimit {
		args = append(append(args, "--"), paths...)
	}
	commits, err := e.git(ctx, repo, args...)
	if err != nil {
		return false, "", err
	}
	through := from
	for _, line := range strings.Split(commits, "\n") {
		commit, tree, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			return false, through, nil
		}
		// merge-tree writes only unreferenced objects, and none when the
		// merge changes nothing.
		merged, err := e.git(ctx, repo, "merge-tree", "--write-tree", "--no-messages", commit, tip)
		if err == nil && merged == tree {
			return true, baseTip, nil
		}
		if err != nil {
			var exit *exec.ExitError
			switch {
			case ctx.Err() != nil:
				return false, through, nil
			case !errors.As(err, &exit):
				return false, through, err
			case exit.ExitCode() == 129:
				// Git before 2.38 has no merge-tree --write-tree, so it
				// cannot tell a squash from unmerged work.
				return false, baseTip, nil
			case exit.ExitCode() != 1:
				return false, through, err
			}
		}
		through = commit
	}
	return false, baseTip, nil
}
