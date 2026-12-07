package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// stageBatchFiles and stageBatchBytes bound one batch of stageBatches.
const (
	stageBatchFiles = 1000
	stageBatchBytes = 16 << 20
)

// stepContext starts the steps of a snapshot under ctx, each with limit
// when it is set. A wait that no step bounds, such as the copy of a VM
// snapshot's objects, runs under ctx.
type stepContext struct {
	ctx   context.Context
	limit time.Duration
}

// steps gives each step under ctx the engine's snapshot step.
func (e *Engine) steps(ctx context.Context) stepContext {
	return stepContext{ctx: ctx, limit: e.snapshotStep}
}

// sameContext runs every step under ctx, for a caller whose deadline bounds
// the whole capture.
func sameContext(ctx context.Context) stepContext {
	return stepContext{ctx: ctx}
}

// start starts one step: its context and the cancel that ends it.
func (step stepContext) start() (context.Context, context.CancelFunc) {
	if step.limit == 0 {
		return step.ctx, func() {}
	}
	return context.WithTimeout(step.ctx, step.limit)
}

// sequence returns next, which ends the step before and starts another,
// and end, which ends the last one.
func (step stepContext) sequence() (next func() context.Context, end func()) {
	cancel := context.CancelFunc(func() {})
	next = func() context.Context {
		cancel()
		var ctx context.Context
		ctx, cancel = step.start()
		return ctx
	}
	return next, func() { cancel() }
}

// stageBatches stages files into index with git update-index, at most
// stageBatchFiles files or stageBatchBytes bytes a batch, a larger file
// alone. Each batch is a step that writes the index as it ends, so what it
// staged stays for a later attempt when a later step fails. A batch git
// refuses, as for a path that changed kind since the listing, is left to
// git add -A; one cut short by its step ends the attempt.
func (e *Engine) stageBatches(step stepContext, checkout, index string, files []treeEntry) error {
	if len(files) == 0 {
		return nil
	}
	next, end := step.sequence()
	defer end()
	gitDir := filepath.Dir(index)
	call, err := e.worktreeGit(next(), checkout, gitDir, index, filepath.Join(gitDir, "objects"))
	if err != nil {
		return err
	}
	for len(files) > 0 {
		var input []byte
		n, size := 0, uint64(0)
		for n < len(files) && n < stageBatchFiles && (n == 0 || size+files[n].size <= stageBatchBytes) {
			size += files[n].size
			input = append(append(input, files[n].path...), 0)
			n++
		}
		files = files[n:]
		ctx := next()
		if _, _, err = e.runGitWith(ctx, call, input, 0, "update-index", "--add", "--remove", "--ignore-skip-worktree-entries", "-z", "--stdin"); err != nil && ctx.Err() != nil {
			return err
		}
	}
	return nil
}

// keptIndex is scratchIndex for the run's store, and base, a link to the
// index as the last attempt that ended left it. Git replaces an index by
// renaming a new file over it, so base keeps that state while a failed
// attempt's staging stays in the index. An index seeded again starts a new
// base.
func (e *Engine) keptIndex(ctx context.Context, store, checkout string, run domain.RunID) (index, base string, err error) {
	base = filepath.Join(store, "index.base")
	if _, statErr := os.Lstat(filepath.Join(store, "index")); errors.Is(statErr, os.ErrNotExist) {
		if err = os.Remove(base); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", "", fmt.Errorf("gitengine: reset the staging index of session %s: %w", run, err)
		}
	}
	if index, err = e.scratchIndex(ctx, store, checkout, run); err != nil {
		return "", "", err
	}
	if _, statErr := os.Lstat(base); statErr == nil {
		return index, base, nil
	}
	// A checkout without an index seeds none.
	if _, statErr := os.Lstat(index); errors.Is(statErr, os.ErrNotExist) {
		_, _, err = e.gitBareBoundedEnv(ctx, store, append(e.gitEnv(), "GIT_INDEX_FILE="+index), 0, "read-tree", "--empty")
	}
	if err == nil {
		err = os.Link(index, base)
	}
	if err != nil {
		return "", "", fmt.Errorf("gitengine: keep the staging index of session %s: %w", run, err)
	}
	return index, base, nil
}

