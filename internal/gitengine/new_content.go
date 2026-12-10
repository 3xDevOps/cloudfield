package gitengine

import (
	"bufio"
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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// heldContent names the workspace repository whose objects a snapshot or
// evidence capture does not count: repo on the server, or, inside a VM, the
// checkout relay whose server answers for it. The zero value counts every
// blob, as a guest older than that answer does.
type heldContent struct {
	repo      string
	relay     domain.RunID
	workspace domain.WorkspaceID
	branch    string
	// asked is set once the relay's count asked its first question.
	asked *bool
}

// treeEntry is one blob a capture would retain: its id when known, the path
// it was found at and its size, and for a file in the checkout the stat it
// was read at.
type treeEntry struct {
	id   string
	path string
	size uint64
	stat fileStat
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

// none reports whether held names no repository, so every blob counts.
func (h heldContent) none() bool {
	return h.repo == "" && h.relay == ""
}

func (e *Engine) heldRepo(run domain.RunID) (heldContent, error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return heldContent{}, err
	}
	if e.cfg.Relay != nil {
		return heldContent{relay: run, workspace: meta.Workspace, branch: meta.BaseBranch, asked: new(bool)}, nil
	}
	return e.heldBy(meta)
}

func (e *Engine) heldBy(meta runMeta) (heldContent, error) {
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return heldContent{}, err
	}
	return heldContent{repo: repo, workspace: meta.Workspace, branch: meta.BaseBranch}, nil
}

// ErrServerOutdated is what a relay answers when no server can say what the
// workspace repository holds, as a server older than held queries cannot.
var ErrServerOutdated = errors.New("the Cloudfield server is older than this session's guest and cannot say which content " +
	"the workspace repository already holds, so every file counts. The work is not lost: update the Cloudfield server, then try again")

// unanswered makes a count no server could answer a refusal for size.
func unanswered(err, limitErr error, limit uint64) error {
	if errors.Is(err, ErrServerOutdated) {
		return fmt.Errorf("%w: retained Git input exceeds %d bytes; %w", limitErr, limit, err)
	}
	return err
}

// lacked returns which of ids held's repository lacks. Inside a VM it asks
// the server, at most guest.MaxHeldQuery ids at a time; the first question
// of held's count starts the count.
func (e *Engine) lacked(ctx context.Context, held heldContent, ids []string) (map[string]bool, error) {
	if held.relay == "" {
		return e.missingObjects(ctx, held.repo, ids)
	}
	missing := make(map[string]bool)
	for len(ids) > 0 {
		batch := ids[:min(len(ids), guest.MaxHeldQuery)]
		ids = ids[len(batch):]
		start := !*held.asked
		*held.asked = true
		answer, err := e.cfg.Relay.Missing(ctx, held.relay, batch, start)
		if err != nil {
			return nil, err
		}
		for _, id := range answer {
			missing[id] = true
		}
	}
	return missing, nil
}

