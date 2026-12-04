package gitengine

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// heldContent names the workspace repository whose objects a snapshot or
// evidence capture does not count. The zero value counts every blob: inside
// a VM there is no workspace repository, and the server checks a VM's trees
// the same way.
type heldContent struct {
	repo      string
	workspace domain.WorkspaceID
	branch    string
}

// treeEntry is one blob a capture would retain: its id, the path it was
// found at and its size.
type treeEntry struct {
	id   string
	path string
	size uint64
}

// largestNewFiles is how many of the biggest new files a refusal names.
const largestNewFiles = 3

func (e *Engine) heldRepo(run domain.RunID) (heldContent, error) {
	if e.cfg.Relay != nil {
		return heldContent{}, nil
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return heldContent{}, err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return heldContent{}, err
	}
	return heldContent{repo: repo, workspace: meta.Workspace, branch: meta.BaseBranch}, nil
}

// missingObjects returns which of ids repo's own object store lacks. Replace
// refs are ignored, since anyone who can push can write one.
func (e *Engine) missingObjects(ctx context.Context, repo string, ids []string) (map[string]bool, error) {
	var input strings.Builder
	for _, id := range ids {
		input.WriteString(id + "\n")
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*", "cat-file", "--batch-check=%(objectname)")
	cmd.Env = append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Stdin = strings.NewReader(input.String())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gitengine: look up held objects: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	missing := make(map[string]bool)
	for line := range strings.SplitSeq(stdout.String(), "\n") {
		if id, ok := strings.CutSuffix(line, " missing"); ok {
			missing[id] = true
		}
	}
	return missing, nil
}

// largest returns the biggest of entries, which hold distinct blobs.
func largest(entries []treeEntry) []treeEntry {
	out := slices.Clone(entries)
	slices.SortStableFunc(out, func(a, b treeEntry) int { return cmp.Compare(b.size, a.size) })
	return out[:min(len(out), largestNewFiles)]
}

// newContentError is the refusal of content the workspace repository lacks.
func newContentError(limitErr error, held heldContent, need, limit uint64, files []treeEntry) error {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, fmt.Sprintf("%q (%d bytes)", file.path, file.size))
	}
	branch := held.branch
	if branch == "" {
		branch = "<base-branch>"
	}
	return fmt.Errorf("%w: the checkout holds %d bytes the workspace repository does not have, over the limit of %d bytes. "+
		"Largest new files: %s. The work is not lost: the checkout and its branch are unchanged. "+
		"Move these files out of the checkout or delete them, then try again; .gitignore keeps out only files Git does not track yet. "+
		"If they came from upstream, the workspace repository does not have them yet: push %s into it from a linked clone "+
		"(`git push aether %s`), or have a workspace admin set up a mirror, which refreshes it from upstream before each launch "+
		"(`cloudfield workspace mirror configure --workspace %s --source <upstream-url> --branch %s --auth github`)",
		limitErr, need, limit, strings.Join(names, ", "), branch, branch, held.workspace, branch)
}

// checkNewBlobs refuses blobs, keyed by id, whose summed size in the ones
// held's repository lacks passes limit.
func (e *Engine) checkNewBlobs(ctx context.Context, held heldContent, blobs map[string]treeEntry, limit uint64, limitErr error) error {
	ids := make([]string, 0, len(blobs))
	for id := range blobs {
		ids = append(ids, id)
	}
	missing, err := e.missingObjects(ctx, held.repo, ids)
	if err != nil {
		return err
	}
	var need uint64
	var found []treeEntry
	for id, blob := range blobs {
		if missing[id] {
			need += blob.size
			found = append(found, blob)
		}
	}
	if need > limit {
		return newContentError(limitErr, held, need, limit, largest(found))
	}
	return nil
}

// newQuarantine makes, in the snapshot store dir, an object directory that
// borrows the store's objects. Every caller holds the run's snapshot lock,
// so one left by a crash is removed first.
func newQuarantine(dir string) (string, error) {
	stale, err := filepath.Glob(filepath.Join(dir, quarantinePrefix+"*"))
	if err != nil {
		return "", err
	}
	for _, old := range stale {
		if err = os.RemoveAll(old); err != nil {
			return "", err
		}
	}
	quarantine, err := os.MkdirTemp(dir, quarantinePrefix)
	if err != nil {
		return "", err
	}
	// alternates, not GIT_ALTERNATE_OBJECT_DIRECTORIES, which git splits on
	// ':' with no quoting.
	if err = os.MkdirAll(filepath.Join(quarantine, "info"), 0o700); err == nil {
		err = os.WriteFile(filepath.Join(quarantine, "info", "alternates"), []byte(filepath.Join(dir, "objects")+"\n"), 0o600)
	}
	if err != nil {
		_ = os.RemoveAll(quarantine)
		return "", err
	}
	return quarantine, nil
}

const quarantinePrefix = "quarantine-"