// clearStaleLocks removes the lock files a git killed at its step's end,
// or by a stop, left in store: the staging index's, those of the
// refs/aether refs, and packed-refs.lock, which deleting a ref takes. Only
// a holder of the run's snapshot lock, as the caller is, takes any of them.
func clearStaleLocks(ctx context.Context, store string) error {
	for _, name := range []string{"index.lock", "packed-refs.lock"} {
		if err := os.Remove(filepath.Join(store, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("gitengine: clear a stale lock of %s: %w", store, err)
		}
	}
	err := filepath.WalkDir(filepath.Join(store, "refs", "aether"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".lock") {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: clear the stale ref locks of %s: %w", store, err)
	}
	return nil
}

// stagedEntry is the mode and object id an index stages at a path.
type stagedEntry struct{ mode, id string }

// indexEntries is each path index stages, with its mode and object id.
func (e *Engine) indexEntries(ctx context.Context, store, index string) (map[string]stagedEntry, error) {
	out, _, err := e.gitBareBoundedEnv(ctx, store, append(e.gitEnv(), "GIT_INDEX_FILE="+index), -1, "ls-files", "-z", "-s")
	if err != nil {
		return nil, err
	}
	entries := make(map[string]stagedEntry)
	for record := range strings.SplitSeq(out, "\x00") {
		meta, path, ok := strings.Cut(record, "\t")
		if fields := strings.Fields(meta); ok && len(fields) == 3 {
			entries[path] = stagedEntry{mode: fields[0], id: fields[1]}
		}
	}
	return entries, nil
}

// changedSince is the entries of base and of index, the two of a store
// that keptIndex returns; none when index is still base.
func (e *Engine) changedSince(ctx context.Context, store, base, index string) (was, now map[string]stagedEntry, err error) {
	baseInfo, err := os.Stat(base)
	if err != nil {
		return nil, nil, err
	}
	indexInfo, err := os.Stat(index)
	if err != nil || os.SameFile(baseInfo, indexInfo) {
		return nil, nil, err
	}
	if was, err = e.indexEntries(ctx, store, base); err != nil {
		return nil, nil, err
	}
	now, err = e.indexEntries(ctx, store, index)
	return was, now, err
}

// stagedSince is the regular files index stages and base does not, with
// their blob ids and sizes: content a failed attempt staged, which the
// preflight no longer lists.
func (e *Engine) stagedSince(ctx context.Context, store, base, index string) ([]treeEntry, error) {
	was, now, err := e.changedSince(ctx, store, base, index)
	if err != nil {
		return nil, err
	}
	var staged []treeEntry
	var ids strings.Builder
	for path, entry := range now {
		if entry.mode != "100644" && entry.mode != "100755" || was[path] == entry {
			continue
		}
		staged = append(staged, treeEntry{path: path, id: entry.id})
		ids.WriteString(entry.id + "\n")
	}
	if len(staged) == 0 {
		return nil, nil
	}
	sizes, err := e.gitInput(ctx, store, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(sizes, "\n")
	if len(lines) != len(staged) {
		return nil, fmt.Errorf("gitengine: sizes of the staged blobs of %s: %d of %d", store, len(lines), len(staged))
	}
	for i := range staged {
		if staged[i].size, err = strconv.ParseUint(lines[i], 10, 64); err != nil {
			return nil, fmt.Errorf("gitengine: size of staged blob %s: %q", staged[i].id, lines[i])
		}
	}
	return staged, nil
}

// dropIgnored takes out of index each path that base did not stage and an
// ignore rule now leaves out, such as a file a failed attempt staged before
// .gitignore named it: git add -A keeps a path once it is staged, and would
// not have added it to base. A path under what is no longer a directory,
// which check-ignore refuses, is left to git add -A, which removes it.
func (e *Engine) dropIgnored(ctx context.Context, checkout, store, base, index string) error {
	was, now, err := e.changedSince(ctx, store, base, index)
	if err != nil {
		return err
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var added []byte
	for path := range now {
		if err = ctx.Err(); err != nil {
			return err
		}
		// check-ignore reads each path as a pathspec; ./ keeps a name such
		// as :(literal)x from parsing as magic.
		if _, ok := was[path]; !ok && !underNonDirectory(root, path) {
			added = append(append(added, "./"+path...), 0)
		}
	}
	if len(added) == 0 {
		return nil
	}
	call, err := e.worktreeGit(ctx, checkout, store, index, filepath.Join(store, "objects"))
	if err != nil {
		return err
	}
	ignored, _, err := e.runGitWith(ctx, call, added, -1, "check-ignore", "--no-index", "-z", "--stdin")
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	if err != nil || ignored == "" {
		return err
	}
	var remove []byte
	for path := range strings.SplitSeq(strings.TrimSuffix(ignored, "\x00"), "\x00") {
		remove = append(append(remove, strings.TrimPrefix(path, "./")...), 0)
	}
	_, _, err = e.runGitWith(ctx, call, remove, 0, "update-index", "--force-remove", "-z", "--stdin")
	return err
}

// lackedEntries sums the sizes of the distinct blobs of entries that held's
// repository lacks, and returns those entries.
func (e *Engine) lackedEntries(ctx context.Context, held heldContent, entries []treeEntry) (uint64, []treeEntry, error) {
	if len(entries) == 0 {
		return 0, nil, nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.id)
	}
	missing, err := e.lacked(ctx, held, ids)
	if err != nil {
		return 0, nil, err
	}
	var need uint64
	var found []treeEntry
	for _, entry := range entries {
		if missing[entry.id] {
			delete(missing, entry.id)
			need += entry.size
			found = append(found, entry)
		}
	}
	return need, found, nil
}
