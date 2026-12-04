package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	// compactLoose is how many loose objects make a repository worth
	// compacting, git's gc.auto default. One pack takes at most
	// compactBatch of them and compactBatchBytes of their files, so that it
	// fits compactBudget: on an 8-CPU host at load 1.8 to 5, 10,000 small
	// objects took 3.5 s to pack and index, and 32 MiB of random data 2.4
	// to 2.6 s; 20,000 small objects took 11.4 s.
	compactLoose      = 6700
	compactBatch      = 10000
	compactBatchBytes = 32 << 20
	// compactBudget bounds what compaction adds to a server start, and
	// compactInterval how often a start compacts at all.
	compactBudget   = 10 * time.Second
	compactInterval = 24 * time.Hour
	// compactStamp, in ReposDir, holds the time of the last compaction;
	// compactScratch prefixes the directories there that a compaction
	// builds its packs in.
	compactStamp   = ".compacted"
	compactScratch = ".compact-"
)

// CompactWorkspaceRepos packs loose objects that writes left in the
// repositories of workspaces, as gitEnv turns off the gc a fetch or push
// would start. The server calls it at start, before anything that clones
// or writes a workspace repository runs, so it takes no lock.
//
// It runs at most once per compactInterval, by the stamp it writes after a
// run; a missing, unreadable or future stamp means it runs. Each repository
// with compactLoose or more loose objects gets one pack, most loose objects
// first, as their clones gain the most. The run stops at
// compactBudget, leaving no partial pack. What does not fit, and every
// repository's remaining loose objects, wait for a later day's start. It
// deletes no object.
func (e *Engine) CompactWorkspaceRepos(ctx context.Context, workspaces []domain.WorkspaceID) {
	if scratches, err := filepath.Glob(filepath.Join(e.cfg.ReposDir, compactScratch+"*")); err == nil {
		for _, scratch := range scratches {
			if removeErr := os.RemoveAll(scratch); removeErr != nil {
				slog.Warn("gitengine: remove an earlier compaction's scratch directory", "path", scratch, "error", removeErr)
			}
		}
	}
	stamp := filepath.Join(e.cfg.ReposDir, compactStamp)
	if data, err := os.ReadFile(stamp); err == nil {
		last, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
		if since := time.Since(last); parseErr == nil && since >= 0 && since < compactInterval {
			return
		}
	}
	budget, cancel := context.WithTimeout(ctx, e.compactBudget)
	defer cancel()
	type batch struct {
		ws    domain.WorkspaceID
		repo  string
		ids   []string
		loose int
	}
	var batches []batch
	for _, ws := range workspaces {
		repo, err := e.existingRepoPath(ws)
		if err != nil {
			slog.Warn("gitengine: compaction of a workspace repository skipped", "workspace", string(ws), "error", err)
			continue
		}
		ids, loose, err := looseObjectIDs(budget, repo, compactBatch, e.compactBatchBytes)
		if err != nil {
			slog.Warn("gitengine: compaction of a workspace repository skipped", "workspace", string(ws), "error", err)
			continue
		}
		if loose >= compactLoose {
			batches = append(batches, batch{ws: ws, repo: repo, ids: ids, loose: loose})
		}
	}
	slices.SortStableFunc(batches, func(a, b batch) int { return b.loose - a.loose })
	for i, b := range batches {
		if budget.Err() != nil {
			slog.Warn("gitengine: the start's compaction time is spent; a later day's start compacts the rest",
				"budget", e.compactBudget, "skipped", len(batches)-i)
			break
		}
		if err := e.packLoose(budget, b.repo, b.ids); err != nil {
			slog.Warn("gitengine: compaction of a workspace repository stopped; a later day's start retries it",
				"workspace", string(b.ws), "error", err)
		}
	}
	if err := os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		slog.Warn("gitengine: record the compaction; the next start compacts again", "error", err)
	}
}

// packLoose packs ids into one pack without deltas, which is fast, and
// deletes their loose copies, but no directory. The pack and its index
// are built in a scratch directory and moved in only when complete, so a
// run that stops leaves nothing in the repository.
func (e *Engine) packLoose(ctx context.Context, repo string, ids []string) error {
	scratch, err := os.MkdirTemp(e.cfg.ReposDir, compactScratch)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	pack := filepath.Join(scratch, "pack.pack")
	out, err := os.Create(pack)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*", "pack-objects", "--quiet", "--window=0", "--stdout")
	cmd.Env = e.gitEnv()
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	cmd.Stdout = out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := runInProcessGroup(cmd)
	if closeErr := out.Close(); runErr == nil {
		runErr = closeErr
	}
	if runErr != nil {
		return fmt.Errorf("gitengine: compact workspace repository: git pack-objects: %w: %s", runErr, strings.TrimSpace(stderr.String()))
	}
	name, err := e.git(ctx, repo, "index-pack", "-o", filepath.Join(scratch, "pack.idx"), pack)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	if !validObjectID(name) {
		return fmt.Errorf("gitengine: compact workspace repository: index-pack named the pack %q", name)
	}
	// git finds a pack by its index, so the index goes in last.
	for _, ext := range []string{".pack", ".rev", ".idx"} {
		renameErr := os.Rename(filepath.Join(scratch, "pack"+ext), filepath.Join(repo, "objects", "pack", "pack-"+name+ext))
		if renameErr != nil && (ext != ".rev" || !errors.Is(renameErr, fs.ErrNotExist)) {
			return fmt.Errorf("gitengine: compact workspace repository: %w", renameErr)
		}
	}
	for _, id := range ids {
		if removeErr := os.Remove(filepath.Join(repo, "objects", id[:2], id[2:])); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: compact workspace repository: %w", removeErr)
		}
	}
	return nil
}

// looseObjectIDs counts repo's loose objects whose files take at most
// maxBytes, and lists the first of them, up to limit objects and maxBytes
// of their files. A larger one would not fit one compaction, so it stays
// loose rather than make every start fail on it.
func looseObjectIDs(ctx context.Context, repo string, limit int, maxBytes int64) (ids []string, loose int, err error) {
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return nil, 0, fmt.Errorf("gitengine: list loose objects: %w", err)
	}
	var size int64
	full := false
	for _, dir := range dirs {
		if name := dir.Name(); dir.IsDir() && len(name) == 2 {
			if err = ctx.Err(); err != nil {
				return nil, 0, err
			}
			files, readErr := os.ReadDir(filepath.Join(objects, name))
			if readErr != nil {
				return nil, 0, fmt.Errorf("gitengine: list loose objects: %w", readErr)
			}
			for _, file := range files {
				id := name + file.Name()
				if !validObjectID(id) {
					continue
				}
				info, infoErr := file.Info()
				if infoErr != nil {
					return nil, 0, fmt.Errorf("gitengine: list loose objects: %w", infoErr)
				}
				if info.Size() > maxBytes {
					continue
				}
				loose++
				if full {
					continue
				}
				if size+info.Size() > maxBytes {
					full = true
					continue
				}
				ids, size = append(ids, id), size+info.Size()
				full = len(ids) == limit
			}
		}
	}
	return ids, loose, nil
}
