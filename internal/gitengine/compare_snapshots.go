package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CompareSnapshots compares published run.diff trees from two sessions in
// the same repository, against their common effective base (commit or tree).
// Missing paths have insufficient evidence. Only merge-tree's unmerged
// paths are conflicts; overlapping base lines alone are a warning.
func (e *Engine) CompareSnapshots(ctx context.Context, a, b domain.RunID, base, leftTree, rightTree string, paths []string) (map[string]string, error) {
	if !validObjectID(base) || !validObjectID(leftTree) || !validObjectID(rightTree) || len(leftTree) != len(base) || len(rightTree) != len(base) {
		return nil, ErrInvalidObjectID
	}
	if len(paths) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	left, err := e.comparisonObjects(ctx, a, leftTree)
	if err != nil {
		return nil, err
	}
	right, err := e.comparisonObjects(ctx, b, rightTree)
	if err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp("", "cloudfield-compare-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	format := "sha1"
	if len(base) == 64 {
		format = "sha256"
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, scratch); err != nil {
		return nil, err
	}
	if _, err = borrowObjects(scratch, left, a); err != nil {
		return nil, err
	}
	if err = addAlternate(scratch, right); err != nil {
		return nil, err
	}
	view, err := e.repoView(scratch)
	if err != nil {
		return nil, err
	}
	call := gitCall{argv: []string{"-C", scratch}, view: view, env: append(e.gitEnv("user.name=Cloudfield", "user.email=cloudfield@localhost", "merge.renameLimit=200"),
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_LITERAL_PATHSPECS=1", "GIT_ATTR_NOSYSTEM=1")}
	// Even attributes written into a snapshot must not select a driver.
	empty, _, err := e.runGitWith(ctx, call, nil, 128, "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return nil, err
	}
	call.env = append(call.env, "GIT_ATTR_SOURCE="+strings.TrimSpace(empty))
	baseTree, _, err := e.runGitWith(ctx, call, nil, 128, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return nil, err
	}
	return e.compareTrees(ctx, call, strings.TrimSpace(baseTree), leftTree, rightTree, paths)
}

func (e *Engine) compareTrees(ctx context.Context, call gitCall, baseTree, leftTree, rightTree string, paths []string) (map[string]string, error) {
	risk := make(map[string]string)
	var blobs bytes.Buffer
	trees := []string{leftTree, rightTree}
	if leftTree == rightTree {
		trees = trees[:1]
	}
	type change struct{ kind, mode, oid string }
	var changes [2]map[string]change
	for i, tree := range trees {
		// merge-tree has no path filter. Bound the entire *change*, not
		// just the paths of interest, before Git inflates any file bodies.
		raw, over, err := e.runGitWith(ctx, call, nil, DefaultPatchBytes, "diff-tree", "-r", "-z", "--no-renames", "--no-abbrev", baseTree, tree, "--")
		if err != nil || over {
			return nil, err
		}
		changes[i] = make(map[string]change)
		for raw != "" {
			var header, path string
			header, raw, _ = strings.Cut(raw, "\x00")
			path, raw, _ = strings.Cut(raw, "\x00")
			fields := strings.Fields(strings.TrimPrefix(header, ":"))
			if len(fields) != 5 || path == "" {
				return nil, errors.New("gitengine: malformed raw snapshot diff")
			}
			changes[i][path] = change{fields[4], fields[1], fields[3]}
			for j, mode := range fields[:2] {
				if mode != "000000" && mode != "160000" {
					blobs.WriteString(fields[j+2])
					blobs.WriteByte('\n')
				}
			}
		}
	}
	if leftTree == rightTree {
		changes[1] = changes[0]
	}
	var modified []string
	pathBytes := 0
	for _, path := range paths {
		l, r := changes[0][path], changes[1][path]
		if l.kind == "" || r.kind == "" {
			continue
		}
		switch {
		case l == r:
			// A session may already have integrated its peer's work.
			risk[path] = "info"
		case l.kind != "M" || r.kind != "M":
			risk[path] = "warning"
		case pathBytes+len(path)+1 <= 64<<10 && len(modified) < 1024:
			modified = append(modified, path)
			pathBytes += len(path) + 1
		}
	}
	if leftTree == rightTree || len(risk)+len(modified) == 0 {
		return risk, nil
	}
	sizes, over, err := e.runGitWith(ctx, call, blobs.Bytes(), DefaultPatchBytes, "cat-file", "--batch-check=%(objectsize)")
	if err != nil || over {
		return risk, err
	}
	budget := countBytesCap
	for size := range strings.FieldsSeq(sizes) {
		n, parseErr := strconv.Atoi(size)
		if parseErr != nil || n < 0 || n > budget {
			return risk, nil
		}
		budget -= n
	}
	conflicts, err := e.snapshotConflicts(ctx, call, baseTree, leftTree, rightTree)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Unsupported merge-tree or another failure to verify still leaves
	// independent evidence from the two zero-context diffs.
	if err == nil {
		for _, path := range paths {
			if conflicts[path] && changes[0][path].kind != "" && changes[1][path].kind != "" {
				risk[path] = "conflict"
			}
		}
	}
	remaining := modified[:0]
	for _, path := range modified {
		if risk[path] == "" {
			remaining = append(remaining, path)
		}
	}
	if len(remaining) == 0 {
		return risk, nil
	}
	var sides [2]map[string][]baseSpan
	for i, tree := range trees {
		args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--unified=0", "--dst-prefix=b/", baseTree, tree, "--"}
		patch, cut, err := e.runGitWith(ctx, call, nil, DefaultPatchBytes, append(args, remaining...)...)
		if err != nil || cut {
			return risk, err
		}
		sides[i] = snapshotSpans(patch)
	}
	for _, path := range remaining {
		l, r := sides[0][path], sides[1][path]
		if len(l) == 0 || len(r) == 0 {
			continue
		}
		risk[path] = "info"
		for len(l) > 0 && len(r) > 0 {
			switch {
			case l[0].last < r[0].first:
				l = l[1:]
			case r[0].last < l[0].first:
				r = r[1:]
			default:
				risk[path] = "warning"
				l = nil
			}
		}
	}
	return risk, nil
}

// Use only the already checked objects that backed publication. Refreshing
// the reader here would scan the live checkout on another session's behalf.
// Refuse legacy stores still borrowing the checkout's own .git objects.
func (e *Engine) comparisonObjects(ctx context.Context, run domain.RunID, tree string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	objects := filepath.Join(store, "objects")
	if strings.ContainsAny(objects, "\r\n") {
		return "", ErrInvalidPath
	}
	alternate, err := os.ReadFile(filepath.Join(objects, "info", "alternates"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if len(alternate) != 0 && strings.TrimSuffix(string(alternate), "\n") != filepath.Join(store, checkoutReaderDir, "objects") {
		// VM and detached stores can borrow the workspace repository.
		repo, repoErr := e.borrowedRepo(store)
		if repoErr != nil {
			return "", repoErr
		}
		if repo == "" {
			return "", ErrSnapshotTreeMissing
		}
	}
	if _, err = os.Stat(objects); err != nil {
		return "", fmt.Errorf("%w: %w", ErrSnapshotTreeMissing, err)
	}
	recorded, err := e.snapshotRangeRecorded(ctx, store, tree)
	if err != nil {
		return "", err
	}
	if !recorded {
		return "", ErrSnapshotTreeMissing
	}
	if err = e.requireSnapshotTree(ctx, store, tree); err != nil {
		return "", err
	}
	return objects, nil
}

func (e *Engine) snapshotConflicts(ctx context.Context, call gitCall, base, left, right string) (map[string]bool, error) {
	// Give Git a common parent in scratch, including on versions with
	// --write-tree but without --merge-base. Walk no real session history.
	commits := [3]string{base, left, right}
	for i, tree := range commits {
		args := []string{"commit-tree", tree, "-m", "snapshot"}
		if i > 0 {
			args = append(args, "-p", commits[0])
		}
		id, _, err := e.runGitWith(ctx, call, nil, 128, args...)
		if err != nil {
			return nil, err
		}
		commits[i] = strings.TrimSpace(id)
	}
	// runGitWith discards stdout on exit 1, precisely where merge-tree
	// reports the paths. Keep that exit's output, never stderr messages.
	cmd := e.gitCommand(ctx, call.view, append(call.argv, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", commits[1], commits[2])...)
	cmd.Env = call.env
	out := &boundedBuffer{limit: DefaultPatchBytes}
	cmd.Stdout = out
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || out.over {
		return nil, err
	}
	tree, names, ok := strings.Cut(string(out.buf), "\x00")
	if !ok || !validObjectID(tree) {
		return nil, errors.New("gitengine: invalid merge-tree result")
	}
	conflicts := make(map[string]bool)
	for path := range strings.SplitSeq(names, "\x00") {
		if path != "" {
			conflicts[path] = true
		}
	}
	return conflicts, nil
}

// Odd coordinates mark the gap after a base line, even ones the lines
// themselves. Two insertions at the same gap therefore intersect.
type baseSpan struct{ first, last int }

func snapshotSpans(patch string) map[string][]baseSpan {
	out := make(map[string][]baseSpan)
	var path string
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			path = ""
		case path == "" && strings.HasPrefix(line, "+++ "):
			name := strings.TrimSuffix(line[4:], "\t")
			if strings.HasPrefix(name, `"`) {
				name, _ = strconv.Unquote(name)
			}
			path, _ = strings.CutPrefix(name, "b/")
		case path != "" && strings.HasPrefix(line, "@@ -"):
			old, _, _ := strings.Cut(line[4:], " ")
			start, count, many := strings.Cut(old, ",")
			first, _ := strconv.Atoi(start)
			n := 1
			if many {
				n, _ = strconv.Atoi(count)
			}
			span := baseSpan{2 * first, 2 * (first + n - 1)}
			if n == 0 {
				span = baseSpan{2*first + 1, 2*first + 1}
			}
			out[path] = append(out[path], span)
		}
	}
	return out
}
