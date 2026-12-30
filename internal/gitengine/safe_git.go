package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitview"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// scratchGitMu serializes first-time initialization of server-owned scratch
// repositories. Snapshot stores are persistent and a patch request may race
// the first diff snapshot for the same run.

var scratchGitMu sync.Mutex

// checkoutObjectFormat reads only the repository-format declaration needed to
// create a compatible scratch object database. The file is treated as data;
// Git is never pointed at this config and no include is followed.
func (e *Engine) checkoutObjectFormat(workTree string) (string, error) {
	data, err := e.readCheckoutGitFile(workTree, "config", maxCheckoutConfigBytes)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: read checkout config: %w", err)
	}
	section := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section != "extensions" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "objectformat") &&
			strings.EqualFold(strings.TrimSpace(value), "sha256") {
			return "sha256", nil
		}
	}
	return "", nil
}

// ensureScratchGitDir turns dir into a server-owned bare Git directory. The
// checkout's .git directory is deliberately never used as GIT_DIR: it is
// agent-writable and may contain config, attributes, hooks, or command names.
func (e *Engine) ensureScratchGitDir(ctx context.Context, dir, workTree string) error {
	scratchGitMu.Lock()
	defer scratchGitMu.Unlock()
	// Git 2.43 can write HEAD and config before recording SHA-256.
	// Retry an interrupted init without its partial format declaration.
	marker := filepath.Join(dir, "initializing")
	_, err := os.Stat(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ready := err != nil
	if !ready {
		if err = os.Remove(filepath.Join(dir, "config")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, name := range []string{"config", "HEAD"} {
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			ready = false
		} else if err != nil {
			return fmt.Errorf("gitengine: inspect scratch git directory: %w", err)
		}
	}
	if ready {
		return nil
	}
	objectFormat, err := e.checkoutObjectFormat(workTree)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err = clearSnapshotLocks(dir, "config", "HEAD"); err != nil {
		return err
	}
	if err = os.WriteFile(marker, nil, 0o600); err != nil {
		return err
	}
	args := []string{"init", "--bare", "--quiet"}
	if objectFormat == "sha256" {
		args = append(args, "--object-format=sha256")
	}
	args = append(args, dir)
	if _, err := e.git(ctx, "", args...); err != nil {
		return fmt.Errorf("gitengine: initialize scratch git directory: %w", err)
	}
	return os.Remove(marker)
}

// syncCheckoutExclude copies the checkout's agent-owned info/exclude file
// into the server-owned scratch Git directory. Ignore rules are data and must
// retain their existing semantics, while .git/info/attributes is intentionally
// never copied or read by the hardened runner.
func (e *Engine) syncCheckoutExclude(workTree, gitDir string) error {
	targetDir := filepath.Join(gitDir, "info")
	target := filepath.Join(targetDir, "exclude")
	data, err := e.readCheckoutGitFile(workTree, "info/exclude", maxCheckoutExcludeBytes)
	if errors.Is(err, os.ErrNotExist) {
		if removeErr := os.Remove(target); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("gitengine: clear scratch excludes: %w", removeErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("gitengine: read checkout excludes: %w", err)
	}
	if mkdirErr := os.MkdirAll(targetDir, 0o700); mkdirErr != nil {
		return fmt.Errorf("gitengine: create scratch excludes: %w", mkdirErr)
	}
	tmp, err := os.CreateTemp(targetDir, "exclude-*.tmp")
	if err != nil {
		return fmt.Errorf("gitengine: stage scratch excludes: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gitengine: stage scratch excludes: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gitengine: stage scratch excludes: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("gitengine: stage scratch excludes: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("gitengine: install scratch excludes: %w", err)
	}
	return nil
}

const (
	maxCheckoutConfigBytes     = 1 << 20
	maxCheckoutExcludeBytes    = 1 << 20
	maxCheckoutHeadBytes       = 4096
	maxCheckoutMergeHeadBytes  = 64 << 10
	maxCheckoutShallowBytes    = 1 << 20
	maxCheckoutRefBytes        = 128
	maxCheckoutPackedRefsBytes = 8 << 20
)

// readCheckoutGitFile opens one checkout metadata file beneath the engine's
// rooted checkout directory. rootfs pins each directory component, rejects
// symlinks and special files before opening, and uses nonblocking no-follow
// handles on Unix; the bounded read prevents an agent-controlled file from
// consuming unbounded memory.
func (e *Engine) readCheckoutGitFile(checkout, name string, limit int64) ([]byte, error) {
	file, err := e.openCheckoutGitFile(checkout, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("gitengine: read checkout metadata %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("gitengine: checkout metadata %s exceeds %d bytes", name, limit)
	}
	return data, nil
}

// openCheckoutGitFile opens the regular file name under the checkout's .git
// as inert data, never through a link.
func (e *Engine) openCheckoutGitFile(checkout, name string) (*os.File, error) {
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	file, err := rootfs.Open(root, filepath.Join(".git", name))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("gitengine: stat checkout metadata %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("gitengine: checkout metadata %s is not a regular file", name)
	}
	return file, nil
}

// resolveCheckoutHEAD reads the checkout's HEAD and ref files as inert data.
// A symbolic HEAD is restricted to refs/heads and falls back to packed-refs
// when its loose ref is absent. The returned object id is still validated by
// the caller against the server-owned scratch repository.
func (e *Engine) resolveCheckoutHEAD(checkout string) (string, error) {
	_, head, err := e.checkoutHEADRef(checkout)
	return head, err
}

// checkoutHEADRef is resolveCheckoutHEAD that also names the ref HEAD points
// at: "HEAD" itself when it is detached.
func (e *Engine) checkoutHEADRef(checkout string) (ref, head string, err error) {
	return resolveHEAD(e.checkoutGitReader(checkout))
}

// gitFileReader reads at most limit bytes of the file name in one Git
// directory, as inert data.
type gitFileReader func(name string, limit int64) ([]byte, error)

func (e *Engine) checkoutGitReader(checkout string) gitFileReader {
	return func(name string, limit int64) ([]byte, error) {
		return e.readCheckoutGitFile(checkout, name, limit)
	}
}

// resolveHEAD is checkoutHEADRef for the Git directory read reads.
func resolveHEAD(read gitFileReader) (ref, head string, err error) {
	data, err := read("HEAD", maxCheckoutHeadBytes)
	if err != nil {
		return "", "", fmt.Errorf("gitengine: read checkout HEAD: %w", err)
	}
	ref, head = "HEAD", strings.TrimSpace(string(data))
	if strings.HasPrefix(head, "ref:") {
		ref = strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
		if !strings.HasPrefix(ref, "refs/heads/") || !validCheckoutRef(ref) {
			return "", "", fmt.Errorf("gitengine: checkout HEAD has invalid ref %q", ref)
		}
		head, err = resolveRef(read, ref)
		if err != nil {
			return "", "", fmt.Errorf("gitengine: checkout HEAD ref: %w", err)
		}
	}
	if !validObjectID(head) {
		return "", "", fmt.Errorf("gitengine: checkout HEAD is not a full object id")
	}
	return ref, head, nil
}

// resolveCheckoutRef reads one ref of the checkout as inert data: the loose
// file first, then packed-refs. ref must satisfy validCheckoutRef. A ref in
// neither wraps os.ErrNotExist. The value is not validated.
func (e *Engine) resolveCheckoutRef(checkout, ref string) (string, error) {
	return resolveRef(e.checkoutGitReader(checkout), ref)
}

func resolveRef(read gitFileReader, ref string) (string, error) {
	loose, err := read(ref, maxCheckoutRefBytes)
	if err == nil {
		return strings.TrimSpace(string(loose)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", ref, err)
	}
	packed, err := read("packed-refs", maxCheckoutPackedRefsBytes)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", ref, err)
	}
	value := packedRefValue(string(packed), ref)
	if value == "" {
		return "", fmt.Errorf("%s is unavailable: %w", ref, os.ErrNotExist)
	}
	return value, nil
}

func validCheckoutRef(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || strings.HasSuffix(ref, "/") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\x00\\") {
			return false
		}
	}
	return true
}

func packedRefValue(data, want string) string {
	for line := range strings.SplitSeq(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != want || !validObjectID(fields[0]) {
			continue
		}
		return fields[0]
	}
	return ""
}

// checkoutHead resolves the checkout's current commit without allowing Git
// to inspect its agent-controlled repository configuration. The OID is
// validated in the server-owned scratch store before any caller uses it.
func (e *Engine) checkoutHead(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	head, err := e.resolveCheckoutHEAD(checkout)
	if err != nil {
		return "", err
	}
	return e.checkedHead(ctx, run, checkout, head)
}

// refreshedStore returns run's snapshot store once the checked copy of
// checkout's objects that it reads is up to date (scratchObjects).
func (e *Engine) refreshedStore(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if _, err = e.scratchObjects(ctx, store, checkout, run); err != nil {
		return "", err
	}
	if err = e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return "", err
	}
	return store, nil
}

func (e *Engine) checkedHead(ctx context.Context, run domain.RunID, checkout, head string) (string, error) {
	store, err := e.refreshedStore(ctx, run, checkout)
	if err != nil {
		return "", err
	}
	kind, err := e.git(ctx, store, "cat-file", "-t", head)
	if err != nil {
		return "", fmt.Errorf("gitengine: validate checkout HEAD %s: %w", head, err)
	}
	if strings.TrimSpace(kind) != "commit" {
		return "", fmt.Errorf("gitengine: checkout HEAD %s is a %s, not a commit", head, strings.TrimSpace(kind))
	}
	return head, nil
}

// checkoutHeadSource creates a server-owned scratch ref naming the validated
// checkout HEAD. Publication can fetch this repository without ever asking
// Git to inspect the checkout's own config.
func (e *Engine) checkoutHeadSource(ctx context.Context, run domain.RunID, checkout, ref string) (string, string, error) {
	head, err := e.checkoutHead(ctx, run, checkout)
	if err != nil {
		return "", "", err
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", "", err
	}
	if _, err := e.git(ctx, store, "update-ref", ref, head); err != nil {
		return "", "", fmt.Errorf("gitengine: stage checkout HEAD %s: %w", head, err)
	}
	return head, store, nil
}

// attributeSource names the tree Git reads .gitattributes from: the fork
// point of the run that owns workTree, or the empty tree when workTree is
// not a run checkout. Provisioning materialized the checkout under the fork
// point's attributes, so reading it back without them makes every eol=crlf
// file look rewritten. The agent-writable copies in the worktree are never
// consulted, and no driver an attribute could name is configured here.
func (e *Engine) attributeSource(ctx context.Context, workTree, gitDir, objects string) (string, error) {
	if run, err := e.checkoutRunID(workTree); err == nil {
		if meta, metaErr := e.readRunMeta(run); metaErr == nil {
			env := append(e.gitEnv(), "GIT_OBJECT_DIRECTORY="+objects)
			if tree, treeErr := e.gitIn(ctx, gitDir, env, "rev-parse", "--verify", "--quiet", meta.Base+"^{tree}"); treeErr == nil {
				return tree, nil
			}
		}
	}
	tree, err := e.git(ctx, gitDir, "hash-object", "-t", "tree", os.DevNull)
	if err != nil {
		return "", fmt.Errorf("gitengine: determine empty attribute tree: %w", err)
	}
	return tree, nil
}

// gitWorktree runs Git against an explicit, server-owned GIT_DIR and a
// caller-selected index. Its environment and command-line controls make the
// worktree a data source only: checkout-local config, attributes, hooks,
// fsmonitor, filters, external diff, textconv, pagers, and inherited Git
// command variables cannot influence the process.
func (e *Engine) gitWorktree(ctx context.Context, workTree, gitDir, index string, limit int, args ...string) (string, bool, error) {
	call, err := e.worktreeGit(ctx, workTree, gitDir, index, filepath.Join(gitDir, "objects"))
	if err != nil {
		return "", false, err
	}
	if len(args) > 0 && args[0] == "diff" {
		args = append([]string{"diff", "--no-ext-diff"}, args[1:]...)
	}
	// The two commands that walk the worktree for untracked files leave
	// linked worktrees out by pathspec, which no ignore rule in the
	// checkout can negate.
	var worktrees []string
	if len(args) > 0 && (args[0] == "add" || args[0] == "ls-files") {
		if worktrees, err = e.linkedWorktreeDirs(workTree); err != nil {
			return "", false, err
		}
		args = excludePathspecs(args, worktrees)
	}
	var gitlinks []string
	if len(args) > 0 && args[0] == "add" {
		if args, gitlinks, err = e.leaveOutGitlinks(ctx, workTree, call, worktrees, args); err != nil {
			return "", false, err
		}
	}
	out, over, err := e.runGitWith(ctx, call, nil, limit, args...)
	if err == nil {
		err = e.recordGitlinks(ctx, call, gitlinks)
	}
	if err != nil {
		return "", false, err
	}
	return out, over, nil
}

// gitCall is the leading arguments, environment and view a git runs with.
type gitCall struct {
	argv, env []string
	view      *gitview.View
}

// runGitWith runs git as call says, with standard input input, keeping
// limit bytes of its output as gitWorktree does.
func (e *Engine) runGitWith(ctx context.Context, call gitCall, input []byte, limit int, args ...string) (string, bool, error) {
	cmd := e.gitCommand(ctx, call.view, slices.Concat(call.argv, args)...)
	cmd.Env = call.env
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out := &boundedBuffer{limit: limit}
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("gitengine: git %s: %w: %s",
			strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out.buf), out.over, nil
}

// worktreeGit prepares gitDir for a git command over workTree and returns
// how gitWorktree runs git, in a view of workTree.
func (e *Engine) worktreeGit(ctx context.Context, workTree, gitDir, index, objects string) (gitCall, error) {
	if err := e.ensureScratchGitDir(ctx, gitDir, workTree); err != nil {
		return gitCall{}, err
	}
	if err := e.syncCheckoutExclude(workTree, gitDir); err != nil {
		return gitCall{}, err
	}
	attributes, err := e.attributeSource(ctx, workTree, gitDir, objects)
	if err != nil {
		return gitCall{}, err
	}
	view, err := e.checkoutView(workTree, gitDir, objects, index)
	if err != nil {
		return gitCall{}, err
	}
	argv := []string{
		"--git-dir", gitDir,
		"--work-tree", workTree,
		"-c", "safe.directory=*",
		"-c", "core.quotePath=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false",
		"-c", "core.splitIndex=false",
		"-c", "core.untrackedCache=false",
		"-c", "diff.external=",
		"-c", "diff.ignoreSubmodules=dirty",
		"-c", "submodule.recurse=false",
	}
	env := append(e.gitEnv(),
		"GIT_INDEX_FILE="+index,
		"GIT_OBJECT_DIRECTORY="+objects,
		"GIT_ATTR_SOURCE="+attributes,
		"GIT_PAGER=cat",
		"PAGER=cat",
		"GIT_EDITOR=/bin/false",
		"GIT_SEQUENCE_EDITOR=/bin/false",
		"GIT_EXEC_PATH="+e.noExecDir,
		"PATH="+e.noExecDir,
	)
	return gitCall{argv: argv, env: env, view: view}, nil
}

// gitCheckout is the read-only form used by diff watching and checkout file
// listings. It reads the agent's current index but never lets Git use the
// checkout's .git directory as its repository or configuration source.
func (e *Engine) gitCheckout(ctx context.Context, run domain.RunID, checkout string, args ...string) (string, error) {
	out, _, err := e.gitCheckoutBounded(ctx, run, checkout, -1, args...)
	return strings.TrimSpace(out), err
}

func (e *Engine) gitCheckoutBounded(ctx context.Context, run domain.RunID, checkout string, limit int, args ...string) (string, bool, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", false, err
	}
	if _, objectsErr := e.scratchObjects(ctx, store, checkout, run); objectsErr != nil {
		return "", false, objectsErr
	}
	if err = e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return "", false, err
	}
	index, _, release, err := e.checkoutIndexCopy(ctx, run, checkout)
	if err != nil {
		return "", false, err
	}
	defer release()
	return e.gitWorktree(ctx, checkout, store, index, limit, args...)
}