// migrateObjects moves the loose objects and packs of the object directory
// from into to. A pack's index moves after the pack, so to never lists a
// pack it cannot read.
func migrateObjects(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "pack":
			packs, readErr := os.ReadDir(filepath.Join(from, name))
			if readErr != nil {
				return readErr
			}
			isIndex := func(entry os.DirEntry) int {
				if strings.HasSuffix(entry.Name(), ".idx") {
					return 1
				}
				return 0
			}
			slices.SortStableFunc(packs, func(a, b os.DirEntry) int { return cmp.Compare(isIndex(a), isIndex(b)) })
			for _, pack := range packs {
				if err = moveObject(filepath.Join(from, name, pack.Name()), filepath.Join(to, name, pack.Name())); err != nil {
					return err
				}
			}
		case len(name) == 2 && entry.IsDir():
			loose, readErr := os.ReadDir(filepath.Join(from, name))
			if readErr != nil {
				return readErr
			}
			for _, object := range loose {
				if err = moveObject(filepath.Join(from, name, object.Name()), filepath.Join(to, name, object.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// moveObject renames from to to, keeping to when it already exists: an
// object's content is its name.
func moveObject(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// retainNewObjects copies into held's repository exactly the objects of
// commit, whose only parent is base, that the repository lacks, and points
// ref at commit. It counts their blobs against MaxEvidenceInputBytes again
// first: the caller holds repoMaintenanceMu, so no evidence prune can drop
// an object counted as held before the copy, and the pack is indexed with
// --strict, so a copy that names an object nobody holds fails rather than
// retaining a broken tree.
func (e *Engine) retainNewObjects(ctx context.Context, staging string, held heldContent, commit, base, ref string) error {
	listingLimit := MaxEvidenceInputBytes + (1 << 20)
	listing, over, err := e.gitBareBounded(ctx, staging, listingLimit, "rev-list", "--objects", commit, "--not", base)
	if err != nil {
		return err
	}
	if over {
		return fmt.Errorf("%w: evidence object listing exceeds %d bytes", ErrEvidenceStorageLimit, listingLimit)
	}
	var ids []string
	paths := make(map[string]string)
	for line := range strings.SplitSeq(listing, "\n") {
		id, path, _ := strings.Cut(line, " ")
		if validObjectID(id) {
			ids = append(ids, id)
			paths[id] = path
		}
	}
	missing, err := e.missingObjects(ctx, held.repo, ids)
	if err != nil {
		return err
	}
	var want, names strings.Builder
	for _, id := range ids {
		if missing[id] {
			want.WriteString(id + "\n")
			names.WriteString(id + " " + paths[id] + "\n")
		}
	}
	sizes, err := e.gitInput(ctx, staging, e.gitEnv(), []byte(want.String()), "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return err
	}
	var blobs []treeEntry
	var total uint64
	for line := range strings.SplitSeq(sizes, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[1] != "blob" {
			continue
		}
		size, parseErr := strconv.ParseUint(fields[2], 10, 64)
		if parseErr != nil {
			return fmt.Errorf("gitengine: parse evidence object size %q: %w", fields[2], parseErr)
		}
		total += size
		blobs = append(blobs, treeEntry{id: fields[0], path: paths[fields[0]], size: size})
	}
	if total > MaxEvidenceInputBytes {
		return newContentError(ErrEvidenceStorageLimit, held, total, MaxEvidenceInputBytes, largest(blobs))
	}
	if err = e.copyObjects(ctx, staging, held.repo, names.String()); err != nil {
		return err
	}
	if _, err = e.git(ctx, held.repo, "update-ref", ref, commit, ""); err != nil {
		return fmt.Errorf("gitengine: retain evidence ref: %w", err)
	}
	return nil
}

// copyObjects packs the named objects in from and indexes the pack in to
// under the guest-receive limits. The parent keeps no end of the pipe open,
// so when index-pack stops early, as on a full disk, pack-objects stops on
// the broken pipe and index-pack's error is the one returned.
func (e *Engine) copyObjects(ctx context.Context, from, to, names string) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("gitengine: pipe evidence objects: %w", err)
	}
	pack := exec.CommandContext(ctx, e.cfg.GitPath, "-C", from, "-c", "safe.directory=*", "pack-objects", "--stdout", "-q")
	pack.Env = e.gitEnv()
	pack.Stdin = strings.NewReader(names)
	pack.Stdout = writer
	var packErr bytes.Buffer
	pack.Stderr = &packErr
	argv := append([]string{"-C", to, "-c", "safe.directory=*"}, guestReceiveConfig...)
	index := exec.CommandContext(ctx, e.cfg.GitPath, append(argv, "index-pack", "--stdin", "--strict")...)
	index.Env = guestReceiveEnv(e.gitEnv())
	index.Stdin = reader
	var indexErr bytes.Buffer
	index.Stderr = &indexErr
	startErr := pack.Start()
	if startErr == nil {
		startErr = index.Start()
		if startErr != nil {
			_ = pack.Process.Kill()
			_ = pack.Wait()
		}
	}
	_ = writer.Close()
	_ = reader.Close()
	if startErr != nil {
		return fmt.Errorf("gitengine: copy evidence objects: %w", startErr)
	}
	indexRunErr := index.Wait()
	packRunErr := pack.Wait()
	if indexRunErr != nil {
		return fmt.Errorf("gitengine: retain evidence objects: %w: %s", indexRunErr, strings.TrimSpace(indexErr.String()))
	}
	if packRunErr != nil {
		return fmt.Errorf("gitengine: pack evidence objects: %w: %s", packRunErr, strings.TrimSpace(packErr.String()))
	}
	return nil
}
