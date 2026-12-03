package gitengine

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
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

// treeEntry is one blob a capture would retain: its id when known, the path
// it was found at and its size.
type treeEntry struct {
	id   string
	path string
	size uint64
}

const (
	// largestNewFiles is how many of the biggest new files a refusal names.
	largestNewFiles = 3
	// hashBatchBytes and hashBatchFiles bound how much the preflight hashes
	// between two lookups in the workspace repository.
	hashBatchBytes = 16 << 20
	hashBatchFiles = 256
	hashChunk      = 1 << 20
)

// captureRefusal is a preflight refusal kept so that the next capture of
// the same unchanged files refuses again without hashing them.
type captureRefusal struct {
	limit     uint64
	signature string
	err       error
}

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

// newFileBytes hashes files, read through root, as Git would store them,
// largest first, and sums those whose blob repo lacks. It stops as soon as
// that sum passes limit, so the sum is then a lower bound. A file that
// changes while it is read counts as new.
func (e *Engine) newFileBytes(ctx context.Context, root *os.Root, repo string, files []treeEntry, limit uint64) (uint64, []treeEntry, error) {
	format, err := e.git(ctx, repo, "rev-parse", "--show-object-format")
	if err != nil {
		return 0, nil, err
	}
	slices.SortStableFunc(files, func(a, b treeEntry) int { return cmp.Compare(b.size, a.size) })
	var need uint64
	var found []treeEntry
	counted := make(map[string]bool)
	for start := 0; start < len(files) && need <= limit; {
		end, read := start, uint64(0)
		for end < len(files) && end-start < hashBatchFiles && (end == start || read+files[end].size <= hashBatchBytes) {
			read += files[end].size
			end++
		}
		batch := files[start:end]
		start = end
		var ids []string
		for i := range batch {
			if batch[i].id, err = blobID(ctx, root, batch[i].path, batch[i].size, format); err != nil {
				return 0, nil, err
			}
			if validObjectID(batch[i].id) {
				ids = append(ids, batch[i].id)
			}
		}
		missing, err := e.missingObjects(ctx, repo, ids)
		if err != nil {
			return 0, nil, err
		}
		for _, file := range batch {
			if validObjectID(file.id) && !missing[file.id] {
				continue
			}
			if validObjectID(file.id) {
				if counted[file.id] {
					continue
				}
				counted[file.id] = true
			}
			need += file.size
			found = append(found, file)
			if need > limit {
				break
			}
		}
	}
	return need, found[:min(len(found), largestNewFiles)], nil
}

// blobID is the id of the blob holding path's content, "" when the file no
// longer has size bytes. It reads in chunks so a cancelled capture stops
// within one of them.
func blobID(ctx context.Context, root *os.Root, path string, size uint64, format string) (string, error) {
	file, err := rootfs.Open(root, path)
	if err != nil {
		return "", nil
	}
	defer func() { _ = file.Close() }()
	var h hash.Hash
	if format == "sha256" {
		h = sha256.New()
	} else {
		h = sha1.New()
	}
	h.Write([]byte("blob " + strconv.FormatUint(size, 10) + "\x00"))
	var read uint64
	for {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		n, copyErr := io.CopyN(h, file, hashChunk)
		read += uint64(n)
		if errors.Is(copyErr, io.EOF) {
			break
		}
		if copyErr != nil {
			return "", fmt.Errorf("gitengine: read staged file %q: %w", path, copyErr)
		}
		if read > size {
			return "", nil
		}
	}
	if read != size {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
// atLeast marks a count the preflight stopped early, over only the files
// changed since the last snapshot.
func newContentError(limitErr error, held heldContent, need, limit uint64, files []treeEntry, atLeast bool) error {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, fmt.Sprintf("%q (%d bytes)", file.path, file.size))
	}
	branch := held.branch
	if branch == "" {
		branch = "<base-branch>"
	}
	count := fmt.Sprintf("%d bytes", need)
	if atLeast {
		count = fmt.Sprintf("at least %d bytes, counting only files changed since the last snapshot,", need)
	}
	return fmt.Errorf("%w: the checkout holds %s the workspace repository does not have, over the limit of %d bytes. "+
		"Largest new files: %s. The work is not lost: the checkout and its branch are unchanged. "+
		"Move these files out of the checkout or delete them, then try again; .gitignore keeps out only files Git does not track yet. "+
		"If they came from upstream, the workspace repository does not have them yet: push %s into it from a linked clone "+
		"(`git push aether %s`), or have a workspace admin set up a mirror, which refreshes it from upstream before each launch "+
		"(`cloudfield workspace mirror configure --workspace %s --source <upstream-url> --branch %s --auth github`)",
		limitErr, count, limit, strings.Join(names, ", "), branch, branch, held.workspace, branch)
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
		return newContentError(ErrEvidenceStorageLimit, held, total, MaxEvidenceInputBytes, largest(blobs), false)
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