// newFileBytes hashes files, read through root, as Git would store them in
// format, largest first, and sums those whose blob held's repository lacks,
// but for the paths in leave, which it returns apart, largest first. It
// stops as soon as that sum passes limit, so the sum is then a lower bound.
// A file that changes while it is read counts as new. A file whose stat
// matches its entry in known is not read again. The ids of files of at least
// hashChunk it read or reused are returned for the next call.
func (e *Engine) newFileBytes(ctx context.Context, root *os.Root, held heldContent, format string, files []treeEntry, limit uint64, known map[string]treeEntry, leave map[string]bool) (uint64, []treeEntry, []treeEntry, map[string]treeEntry, error) {
	var err error
	slices.SortStableFunc(files, func(a, b treeEntry) int { return cmp.Compare(b.size, a.size) })
	var need uint64
	var found, leftOut []treeEntry
	counted := make(map[string]bool)
	hashed := make(map[string]treeEntry)
	for start := 0; start < len(files) && need <= limit; {
		end, read := start, uint64(0)
		for end < len(files) && end-start < hashBatchFiles && (end == start || read+files[end].size <= hashBatchBytes) {
			if _, ok := knownID(known, files[end]); !ok {
				read += files[end].size
			}
			end++
		}
		batch := files[start:end]
		start = end
		var ids []string
		for i := range batch {
			if id, ok := knownID(known, batch[i]); ok {
				batch[i].id = id
			} else if batch[i].id, err = blobID(ctx, root, batch[i].path, batch[i].size, format); err != nil {
				return 0, nil, nil, nil, err
			}
			if validObjectID(batch[i].id) {
				ids = append(ids, batch[i].id)
				// A smaller file is cheaper to read again than to keep.
				if batch[i].size >= hashChunk {
					hashed[batch[i].path] = batch[i]
				}
			}
		}
		missing, lackErr := e.lacked(ctx, held, ids)
		if lackErr != nil {
			return 0, nil, nil, nil, lackErr
		}
		for _, file := range batch {
			if validObjectID(file.id) && !missing[file.id] {
				continue
			}
			if leave[file.path] {
				leftOut = append(leftOut, file)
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
	return need, found[:min(len(found), largestNewFiles)], leftOut, hashed, nil
}

// knownID is the id known holds for file when file's stat is the one it was
// read at.
func knownID(known map[string]treeEntry, file treeEntry) (string, bool) {
	prior, ok := known[file.path]
	if !ok || prior.size != file.size || prior.stat != file.stat {
		return "", false
	}
	return prior.id, true
}

// untrackedOver is the set of files over limit that the checkout's own index
// does not track. The staging index cannot say: it keeps what earlier
// snapshots staged.
func (e *Engine) untrackedOver(ctx context.Context, run domain.RunID, checkout string, files []treeEntry, limit uint64) (map[string]bool, error) {
	over := make(map[string]bool)
	args := []string{"ls-files", "-z", "--cached", "--"}
	for _, file := range files {
		if file.size > limit {
			over[file.path] = true
			args = append(args, ":(top,literal)"+file.path)
		}
	}
	if len(over) == 0 {
		return nil, nil
	}
	tracked, _, err := e.gitCheckoutBounded(ctx, run, checkout, -1, args...)
	if err != nil {
		return nil, err
	}
	for path := range strings.SplitSeq(tracked, "\x00") {
		delete(over, path)
	}
	return over, nil
}

// stageCheckout stages checkout into index as git add -A does, but for the
// files of leftOut, which git does not read. They go from index first, which
// an earlier snapshot may have staged them into.
func (e *Engine) stageCheckout(ctx context.Context, checkout, index string, leftOut []treeEntry) error {
	var paths []string
	remove := []string{"rm", "--cached", "-r", "-f", "-q", "--ignore-unmatch", "--"}
	for _, file := range leftOut {
		paths = append(paths, file.path)
		remove = append(remove, ":(top,literal)"+file.path)
	}
	if len(paths) > 0 {
		if _, _, err := e.gitStaged(ctx, checkout, index, 0, remove...); err != nil {
			return err
		}
	}
	_, _, err := e.gitStaged(ctx, checkout, index, 0, excludePathspecs([]string{"add", "-A"}, paths)...)
	return err
}

// changedFiles lists, in checkout, the untracked files and the tracked ones
// whose stat differs from their entry in index: the files git add must read.
// It compares the stat itself rather than ask git ls-files --modified, which
// reads a file whose size did not change to compare its content. A file
// written in the second the index was written may not show in its stat, so
// it is listed too.
func (e *Engine) changedFiles(ctx context.Context, run domain.RunID, root *os.Root, checkout, index string, listingLimit int, limitErr error) ([]string, error) {
	listing, over, err := e.gitStaged(ctx, checkout, index, listingLimit, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("gitengine: list evidence input for session %s: %w", run, err)
	}
	if over {
		return nil, fmt.Errorf("%w: staged file listing exceeds %d bytes", limitErr, listingLimit)
	}
	paths := strings.Split(listing, "\x00")
	indexInfo, err := os.Stat(index)
	if errors.Is(err, fs.ErrNotExist) {
		return paths, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: stat staging index for session %s: %w", run, err)
	}
	cmd, err := e.repoCommand(ctx, filepath.Dir(index), "--git-dir", filepath.Dir(index), "-c", "safe.directory=*", "-c", "core.quotePath=false",
		"ls-files", "-z", "--debug", "-s")
	if err != nil {
		return nil, err
	}
	cmd.Env = append(e.gitEnv(), "GIT_INDEX_FILE="+index)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("gitengine: list staging index for session %s: %w", run, err)
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("gitengine: list staging index for session %s: %w", run, err)
	}
	reader := bufio.NewReader(stdout)
	listed := len(listing)
	var parseErr error
	for {
		entry, readErr := readIndexEntry(reader)
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				parseErr = readErr
			}
			break
		}
		if parseErr = checkStagedPath(entry.path); parseErr != nil {
			break
		}
		info, statErr := root.Lstat(filepath.FromSlash(entry.path))
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		// A regular file where the index holds a symlink or a gitlink is
		// new content whatever the entry's stat says.
		regular := entry.mode == "100644" || entry.mode == "100755"
		if regular && entry.stat.matches(statOf(info)) && entry.stat.mtime < indexInfo.ModTime().Truncate(time.Second).UnixNano() {
			continue
		}
		if listed += len(entry.path) + 1; listed > listingLimit {
			parseErr = fmt.Errorf("%w: staged file listing exceeds %d bytes", limitErr, listingLimit)
			break
		}
		paths = append(paths, entry.path)
	}
	if parseErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, parseErr
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if waitErr != nil {
		return nil, fmt.Errorf("gitengine: list staging index for session %s: %w: %s", run, waitErr, strings.TrimSpace(stderr.String()))
	}
	return paths, nil
}

