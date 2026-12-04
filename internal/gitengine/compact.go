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
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	// compactLoose is how many loose objects make a repository worth
	// compacting, git's gc.auto default; compactBatch is the most one pack
	// takes, as in git maintenance's loose-objects task.
	compactLoose = 6700
	compactBatch = 50000
	// compactRepoLimit and compactBudget bound a server start: one
	// repository's compaction and all of them. Packing 50,000 loose objects
	// took 2 to 4 s on a loaded 8-CPU host.
	compactRepoLimit = 30 * time.Second
	compactBudget    = 2 * time.Minute
	// compactScratch prefixes the directories in ReposDir that a
	// compaction builds its packs in.
	compactScratch = ".compact-"
)

// CompactWorkspaceRepos packs the loose objects that writes left in the
// repositories of workspaces, as gitEnv turns off the gc a fetch or push
// would start. The server calls it at start, before anything that clones
// or writes a workspace repository runs, so it takes no lock.
//
// A repository with compactLoose or more loose objects gets packs of up to
// compactBatch of them, reachable or not, until fewer than compactLoose
// are left; that tail waits for the next start. Each repository gets at
// most compactRepoLimit and all of them compactBudget. What does not fit is
// logged and left for the next start. It deletes no object.
func (e *Engine) CompactWorkspaceRepos(ctx context.Context, workspaces []domain.WorkspaceID) {
	if scratches, err := filepath.Glob(filepath.Join(e.cfg.ReposDir, compactScratch+"*")); err == nil {
		for _, scratch := range scratches {
			if removeErr := os.RemoveAll(scratch); removeErr != nil {
				slog.Warn("gitengine: remove an earlier compaction's scratch directory", "path", scratch, "error", removeErr)
			}
		}
	}
	budget, cancel := context.WithTimeout(ctx, e.compactBudget)
	defer cancel()
	for i, ws := range workspaces {
		if budget.Err() != nil {
			slog.Warn("gitengine: the start's compaction time is spent; the next start compacts the rest",
				"budget", e.compactBudget, "skipped", len(workspaces)-i)
			return
		}
		repoCtx, cancelRepo := context.WithTimeout(budget, e.compactRepoLimit)
		packed, err := e.compactRepo(repoCtx, ws)
		cancelRepo()
		if err != nil {
			slog.Warn("gitengine: compaction of a workspace repository stopped; the next start retries it",
				"workspace", string(ws), "packed", packed, "error", err)
		}
	}
}

// compactRepo packs ws's loose objects in batches while at least
// compactLoose are left, and returns how many it packed.
func (e *Engine) compactRepo(ctx context.Context, ws domain.WorkspaceID) (int, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return 0, err
	}
	packed := 0
	for {
		ids, listErr := looseObjectIDs(ctx, repo, compactBatch)
		if listErr != nil || len(ids) < compactLoose {
			return packed, listErr
		}
		if err = e.packLoose(ctx, repo, ids); err != nil {
			return packed, err
		}
		packed += len(ids)
	}
}

// packLoose packs ids into one pack without deltas, which is fast, and
// deletes their loose copies. The pack and its index are built in a
// scratch directory and moved in only when complete, so a run that stops
// leaves nothing in the repository.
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
	if _, err = e.git(ctx, repo, "prune-packed", "--quiet"); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	return nil
}

// looseObjectIDs lists up to limit of repo's loose objects.
func looseObjectIDs(ctx context.Context, repo string, limit int) ([]string, error) {
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list loose objects: %w", err)
	}
	var ids []string
	for _, dir := range dirs {
		if name := dir.Name(); dir.IsDir() && len(name) == 2 {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			files, readErr := os.ReadDir(filepath.Join(objects, name))
			if readErr != nil {
				return nil, fmt.Errorf("gitengine: list loose objects: %w", readErr)
			}
			for _, file := range files {
				if id := name + file.Name(); validObjectID(id) {
					if ids = append(ids, id); len(ids) == limit {
						return ids, nil
					}
				}
			}
		}
	}
	return ids, nil
}
