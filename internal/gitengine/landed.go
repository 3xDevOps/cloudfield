package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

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

// Landed reports whether branch base of ws holds the work of commit tip:
// tip is in its history, merging tip into
// one of its commits changes nothing, which is how a squash, a rebase or a
// merge queue lands it, or one of its commits names every commit of tip and
// holds most of its changed lines, which is how a squash of commits added
// after tip lands it. It reads the server's repository only, so it knows what the
// last mirror refresh or push brought. A repository, branch or commit the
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
	if err != nil && ctx.Err() != nil {
		return false, nil
	}
	return landed, err
}

var prSuffix = regexp.MustCompile(` \(#[0-9]+\)$`)

// landedLinesMin is how many of tip's changed lines a commit that names
// its work must hold; a line counts with landedLineChars letters or digits.
const (
	landedLinesMin  = 3
	landedLineChars = 4
)

// namesWork reports whether a first-parent commit in commits, made no
// earlier than tip, names every commit of fork..tip, changes every one of
// paths, the files tip changed, and adds or removes at least half and at
// least landedLinesMin of the lines tip does. A commit names another with
// its subject: as a line, a "* " item of a squash's list, or a title ending
// in a pull request number. Its time keeps out work committed after a
// squash under a subject the squash lists; the lines keep out an unrelated
// commit that reuses a subject, while a squash whose pull request rewrote
// some of tip's lines after it still holds.
func (e *Engine) namesWork(ctx context.Context, repo, fork, tip, commits string, paths, pathspec []string) (bool, error) {
	out, err := e.git(ctx, repo, "log", "-1", "--format=%ct", tip)
	if err != nil {
		return false, err
	}
	tipTime, err := strconv.ParseInt(out, 10, 64)
	if err != nil {
		return false, err
	}
	out, err = e.git(ctx, repo, "log", "--no-merges", "--format=%s", fork+".."+tip)
	if err != nil {
		return false, err
	}
	subjects := slices.DeleteFunc(strings.Split(out, "\n"), func(s string) bool { return strings.TrimSpace(s) == "" })
	if len(subjects) == 0 {
		return false, nil
	}
	out, err = e.git(ctx, repo, append([]string{"log", "--first-parent", "-z", "--format=%H %ct%n%B", commits}, pathspec...)...)
	if err != nil || out == "" {
		return false, err
	}
	var want map[string]bool
	for _, entry := range strings.Split(out, "\x00") {
		head, message, _ := strings.Cut(entry, "\n")
		commit, at, _ := strings.Cut(head, " ")
		if made, err := strconv.ParseInt(at, 10, 64); err != nil || made < tipTime {
			continue
		}
		lines := map[string]bool{}
		for _, line := range strings.Split(message, "\n") {
			line = strings.TrimSpace(line)
			lines[line] = true
			lines[strings.TrimPrefix(line, "* ")] = true
			lines[prSuffix.ReplaceAllString(line, "")] = true
		}
		if slices.ContainsFunc(subjects, func(s string) bool { return !lines[s] }) {
			continue
		}
		touched, err := e.git(ctx, repo, "diff-tree", "-r", "--no-renames", "--name-only", "-z", commit+"^", commit)
		if err != nil {
			return false, err
		}
		held := map[string]bool{}
		for _, path := range strings.Split(touched, "\x00") {
			held[path] = true
		}
		if slices.ContainsFunc(paths, func(p string) bool { return !held[p] }) {
			continue
		}
		if want == nil {
			if want, err = e.changedLines(ctx, repo, fork, tip, paths); err != nil {
				return false, err
			}
		}
		got, err := e.changedLines(ctx, repo, commit+"^", commit, paths)
		if err != nil {
			return false, err
		}
		kept := 0
		for line := range want {
			if got[line] {
				kept++
			}
		}
		if kept >= landedLinesMin && 2*kept >= len(want) {
			return true, nil
		}
	}
	return false, nil
}

// changedLines is the set of lines from..to adds or removes in paths, each
// with its sign and without surrounding space; a line with fewer than
// landedLineChars letters or digits is left out.
func (e *Engine) changedLines(ctx context.Context, repo, from, to string, paths []string) (map[string]bool, error) {
	args := []string{"diff", "--no-renames", "--no-color", "--no-ext-diff", "--unified=0", from, to}
	if len(paths) <= landedPathLimit {
		args = append(append(args, "--"), paths...)
	}
	out, err := e.git(ctx, repo, args...)
	if err != nil {
		return nil, err
	}
	lines := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "+++ b/") || strings.HasPrefix(line, "--- a/") || strings.HasSuffix(line, " /dev/null") || len(line) < 2 || line[0] != '+' && line[0] != '-' {
			continue
		}
		body := strings.TrimSpace(line[1:])
		chars := 0
		for _, r := range body {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				chars++
			}
		}
		if chars >= landedLineChars {
			lines[line[:1]+body] = true
		}
	}
	return lines, nil
}

// errNoMergeTree is Git before 2.38, which has no merge-tree --write-tree
// and so cannot tell a squash from unmerged work.
var errNoMergeTree = errors.New("gitengine: git merge-tree has no --write-tree")

// landedSince tries the tip of the base branch, then its commits after
// from, oldest first, and returns the last one it tried.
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
	// A base branch rewritten since from starts over at the fork.
	if from == "" || !e.isAncestorGit(ctx, repo, from, baseTip) {
		from = fork
	}
	// Only a commit that touches what tip changed can change the outcome.
	paths := strings.Split(strings.TrimSuffix(changed, "\x00"), "\x00")
	var pathspec []string
	if len(paths) <= landedPathLimit {
		pathspec = append([]string{"--"}, paths...)
	}
	named, err := e.namesWork(ctx, repo, fork, tip, from+".."+baseTip, paths, pathspec)
	if err != nil {
		return false, "", err
	}
	if named {
		return true, baseTip, nil
	}
	args := append([]string{"log", "--first-parent", "--reverse", "--format=%H %T", from + ".." + baseTip}, pathspec...)
	commits, err := e.git(ctx, repo, args...)
	if err != nil {
		return false, "", err
	}
	baseTree, err := e.git(ctx, repo, "rev-parse", baseTip+"^{tree}")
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
	env := append(e.gitEnv(), "GIT_OBJECT_DIRECTORY="+scratch)
	holds := func(commit, tree string) (bool, error) {
		merged, mergeErr := e.gitIn(ctx, repo, env, "merge-tree", "--write-tree", "--no-messages", commit, tip)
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
	// Work merged a moment ago is in the newest commit, the last the walk
	// would reach.
	through := from
	held, err := holds(baseTip, baseTree)
	for _, line := range strings.Split(commits, "\n") {
		commit, tree, ok := strings.Cut(line, " ")
		if held || err != nil {
			break
		}
		if !ok || commit == baseTip {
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