// fileStat is a file's size, modification and change times in nanoseconds,
// and inode.
type fileStat struct {
	mtime, ctime int64
	ino, size    uint64
}

// matches reports whether s, an index entry's stat, which keeps inode and
// size in 32 bits, is file's.
func (s fileStat) matches(file fileStat) bool {
	return s.mtime == file.mtime && s.ctime == file.ctime &&
		s.ino == uint64(uint32(file.ino)) && s.size == uint64(uint32(file.size))
}

// indexEntry is one entry of `git ls-files -z --debug -s`.
type indexEntry struct {
	mode string
	path string
	stat fileStat
}

// readIndexEntry reads "<mode> <id> <stage>\t<path>\0" and the five debug
// lines git prints after it: ctime, mtime, dev and ino, uid and gid, size
// and flags.
func readIndexEntry(r *bufio.Reader) (indexEntry, error) {
	header, err := r.ReadString(0)
	if err != nil {
		if errors.Is(err, io.EOF) && header == "" {
			return indexEntry{}, io.EOF
		}
		return indexEntry{}, fmt.Errorf("gitengine: read staging index entry: %w", err)
	}
	meta, path, ok := strings.Cut(strings.TrimSuffix(header, "\x00"), "\t")
	mode, _, _ := strings.Cut(meta, " ")
	if !ok {
		return indexEntry{}, fmt.Errorf("gitengine: malformed staging index entry %q", header)
	}
	entry := indexEntry{mode: mode, path: path}
	values := make(map[string]string)
	for range 5 {
		line, lineErr := r.ReadString('\n')
		if lineErr != nil {
			return indexEntry{}, fmt.Errorf("gitengine: read staging index entry %q: %w", path, lineErr)
		}
		for field := range strings.SplitSeq(strings.TrimSpace(line), "\t") {
			if key, value, found := strings.Cut(field, ": "); found {
				values[key] = value
			}
		}
	}
	entry.stat.ctime = indexTime(values["ctime"])
	entry.stat.mtime = indexTime(values["mtime"])
	entry.stat.ino, _ = strconv.ParseUint(values["ino"], 10, 64)
	entry.stat.size, _ = strconv.ParseUint(values["size"], 10, 64)
	return entry, nil
}

// indexTime parses "<seconds>:<nanoseconds>" as nanoseconds.
func indexTime(value string) int64 {
	sec, nsec, _ := strings.Cut(value, ":")
	s, _ := strconv.ParseInt(sec, 10, 64)
	ns, _ := strconv.ParseInt(nsec, 10, 64)
	return s*int64(time.Second) + ns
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
// retaining a broken tree. ref moves only once every object commit's tree
// reaches in the repository came in the copy, was given to the session or
// is its own, in store or checkout (refuseUnheld); the commit is the
// server's, over base.
func (e *Engine) retainNewObjects(ctx context.Context, run domain.RunID, store, checkout, staging string, held heldContent, commit, base, ref string) error {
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
	given, err := e.givenTips(ctx, run, held.repo, store, store, checkout)
	if err != nil {
		return err
	}
	s := sessionObjects{run: run, store: store, checkout: checkout, repo: held.repo, given: given}
	if err = e.refuseUnheld(ctx, s, held.repo, e.gitEnv(), []string{commit + "^{tree}"}, missing); err != nil {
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
	pack, err := e.repoCommand(ctx, from, "-C", from, "-c", "safe.directory=*", "pack-objects", "--stdout", "-q")
	if err != nil {
		return err
	}
	argv := append([]string{"-C", to, "-c", "safe.directory=*"}, guestReceiveConfig...)
	index, err := e.repoCommand(ctx, to, append(argv, "index-pack", "--stdin", "--strict")...)
	if err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("gitengine: pipe evidence objects: %w", err)
	}
	pack.Env = e.gitEnv()
	pack.Stdin = strings.NewReader(names)
	pack.Stdout = writer
	var packErr bytes.Buffer
	pack.Stderr = &packErr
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
