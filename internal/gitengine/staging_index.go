package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// stepContext starts the steps of staging a snapshot under ctx, each with
// limit when it is set.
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

// stagedEntry is the mode and object id an index stages at a path.
type stagedEntry struct{ mode, id string }

// stagedRecord is one path an index stages, with the entry of its last
// stage.
type stagedRecord struct {
	path  string
	entry stagedEntry
}

// stagedListing reads `git ls-files -z -s` one path at a time.
type stagedListing struct {
	r      *bufio.Reader
	ahead  *stagedRecord
	stderr bytes.Buffer
}

func (l *stagedListing) read() (*stagedRecord, error) {
	line, err := l.r.ReadString(0)
	if errors.Is(err, io.EOF) && line == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: read staging index entry: %w", err)
	}
	meta, path, ok := strings.Cut(strings.TrimSuffix(line, "\x00"), "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != 3 {
		return nil, fmt.Errorf("gitengine: malformed staging index entry %q", line)
	}
	return &stagedRecord{path: path, entry: stagedEntry{mode: fields[0], id: fields[1]}}, nil
}

// next is the next path, or nil after the last.
func (l *stagedListing) next() (*stagedRecord, error) {
	current := l.ahead
	if current == nil {
		var err error
		if current, err = l.read(); current == nil || err != nil {
			return nil, err
		}
	}
	for {
		var err error
		if l.ahead, err = l.read(); err != nil {
			return nil, err
		}
		if l.ahead == nil || l.ahead.path != current.path {
			return current, nil
		}
		current = l.ahead
	}
}

// indexChanges calls visit for each path whose entry differs between base
// and index, the two of a store that keptIndex returns, with nil for the
// one that stages none. It merges the two sorted listings as git writes
// them, so it holds two entries at a time, not either index.
func (e *Engine) indexChanges(ctx context.Context, store, base, index string, visit func(path string, was, now *stagedEntry) error) (err error) {
	baseInfo, err := os.Stat(base)
	if err != nil {
		return err
	}
	indexInfo, err := os.Stat(index)
	if err != nil || os.SameFile(baseInfo, indexInfo) {
		return err
	}
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var listings [2]*stagedListing
	for i, file := range []string{base, index} {
		cmd, cmdErr := e.repoCommand(listCtx, store, "-C", store, "-c", "safe.directory=*", "-c", "core.quotePath=false", "ls-files", "-z", "-s")
		if cmdErr != nil {
			return cmdErr
		}
		cmd.Env = append(e.gitEnv(), "GIT_INDEX_FILE="+file)
		listing := &stagedListing{}
		cmd.Stderr = &listing.stderr
		stdout, pipeErr := cmd.StdoutPipe()
		if pipeErr != nil {
			return pipeErr
		}
		if err = cmd.Start(); err != nil {
			return fmt.Errorf("gitengine: list staging index %s: %w", file, err)
		}
		listing.r = bufio.NewReader(stdout)
		listings[i] = listing
		defer func() {
			if err != nil {
				cancel()
			}
			if waitErr := cmd.Wait(); err == nil && waitErr != nil {
				err = fmt.Errorf("gitengine: list staging index %s: %w: %s", file, waitErr, strings.TrimSpace(listing.stderr.String()))
			}
		}()
	}
	was, err := listings[0].next()
	if err != nil {
		return err
	}
	now, err := listings[1].next()
	if err != nil {
		return err
	}
	for was != nil || now != nil {
		if err = ctx.Err(); err != nil {
			return err
		}
		switch {
		case now == nil || was != nil && was.path < now.path:
			if err = visit(was.path, &was.entry, nil); err == nil {
				was, err = listings[0].next()
			}
		case was == nil || now.path < was.path:
			if err = visit(now.path, nil, &now.entry); err == nil {
				now, err = listings[1].next()
			}
		default:
			if was.entry != now.entry {
				err = visit(now.path, &was.entry, &now.entry)
			}
			if err == nil {
				was, err = listings[0].next()
			}
			if err == nil {
				now, err = listings[1].next()
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// underAny reports whether path is one of dirs or inside one.
func underAny(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool {
		return path == dir || strings.HasPrefix(path, dir+"/")
	})
}

// resumeIndex returns the regular files index stages and base does not,
// with their blob ids: content a failed attempt staged, which the
// preflight no longer lists. It first puts back what base stages where a
// failed attempt's git add -A removed it, and every path inside a linked
// worktree as base has it, since git add -A from base would leave both
// alone: a tracked file an ignore rule names, restored after its removal
// was staged, stays tracked, and a linked worktree's files stay out.
func (e *Engine) resumeIndex(ctx context.Context, checkout, store, base, index string) ([]treeEntry, error) {
	worktrees, err := e.linkedWorktreeDirs(checkout)
	if err != nil {
		return nil, err
	}
	var staged []treeEntry
	var restore []byte
	err = e.indexChanges(ctx, store, base, index, func(path string, was, now *stagedEntry) error {
		switch {
		case underAny(path, worktrees) && was == nil:
			restore = fmt.Appendf(restore, "0 %s\t%s\x00", now.id, path)
		case underAny(path, worktrees) || now == nil:
			restore = fmt.Appendf(restore, "%s %s\t%s\x00", was.mode, was.id, path)
		case now.mode == "100644" || now.mode == "100755":
			staged = append(staged, treeEntry{path: path, id: now.id})
		}
		return nil
	})
	if err != nil || len(restore) == 0 {
		return staged, err
	}
	// --index-info replaces a path's file or directory entries with the one
	// it writes, and removes a path given mode 0.
	if _, err = e.gitInput(ctx, store, append(e.gitEnv(), "GIT_INDEX_FILE="+index), restore, "update-index", "-z", "--index-info"); err != nil {
		return nil, err
	}
	return staged, nil
}

// blobSizes sets the size of each entry's blob in store.
func (e *Engine) blobSizes(ctx context.Context, store string, entries []treeEntry) error {
	var ids strings.Builder
	for _, entry := range entries {
		ids.WriteString(entry.id + "\n")
	}
	sizes, err := e.gitInput(ctx, store, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return err
	}
	lines := strings.Split(sizes, "\n")
	if len(lines) != len(entries) {
		return fmt.Errorf("gitengine: sizes of the staged blobs of %s: %d of %d", store, len(lines), len(entries))
	}
	for i := range entries {
		if entries[i].size, err = strconv.ParseUint(lines[i], 10, 64); err != nil {
			return fmt.Errorf("gitengine: size of staged blob %s: %q", entries[i].id, lines[i])
		}
	}
	return nil
}

// dropIgnored takes out of index each path that base did not stage and an
// ignore rule now leaves out, such as a file a failed attempt staged before
// .gitignore named it: git add -A keeps a path once it is staged, and would
// not have added it to base. A path under what is no longer a directory,
// which check-ignore refuses, is left to git add -A, which removes it.
func (e *Engine) dropIgnored(ctx context.Context, checkout, store, base, index string) error {
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var added []byte
	err = e.indexChanges(ctx, store, base, index, func(path string, was, _ *stagedEntry) error {
		// check-ignore reads each path as a pathspec; ./ keeps a name such
		// as :(literal)x from parsing as magic.
		if was == nil && !underNonDirectory(root, path) {
			added = append(append(added, "./"+path...), 0)
		}
		return nil
	})
	if err != nil || len(added) == 0 {
		return err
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
