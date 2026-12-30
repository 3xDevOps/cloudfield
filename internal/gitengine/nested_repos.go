package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// checkoutTree is a checkout's root and the path it resolves to on the
// host, against which an absolute gitdir is matched.
type checkoutTree struct {
	root *os.Root
	real string
}

func (e *Engine) openCheckoutTree(workTree string) (checkoutTree, error) {
	root, err := e.openCheckoutRoot(workTree)
	if err != nil {
		return checkoutTree{}, err
	}
	real, err := filepath.EvalSymlinks(workTree)
	if err != nil {
		real = workTree
	}
	return checkoutTree{root: root, real: real}, nil
}

// repoAt classifies dir's .git entry as git's own repository check does,
// through the root: a .git folder, or a "gitdir:" file naming a folder
// inside the checkout, that holds HEAD, objects and refs makes dir a
// repository, with that folder as gitDir. A .git link, or a gitdir outside
// the checkout, also makes dir a repository, one whose git folder is not
// read. Anything else is no repository, and git walks dir as a plain
// folder.
func (t checkoutTree) repoAt(dir string) (gitDir string, repo bool) {
	folder, err := rootfs.OpenRoot(t.root, dir)
	if err != nil {
		return "", false
	}
	info, err := folder.Lstat(".git")
	_ = folder.Close()
	if err != nil {
		return "", false
	}
	gitDir = path.Join(dir, ".git")
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return "", true
	case info.Mode().IsRegular():
		link, ok := readWorktreeRecord(t.root, gitDir)
		target, isLink := strings.CutPrefix(link, "gitdir: ")
		if !ok || !isLink {
			return "", false
		}
		var inside bool
		if gitDir, inside = t.inside(dir, target); !inside {
			return "", true
		}
	case !info.IsDir():
		return "", false
	}
	if !t.isGitDir(gitDir) {
		return "", false
	}
	return gitDir, true
}

