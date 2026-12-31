package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	// compactUnlinkChunk is how many loose files a compaction deletes
	// between looks at its deadline.
	compactUnlinkChunk = 500
	// compactBudget bounds what compaction adds to a server start, and
	// compactInterval how often a start compacts at all.
	compactBudget   = 10 * time.Second
	compactInterval = 24 * time.Hour
	// compactStamp, in ReposDir, holds the time of the last compaction;
	// compactScratch prefixes the directories there that a compaction
	// builds its packs in, and compactInstalling names the file in one
	// that records the pack it is moving into a repository.
	compactStamp      = ".compacted"
	compactScratch    = ".compact-"
	compactInstalling = "installing"
)

// CompactWorkspaceRepos packs loose objects that writes left in the
// repositories of workspaces, as gitEnv turns off the gc a fetch or push
// would start. The server calls it at start, before anything that clones
// or writes a workspace repository runs, so it takes no lock.
//
// It first finishes what a stopped earlier start left: a pack moved into a
// repository without its index is removed, and so is the scratch. It then
// runs at most once per compactInterval, by the stamp it writes before it
// packs anything; a missing, unreadable or future stamp means it runs.
// Repositories with compactLoose or more loose objects, counted without
// reading the files, each get one pack, most loose objects first, as their
// clones gain the most. The run stops at compactBudget, leaving no partial
// pack. What does not fit, and every repository's remaining loose objects,
// wait for a later day's start. It deletes no object.
func (e *Engine) CompactWorkspaceRepos(ctx context.Context, workspaces []domain.WorkspaceID) {
	reposDir, err := filepath.Abs(e.cfg.ReposDir)
	if err != nil {
		slog.Warn("gitengine: compaction skipped", "error", err)
		return
	}
	if scratches, listErr := filesIn(reposDir, func(name string) bool { return strings.HasPrefix(name, compactScratch) }); listErr == nil {
		for _, scratch := range scratches {
			if finishErr := finishCompactScratch(scratch); finishErr != nil {
				slog.Warn("gitengine: remove what an earlier compaction left", "path", scratch, "error", finishErr)
			}
		}
	}
	stamp := filepath.Join(reposDir, compactStamp)
	if data, readErr := os.ReadFile(stamp); readErr == nil {
		last, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
		if since := time.Since(last); parseErr == nil && since >= 0 && since < compactInterval {
			return
		}
	}
	// Recorded before anything is packed, so a start stopped during the run
	// does not run it again the same day.
	if err = writeFileAtomic(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n")); err != nil {
		slog.Warn("gitengine: compaction skipped: record its time", "error", err)
		return
	}
	budget, cancel := context.WithTimeout(ctx, e.compactBudget)
	defer cancel()
	type candidate struct {
		ws    domain.WorkspaceID
		repo  string
		loose int
	}
	var candidates []candidate
	for _, ws := range workspaces {
		if budget.Err() != nil {
			break
		}
		repo, repoErr := e.existingRepoPath(ws)
		if repoErr == nil {
			repo, repoErr = filepath.Abs(repo)
		}
		var loose int
		if repoErr == nil {
			loose, repoErr = countLooseObjects(budget, repo)
		}
		if repoErr != nil {
			if budget.Err() == nil {
				slog.Warn("gitengine: compaction of a workspace repository skipped", "workspace", string(ws), "error", repoErr)
			}
			continue
		}
		if loose >= compactLoose {
			candidates = append(candidates, candidate{ws: ws, repo: repo, loose: loose})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return b.loose - a.loose })
	for i, c := range candidates {
		if budget.Err() != nil {
			slog.Warn("gitengine: the start's compaction time is spent; a later day's start compacts the rest",
				"budget", e.compactBudget, "skipped", len(candidates)-i)
			return
		}
		ids, listErr := e.looseBatch(budget, c.repo, compactBatch, e.compactBatchBytes)
		if listErr == nil && len(ids) > 0 {
			listErr = e.packLoose(budget, reposDir, c.repo, ids)
		}
		if listErr != nil {
			slog.Warn("gitengine: compaction of a workspace repository stopped; a later day's start retries it",
				"workspace", string(c.ws), "error", listErr)
		}
	}
	if budget.Err() != nil {
		slog.Warn("gitengine: the start's compaction time is spent; a later day's start compacts the rest", "budget", e.compactBudget)
	}
}