// checkoutGit is gitCheckoutBounded's setup: the arguments and environment
// it runs git with, over a copy of the checkout's index that release
// removes.
func (e *Engine) checkoutGit(ctx context.Context, run domain.RunID, checkout string) (call gitCall, release func(), err error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return gitCall{}, nil, err
	}
	if _, err = e.scratchObjects(ctx, store, checkout, run); err != nil {
		return gitCall{}, nil, err
	}
	if err = e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return gitCall{}, nil, err
	}
	index, _, release, err := e.checkoutIndexCopy(ctx, run, checkout)
	if err != nil {
		return gitCall{}, nil, err
	}
	if call, err = e.worktreeGit(ctx, checkout, store, index, filepath.Join(store, "objects")); err != nil {
		release()
		return gitCall{}, nil, err
	}
	return call, release, nil
}

// gitStaged runs a Git command with a server-owned scratch repository,
// worktree, and index. The checkout's own Git database is never consulted.
func (e *Engine) gitStaged(ctx context.Context, workTree, index string, limit int, args ...string) (string, bool, error) {
	return e.gitWorktree(ctx, workTree, filepath.Dir(index), index, limit, args...)
}

// boundedBuffer keeps the first limit bytes written to it and reports whether
// anything was dropped. A negative limit means unbounded output.
type boundedBuffer struct {
	buf   []byte
	limit int
	over  bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.limit < 0 {
		b.buf = append(b.buf, p...)
		return len(p), nil
	}
	switch room := b.limit - len(b.buf); {
	case room >= len(p):
		b.buf = append(b.buf, p...)
	case room > 0:
		b.buf = append(b.buf, p[:room]...)
		b.over = true
	case len(p) > 0:
		b.over = true
	}
	return len(p), nil
}