// inside maps target, a path a file in folder dir names, to a path below
// the root; inside is false when it leads outside the checkout.
func (t checkoutTree) inside(dir, target string) (string, bool) {
	if !filepath.IsAbs(target) {
		p := path.Join(dir, target)
		return p, p != ".." && !strings.HasPrefix(p, "../")
	}
	rel, err := filepath.Rel(t.real, filepath.Clean(target))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// isGitDir is git's repository check of the folder p: a HEAD naming a ref
// or a commit, and objects and refs folders, in the folder its commondir
// file names when it has one.
func (t checkoutTree) isGitDir(p string) bool {
	head, err := readRootFile(t.root, path.Join(p, "HEAD"), maxCheckoutHeadBytes)
	if err != nil {
		return false
	}
	if value := strings.TrimSpace(string(head)); !strings.HasPrefix(value, "ref: refs/") && !validObjectID(value) {
		return false
	}
	common, inside := t.commonDir(p)
	if !inside {
		return false
	}
	for _, name := range []string{"objects", "refs"} {
		folder, openErr := rootfs.OpenRoot(t.root, path.Join(common, name))
		if openErr != nil {
			return false
		}
		_ = folder.Close()
	}
	return true
}

// commonDir is the folder holding the shared refs and objects of the git
// folder p: the one its commondir file names, or p itself. inside is false
// when that folder is outside the checkout.
func (t checkoutTree) commonDir(p string) (string, bool) {
	data, err := readRootFile(t.root, path.Join(p, "commondir"), maxWorktreeRecordBytes)
	if err != nil {
		return p, true
	}
	return t.inside(p, strings.TrimSpace(string(data)))
}

func readRootFile(root *os.Root, name string, limit int64) ([]byte, error) {
	file, err := rootfs.Open(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("gitengine: %s exceeds %d bytes", name, limit)
	}
	return data, err
}

// leaveOutGitlinks returns git add's args with every gitlink path of the
// index left out by pathspec, whatever is on disk there, since git add
// would look inside a folder at such a path, and the index records that
// stand in for what git add would have staged there, for recordGitlinks.
// Gitlinks inside skip, the linked worktrees already left out, are passed
// over. It refuses an index holding a gitlink at a path that is not in
// canonical form, or at stage 0 and a higher stage at once.
func (e *Engine) leaveOutGitlinks(ctx context.Context, workTree string, call gitCall, skip, args []string) ([]string, []string, error) {
	tree, err := e.openCheckoutTree(workTree)
	if errors.Is(err, fs.ErrNotExist) {
		return args, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("gitengine: open checkout for nested repositories: %w", err)
	}
	defer func() { _ = tree.root.Close() }()
	gitlinks, err := e.indexGitlinks(ctx, call)
	if err != nil {
		return nil, nil, err
	}
	var dirs, records []string
	for _, gitlink := range gitlinks {
		if !canonicalPath(gitlink.path) {
			return nil, nil, fmt.Errorf("gitengine: the index holds a gitlink at %q, which is not a canonical path", gitlink.path)
		}
		if gitlink.staged && gitlink.conflicted {
			return nil, nil, fmt.Errorf("gitengine: the index holds %q at stage 0 and in conflict", gitlink.path)
		}
		if under(gitlink.path, skip) {
			continue
		}
		dirs = append(dirs, gitlink.path)
		if gitlink.flagged {
			continue
		}
		record, recordErr := e.gitlinkRecord(ctx, tree, call, gitlink)
		if recordErr != nil {
			return nil, nil, recordErr
		}
		if record != "" {
			records = append(records, record)
		}
	}
	return excludePathspecs(args, dirs), records, nil
}

// gitlinkRecord is the index record standing in for what git add would
// stage at gitlink's path, read through the root without following a
// link, or empty to keep the index's: in a folder, the commit its
// repository has checked out when the root's reader resolves one other
// than the index's; nothing, a link or a file under a link, a removal; a
// link, its target; a file, its content, hashed for its path as git add
// hashes it. A gitlink in conflict whose folder's commit cannot be read
// is kept in conflict.
func (e *Engine) gitlinkRecord(ctx context.Context, tree checkoutTree, call gitCall, gitlink indexGitlink) (string, error) {
	parent, err := openGitlinkParent(tree.root, path.Dir(gitlink.path))
	if err != nil {
		return "", fmt.Errorf("gitengine: open the folder of gitlink path %q: %w", gitlink.path, err)
	}
	if parent == nil {
		return removalRecord(gitlink), nil
	}
	defer func() { _ = parent.Close() }()
	name := path.Base(gitlink.path)
	info, err := parent.Lstat(name)
	switch {
	case gone(err):
		return removalRecord(gitlink), nil
	case err != nil:
		return "", fmt.Errorf("gitengine: inspect gitlink path %q: %w", gitlink.path, err)
	case info.IsDir():
		var head string
		if gitDir, repo := tree.repoAt(gitlink.path); repo && gitDir != "" {
			head = tree.nestedHead(gitDir)
		}
		if head == "" || !gitlink.conflicted && head == gitlink.id {
			return "", nil
		}
		return "160000 " + head + "\t" + gitlink.path + "\x00", nil
	case info.Mode()&os.ModeSymlink != 0:
		target, linkErr := parent.Readlink(name)
		if linkErr != nil {
			return "", fmt.Errorf("gitengine: read link at gitlink path %q: %w", gitlink.path, linkErr)
		}
		id, hashErr := e.hashBlob(ctx, call, strings.NewReader(target), "--no-filters")
		if hashErr != nil {
			return "", hashErr
		}
		return "120000 " + id + "\t" + gitlink.path + "\x00", nil
	case info.Mode().IsRegular():
		file, openErr := rootfs.Open(parent, name)
		if openErr != nil {
			return "", fmt.Errorf("gitengine: open file at gitlink path %q: %w", gitlink.path, openErr)
		}
		defer func() { _ = file.Close() }()
		id, hashErr := e.hashBlob(ctx, call, file, "--path="+gitlink.path)
		if hashErr != nil {
			return "", hashErr
		}
		mode := "100644"
		if info.Mode()&0o100 != 0 {
			mode = "100755"
		}
		return mode + " " + id + "\t" + gitlink.path + "\x00", nil
	}
	return "", fmt.Errorf("gitengine: gitlink path %q holds a special file", gitlink.path)
}

// openGitlinkParent opens dir below root one folder at a time without
// following a link. It returns nil when dir is gone for git add: a part is
// missing, a link, or not a folder.
func openGitlinkParent(root *os.Root, dir string) (*os.Root, error) {
	current, err := rootfs.OpenRoot(root, ".")
	if err != nil || dir == "." {
		return current, err
	}
	for part := range strings.SplitSeq(dir, "/") {
		info, statErr := current.Lstat(part)
		if gone(statErr) || statErr == nil && !info.IsDir() {
			_ = current.Close()
			return nil, nil
		}
		if statErr != nil {
			_ = current.Close()
			return nil, statErr
		}
		next, openErr := rootfs.OpenRoot(current, part)
		_ = current.Close()
		if openErr != nil {
			return nil, openErr
		}
		current = next
	}
	return current, nil
}

// gone reports whether err says a path is missing, as git add sees it.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// removalRecord removes gitlink's path from the index, as git add -A does
// for a path that is gone.
func removalRecord(gitlink indexGitlink) string {
	return "0 " + strings.Repeat("0", len(gitlink.id)) + "\t" + gitlink.path + "\x00"
}

// hashBlob writes the content of input as a blob of the object database
// git runs with, as git add would, and returns its id.
func (e *Engine) hashBlob(ctx context.Context, call gitCall, input io.Reader, option string) (string, error) {
	if name, filtered := strings.CutPrefix(option, "--path="); filtered {
		if _, _, probeErr := e.runGitWith(ctx, call, nil, 0, "--attr-source="+call.attributes, "--version"); probeErr != nil {
			dir, err := os.MkdirTemp(call.gitDir, "attributes-")
			if err != nil {
				return "", fmt.Errorf("gitengine: prepare attribute directory: %w", err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			call.argv = append(call.argv, "-C", dir, "--work-tree", dir)
			call.env = append(call.env, "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
			if err = e.writeHashAttributes(ctx, call, dir, name); err != nil {
				return "", err
			}
		}
	}
	cmd := e.gitCommand(ctx, call.view, slices.Concat(call.argv, []string{"hash-object", "-w", "--stdin", option})...)
	cmd.Env = call.env
	cmd.Stdin = input
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gitengine: git hash-object: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	id := strings.TrimSpace(string(out))
	if !validObjectID(id) {
		return "", fmt.Errorf("gitengine: git hash-object returned %q", id)
	}
	return id, nil
}

// Git 2.39 hash-object reads attributes relative to its current directory
// and ignores GIT_ATTR_SOURCE. Supply only regular fork-point rule files
// on the path to the blob, without checking out links or running filters.
func (e *Engine) writeHashAttributes(ctx context.Context, call gitCall, dir, name string) error {
	if !canonicalPath(name) {
		return fmt.Errorf("gitengine: invalid blob path %q", name)
	}
	args := []string{"--literal-pathspecs", "ls-tree", "-z", call.attributes, "--"}
	for parent := path.Dir(name); ; parent = path.Dir(parent) {
		args = append(args, path.Join(parent, ".gitattributes"))
		if parent == "." {
			break
		}
	}
	listing, over, err := e.runGitWith(ctx, call, nil, maxRestoreListing, args...)
	if err != nil {
		return err
	}
	if over {
		return fmt.Errorf("gitengine: attribute listing exceeds %d bytes", maxRestoreListing)
	}
	remaining := maxRuleBytes
	for line := range strings.SplitSeq(listing, "\x00") {
		meta, rule, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		if !canonicalPath(rule) || path.Base(rule) != ".gitattributes" {
			return fmt.Errorf("gitengine: invalid attribute path %q", rule)
		}
		data, truncated, readErr := e.runGitWith(ctx, call, nil, remaining, "cat-file", "blob", fields[2])
		if readErr != nil {
			return readErr
		}
		if truncated {
			return fmt.Errorf("gitengine: attribute files exceed %d bytes", maxRuleBytes)
		}
		remaining -= len(data)
		dest := filepath.Join(dir, rule)
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return fmt.Errorf("gitengine: prepare %q: %w", rule, err)
		}
		if err = os.WriteFile(dest, []byte(data), 0600); err != nil {
			return fmt.Errorf("gitengine: write %q: %w", rule, err)
		}
	}
	return nil
}

// canonicalPath reports whether name is a clean relative path, as git
// writes paths into an index.
func canonicalPath(name string) bool {
	if name == "" || path.IsAbs(name) || path.Clean(name) != name || strings.ContainsRune(name, 0) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// recordGitlinks writes records into the index git add staged.
func (e *Engine) recordGitlinks(ctx context.Context, call gitCall, records []string) error {
	if len(records) == 0 {
		return nil
	}
	_, _, err := e.runGitWith(ctx, call, []byte(strings.Join(records, "")), 0, "update-index", "-z", "--index-info")
	return err
}

// excludePathspecs appends a pathspec to args leaving out each of dirs.
func excludePathspecs(args, dirs []string) []string {
	if len(dirs) == 0 {
		return args
	}
	args = slices.Clone(args)
	if !slices.Contains(args, "--") {
		args = append(args, "--")
	}
	if args[len(args)-1] == "--" {
		args = append(args, ":(top)")
	}
	for _, dir := range dirs {
		args = append(args, ":(top,exclude,literal)"+dir)
	}
	return args
}

// indexGitlink is one gitlink path of the index: its commit, whether the
// index holds it at stage 0, marks it assume-unchanged or skip-worktree,
// or holds it in conflict.
type indexGitlink struct {
	path, id                    string
	staged, flagged, conflicted bool
}

// indexGitlinks reads the gitlinks of the index from a streamed
// `ls-files -z -s -v`, keeping nothing else.
func (e *Engine) indexGitlinks(ctx context.Context, call gitCall) ([]indexGitlink, error) {
	cmd := e.gitCommand(ctx, call.view, slices.Concat(call.argv, []string{"ls-files", "-z", "-s", "-v"})...)
	cmd.Env = call.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	byPath := make(map[string]*indexGitlink)
	records := bufio.NewReader(stdout)
	for {
		record, readErr := records.ReadString(0)
		// "<tag> <mode> <id> <stage>\t<path>": a lowercase tag is
		// assume-unchanged, S skip-worktree.
		if meta, name, ok := strings.Cut(strings.TrimSuffix(record, "\x00"), "\t"); ok {
			if fields := strings.Fields(meta); len(fields) == 4 && fields[1] == "160000" {
				tag, stage := fields[0], fields[3]
				gitlink := byPath[name]
				if gitlink == nil {
					gitlink = &indexGitlink{path: name, id: fields[2]}
					byPath[name] = gitlink
				}
				if stage == "0" {
					gitlink.staged, gitlink.id = true, fields[2]
					gitlink.flagged = tag == "S" || tag != strings.ToUpper(tag)
				} else {
					gitlink.conflicted = true
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	gitlinks := make([]indexGitlink, 0, len(byPath))
	for _, gitlink := range byPath {
		gitlinks = append(gitlinks, *gitlink)
	}
	slices.SortFunc(gitlinks, func(a, b indexGitlink) int { return strings.Compare(a.path, b.path) })
	return gitlinks, nil
}

// nestedHead reads the commit the git folder gitDir has checked out, or
// empty when it cannot be read inside the root: HEAD from gitDir, a branch
// from the folder holding its shared refs.
func (t checkoutTree) nestedHead(gitDir string) string {
	common, inside := t.commonDir(gitDir)
	if !inside {
		return ""
	}
	_, head, err := resolveHEAD(func(name string, limit int64) ([]byte, error) {
		if name == "HEAD" {
			return readRootFile(t.root, path.Join(gitDir, name), limit)
		}
		return readRootFile(t.root, path.Join(common, name), limit)
	})
	if err != nil {
		return ""
	}
	return head
}

// maxNestedRepos bounds the nested repositories one check reads, those
// inside them included.
const maxNestedRepos = 64

// nestedWork lists what the repository at dir, a gitlink path of the
// checkout or of a repository inside it, holds that deleting the checkout
// would lose. It holds commits when its HEAD or a local branch is at a
// commit that is neither recorded, the commit the history holding dir
// records there, nor the tip of one of its remote-tracking refs; and
// changes when it has a stash, an operation in progress, or an index or
// files that differ from its HEAD (nestedChanges). The repositories inside
// one that holds neither are read too, each against the commit its index
// records. A repository it cannot tell about is an error, which keeps the
// checkout. left counts down the repositories it may still read.
func (e *Engine) nestedWork(ctx context.Context, key domain.RunID, checkout string, tree checkoutTree, dir, recorded string, left *int) ([]UncarriedWork, error) {
	gitDir, repo := tree.repoAt(dir)
	if !repo {
		return nil, nil
	}
	if *left--; *left < 0 {
		return nil, fmt.Errorf("gitengine: the checkout holds more than the %d nested repositories the check reads", maxNestedRepos)
	}
	fail := func(err error) error {
		return fmt.Errorf("gitengine: nested repository %q: %w", dir, err)
	}
	if gitDir == "" {
		return nil, fail(errors.New("its git folder is a link or lies outside the checkout"))
	}
	common, _ := tree.commonDir(gitDir)
	gitRoot, err := rootfs.OpenRoot(tree.root, gitDir)
	if err != nil {
		return nil, fail(err)
	}
	defer func() { _ = gitRoot.Close() }()
	commonRoot, err := rootfs.OpenRoot(tree.root, common)
	if err != nil {
		return nil, fail(err)
	}
	defer func() { _ = commonRoot.Close() }()
	if _, err = commonRoot.Lstat("worktrees"); err == nil {
		return nil, fail(errors.New("it has linked worktrees, which the check does not read"))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fail(err)
	}
	head := tree.nestedHead(gitDir)
	if head == "" {
		return nil, fail(errors.New("its HEAD cannot be read"))
	}
	remotes, err := checkoutRefs(commonRoot, "refs/remotes")
	if err != nil {
		return nil, fail(err)
	}
	branches, err := checkoutRefs(commonRoot, "refs/heads")
	if err != nil {
		return nil, fail(err)
	}
	tips := slices.Collect(maps.Values(remotes))
	held := func(id string) bool { return id == recorded || slices.Contains(tips, id) }
	var found []UncarriedWork
	if !held(head) || slices.ContainsFunc(slices.Collect(maps.Values(branches)), func(tip string) bool { return tip != head && !held(tip) }) {
		found = append(found, UncarriedWork{Kind: uncarriedNestedCommits, Name: dir})
	}
	ops, err := checkoutOperationsIn(gitRoot, "", "")
	if err != nil {
		return nil, fail(err)
	}
	stashes, err := checkoutStashes(commonRoot)
	if err != nil {
		return nil, fail(err)
	}
	changed := len(ops) > 0 || len(stashes) > 0
	var gitlinks []indexGitlink
	if !changed {
		if changed, gitlinks, err = e.nestedChanges(ctx, key, checkout, tree, dir, gitRoot, common, head); err != nil {
			return nil, fail(err)
		}
	}
	if changed {
		found = append(found, UncarriedWork{Kind: uncarriedNestedChanges, Name: dir})
	}
	if len(found) > 0 {
		return found, nil
	}
	for _, gitlink := range gitlinks {
		inner, innerErr := e.nestedWork(ctx, key, checkout, tree, path.Join(dir, gitlink.path), gitlink.id, left)
		if innerErr != nil {
			return nil, innerErr
		}
		found = append(found, inner...)
	}
	return found, nil
}

// nestedChanges reports whether the index or the files of the repository
// at dir differ from its HEAD head, as git status lists them, untracked
// files that are not ignored included, and returns the gitlinks of its
// index. gitDir is its git folder and common the one holding its objects.
// Git reads a copy of the index, with a server-owned git folder, and never
// the repository's objects: the tree of the index is compared with the one
// commitTree reads from head.
func (e *Engine) nestedChanges(ctx context.Context, key domain.RunID, checkout string, tree checkoutTree, dir string, gitDir *os.Root, common, head string) (bool, []indexGitlink, error) {
	data, mtime, err := readIndexFile(gitDir, filepath.Join(checkout, dir), "index")
	if err != nil {
		return false, nil, err
	}
	index := checkoutIndex{data: data, mtime: mtime, sharedName: sharedIndexName(data, len(head)/2)}
	if index.sharedName != "" {
		if index.shared, _, err = readIndexFile(gitDir, filepath.Join(checkout, dir), index.sharedName); err != nil {
			return false, nil, err
		}
	}
	scratch, err := e.scratchBeside(key, "nested")
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	copied := filepath.Join(scratch, "index")
	call, err := e.worktreeGit(ctx, checkout, scratch, copied, filepath.Join(scratch, "objects"))
	if err != nil {
		return false, nil, err
	}
	if err = writeIndexCopy(index, copied); err != nil {
		return false, nil, err
	}
	// worktreeGit sets the checkout's exclude file and attributes, which
	// are not this repository's: git reads its own from its files.
	if err = os.Remove(filepath.Join(scratch, "info", "exclude")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	call.env = slices.DeleteFunc(call.env, func(v string) bool { return strings.HasPrefix(v, "GIT_ATTR_SOURCE=") })
	work := []string{"--work-tree", filepath.Join(checkout, dir)}
	listed, over, err := e.runGitWith(ctx, call, nil, 1, append(work, "ls-files", "-z", "-m", "-d", "-o", "--exclude-standard", "--directory", "--no-empty-directory")...)
	if err != nil || listed != "" || over {
		return listed != "" || over, nil, err
	}
	written, _, err := e.runGitWith(ctx, call, nil, 128, append(work, "write-tree", "--missing-ok")...)
	if err != nil {
		return false, nil, err
	}
	objects, err := rootfs.OpenRoot(tree.root, path.Join(common, "objects"))
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = objects.Close() }()
	headTree, err := commitTree(ctx, objects, head)
	if err != nil || strings.TrimSpace(written) != headTree {
		return err == nil, nil, err
	}
	gitlinks, err := e.indexGitlinks(ctx, call)
	return false, gitlinks, err
}

// under reports whether name is one of dirs or inside one.
func under(name string, dirs []string) bool {
	for _, dir := range dirs {
		if name == dir || strings.HasPrefix(name, dir+"/") {
			return true
		}
	}
	return false
}