// packLoose packs ids into one pack without deltas, which is fast, and
// deletes the loose files of the objects its index lists, but no
// directory. The pack and its index are built in a scratch directory and
// moved in only when complete, so a run that stops leaves nothing in the
// repository that the next start does not remove.
func (e *Engine) packLoose(ctx context.Context, reposDir, repo string, ids []string) error {
	scratch, err := os.MkdirTemp(reposDir, compactScratch)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	pack, idx := filepath.Join(scratch, "pack.pack"), filepath.Join(scratch, "pack.idx")
	out, err := os.Create(pack)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	runErr := e.runGroupGit(ctx, repo, strings.NewReader(strings.Join(ids, "\n")+"\n"), out, "pack-objects", "--quiet", "--window=0", "--stdout")
	if runErr == nil {
		runErr = out.Sync()
	}
	if closeErr := out.Close(); runErr == nil {
		runErr = closeErr
	}
	if runErr != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", runErr)
	}
	var name bytes.Buffer
	if err = e.runGroupGit(ctx, repo, nil, &name, "index-pack", "-o", idx, pack); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	packName := strings.TrimSpace(name.String())
	if !validObjectID(packName) {
		return fmt.Errorf("gitengine: compact workspace repository: index-pack named the pack %q", packName)
	}
	indexFile, err := os.Open(idx)
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	var listing bytes.Buffer
	err = e.runGroupGit(ctx, repo, indexFile, &listing, "show-index")
	_ = indexFile.Close()
	if err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	packed := make(map[string]bool, len(ids))
	for line := range strings.SplitSeq(listing.String(), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 {
			packed[fields[1]] = true
		}
	}
	// Loose files go only once the pack, its indexes and their names are
	// on disk.
	for _, file := range []string{idx, filepath.Join(scratch, "pack.rev")} {
		if err = syncPath(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: compact workspace repository: %w", err)
		}
	}
	target := filepath.Join(repo, "objects", "pack", "pack-"+packName)
	if err = writeFileAtomic(filepath.Join(scratch, compactInstalling), []byte(target+"\n")); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	// git finds a pack by its index, so the index goes in last.
	for _, ext := range []string{".pack", ".rev", ".idx"} {
		renameErr := os.Rename(filepath.Join(scratch, "pack"+ext), target+ext)
		if renameErr != nil && (ext != ".rev" || !errors.Is(renameErr, fs.ErrNotExist)) {
			return errors.Join(fmt.Errorf("gitengine: compact workspace repository: %w", renameErr), removeUnindexedPack(target))
		}
	}
	if err = syncPath(filepath.Dir(target)); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	return unlinkPacked(ctx, repo, ids, packed)
}

// syncPath flushes the file or directory at path to disk.
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

// unlinkPacked deletes the loose files of ids that packed holds, looking at
// ctx between chunks: a loose copy of a packed object is harmless. An id
// packed lacks keeps its file; its content hashes to another id. A file
// with more than one link keeps it too.
func unlinkPacked(ctx context.Context, repo string, ids []string, packed map[string]bool) error {
	for start := 0; start < len(ids); start += compactUnlinkChunk {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, id := range ids[start:min(start+compactUnlinkChunk, len(ids))] {
			if !packed[id] {
				slog.Warn("gitengine: a loose object is not in the pack made from it; its file is kept", "repo", repo, "object", id)
				continue
			}
			file := filepath.Join(repo, "objects", id[:2], id[2:])
			info, err := os.Lstat(file)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("gitengine: compact workspace repository: %w", err)
			}
			if linkCount(info) != 1 {
				continue
			}
			if err = os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("gitengine: compact workspace repository: %w", err)
			}
		}
	}
	return nil
}