func (e *Engine) checkoutRunID(checkout string) (domain.RunID, error) {
	rel, err := filepath.Rel(e.cfg.CheckoutsDir, checkout)
	if err != nil || rel == "." || strings.ContainsRune(rel, filepath.Separator) {
		return "", ErrCheckoutNotFound
	}
	if err := validateID(rel); err != nil {
		return "", fmt.Errorf("gitengine: checkout path has invalid session id: %w", err)
	}
	return domain.RunID(rel), nil
}

// writeCheckoutRef sets ref in a checkout's opened .git to commit without
// git, as a loose ref file written never through a link. It fails when the
// ref's value is not old, or the ref exists while old is empty. ref is a ref
// under refs/, or HEAD when it is detached. check, when set, runs under the
// ref's lock right before the ref is put in place. No reflog entry is
// written.
func writeCheckoutRef(gitDir *os.Root, ref, commit, old string, check func() error) (err error) {
	if (ref != "HEAD" && !validCheckoutRef(ref)) || !validObjectID(commit) || (old != "" && !validObjectID(old)) {
		return fmt.Errorf("gitengine: write checkout ref %q: %w", ref, ErrInvalidObjectID)
	}
	dir, err := rootfs.OpenRoot(gitDir, ".")
	if err != nil {
		return err
	}
	parts := strings.Split(ref, "/")
	for _, part := range parts[:len(parts)-1] {
		if mkErr := dir.Mkdir(part, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			_ = dir.Close()
			return fmt.Errorf("gitengine: write checkout ref %s: %w", ref, mkErr)
		}
		next, openErr := rootfs.OpenRoot(dir, part)
		_ = dir.Close()
		if openErr != nil {
			return fmt.Errorf("gitengine: write checkout ref %s: %w", ref, openErr)
		}
		dir = next
	}
	defer func() { _ = dir.Close() }()
	name := parts[len(parts)-1]
	lock, err := dir.OpenFile(name+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("gitengine: lock checkout ref %s: %w", ref, err)
	}
	defer func() {
		if err != nil {
			_ = lock.Close()
			_ = dir.Remove(name + ".lock")
		}
	}()
	current, err := resolveRefIn(gitDir, ref)
	if errors.Is(err, os.ErrNotExist) {
		current, err = "", nil
	}
	if err != nil {
		return fmt.Errorf("gitengine: read checkout ref %s: %w", ref, err)
	}
	if current != old {
		return fmt.Errorf("gitengine: checkout ref %s is %q, expected %q", ref, current, old)
	}
	if _, err = lock.WriteString(commit + "\n"); err != nil {
		return fmt.Errorf("gitengine: write checkout ref %s: %w", ref, err)
	}
	if err = lock.Close(); err != nil {
		return fmt.Errorf("gitengine: write checkout ref %s: %w", ref, err)
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	if err = dir.Rename(name+".lock", name); err != nil {
		return fmt.Errorf("gitengine: write checkout ref %s: %w", ref, err)
	}
	return nil
}

// resolveRefIn is resolveCheckoutRef in a checkout's opened .git.
func resolveRefIn(gitDir *os.Root, ref string) (string, error) {
	loose, err := readGitFile(gitDir, ref, maxCheckoutRefBytes)
	if err == nil {
		return strings.TrimSpace(string(loose)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	packed, err := readGitFile(gitDir, "packed-refs", maxCheckoutPackedRefsBytes)
	if err != nil {
		return "", err
	}
	if value := packedRefValue(string(packed), ref); value != "" {
		return value, nil
	}
	return "", fmt.Errorf("%s is unavailable: %w", ref, os.ErrNotExist)
}