// finishCompactScratch removes a scratch directory a stopped compaction
// left, and first the pack it was moving into a repository if that pack's
// index never followed: git ignores such a pack, and its objects are still
// loose, as loose files go only after the index is in.
func finishCompactScratch(scratch string) error {
	var errs []error
	if data, err := os.ReadFile(filepath.Join(scratch, compactInstalling)); err == nil {
		errs = append(errs, removeUnindexedPack(strings.TrimSpace(string(data))))
	} else if !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, os.RemoveAll(scratch))...)
}

// removeUnindexedPack removes the pack and reverse index at target, a path
// without its extension, unless its index is in place.
func removeUnindexedPack(target string) error {
	if _, err := os.Stat(target + ".idx"); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var errs []error
	for _, ext := range []string{".pack", ".rev"} {
		if err := os.Remove(target + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// runGroupGit runs git in repo in its own process group, which ctx's end
// stops as a whole (runInProcessGroup).
func (e *Engine) runGroupGit(ctx context.Context, repo string, stdin io.Reader, stdout io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", repo, "-c", "safe.directory=*"}, args...)...)
	cmd.Env = e.gitEnv()
	cmd.Stdin, cmd.Stdout = stdin, stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := runInProcessGroup(cmd); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// writeFileAtomic replaces path with data through a temporary file beside it.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// countLooseObjects counts repo's loose objects that a compaction may
// pack: those whose file has no other link. A compaction keeps a file with
// more than one link (unlinkPacked), so packing it would gain nothing.
func countLooseObjects(ctx context.Context, repo string) (int, error) {
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return 0, fmt.Errorf("gitengine: count loose objects: %w", err)
	}
	loose := 0
	for _, dir := range dirs {
		if name := dir.Name(); dir.IsDir() && len(name) == 2 {
			if err = ctx.Err(); err != nil {
				return 0, err
			}
			files, readErr := os.ReadDir(filepath.Join(objects, name))
			if readErr != nil {
				return 0, fmt.Errorf("gitengine: count loose objects: %w", readErr)
			}
			for _, file := range files {
				if unlinkedLoose(name+file.Name(), file) {
					loose++
				}
			}
		}
	}
	return loose, nil
}

// unlinkedLoose reports whether file, named id, is a loose object whose
// file has no other link (countLooseObjects).
func unlinkedLoose(id string, file fs.DirEntry) bool {
	if !validObjectID(id) {
		return false
	}
	info, err := file.Info()
	return err == nil && linkCount(info) == 1
}

// looseBatch lists the first of repo's loose objects without another link,
// up to limit of them and maxBytes of their content as git reads it, which
// is what packing them costs; a loose file is compressed, so its size can
// be far smaller. An object larger than maxBytes would not fit one compaction, so
// it stays loose rather than make every start fail on it.
func (e *Engine) looseBatch(ctx context.Context, repo string, limit int, maxBytes int64) ([]string, error) {
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list loose objects: %w", err)
	}
	var candidates []string
	for _, dir := range dirs {
		if name := dir.Name(); dir.IsDir() && len(name) == 2 && len(candidates) < limit {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			files, readErr := os.ReadDir(filepath.Join(objects, name))
			if readErr != nil {
				return nil, fmt.Errorf("gitengine: list loose objects: %w", readErr)
			}
			for _, file := range files {
				if id := name + file.Name(); len(candidates) < limit && unlinkedLoose(id, file) {
					candidates = append(candidates, id)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	var sizes bytes.Buffer
	if err = e.runGroupGit(ctx, repo, strings.NewReader(strings.Join(candidates, "\n")+"\n"), &sizes,
		"cat-file", "--batch-check=%(objectname) %(objectsize)"); err != nil {
		return nil, fmt.Errorf("gitengine: list loose objects: %w", err)
	}
	var ids []string
	var size int64
	for line := range strings.SplitSeq(sizes.String(), "\n") {
		id, value, ok := strings.Cut(line, " ")
		objectSize, parseErr := strconv.ParseInt(value, 10, 64)
		if !ok || parseErr != nil || !validObjectID(id) || objectSize > maxBytes {
			continue
		}
		if size+objectSize > maxBytes {
			break
		}
		ids, size = append(ids, id), size+objectSize
	}
	return ids, nil
}
