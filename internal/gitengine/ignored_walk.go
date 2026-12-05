package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// checkoutListing is what listCheckoutPaths finds below a folder, as git
// ls-files would list it: the index's paths (--cached), the untracked
// files git does not ignore, with each folder that may be a repository of
// its own as "name/" (--others), and the ignored records (--others
// --ignored --directory).
type checkoutListing struct {
	tracked, untracked, ignored []string
}

// listCheckoutPaths is checkoutPaths's walk of workTree from dir, skipping
// the folders in skip. Like git it lists each untracked ignored file and
// each untracked ignored folder with a trailing slash without walking into
// it, walks a folder holding a tracked file even when it is ignored, and
// also lists, with a trailing slash, an untracked folder whose entries are
// all ignored. It leaves out gitlinks, special files, and the inside of
// every folder nestedAt takes as a repository, tracked or not, which is
// listed as "name/" in place of its tracked paths.
func (e *Engine) listCheckoutPaths(ctx context.Context, workTree string, argv, env, skip []string, dir string) (checkoutListing, error) {
	if under(dir, skip) {
		return checkoutListing{}, nil
	}
	w, err := e.walkCheckout(ctx, workTree, argv, env, skip, dir)
	if err != nil {
		return checkoutListing{}, err
	}
	listing, idx := w.listing, w.idx
	for name := range idx.tracked {
		if (dir == "." || strings.HasPrefix(name, dir+"/")) && !under(name, skip) && !under(name, w.boundaries) {
			listing.tracked = append(listing.tracked, name)
		}
	}
	for _, b := range w.boundaries {
		if !w.untracked(b) && (dir == "." || strings.HasPrefix(b, dir+"/")) {
			listing.tracked = append(listing.tracked, b+"/")
		}
	}
	return *listing, nil
}

// walkCheckout walks workTree from dir as listCheckoutPaths does and
// returns the finished walk.
func (e *Engine) walkCheckout(ctx context.Context, workTree string, argv, env, skip []string, dir string) (*walker, error) {
	tree, err := e.openCheckoutTree(workTree)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout for its paths: %w", err)
	}
	defer func() { _ = tree.root.Close() }()
	idx, err := e.readIndexPaths(ctx, argv, env)
	if err != nil {
		return nil, err
	}
	checks := e.ignoreChecks(ctx, argv, env)
	w := &walker{tree: tree, check: checks, skip: skip, idx: idx, listing: &checkoutListing{}, ignoredDirs: map[string]bool{}}
	err = w.walkFrom(dir)
	if closeErr := checks.close(); err == nil {
		err = closeErr
	}
	return w, err
}

func (e *Engine) ignoreChecks(ctx context.Context, argv, env []string) *ignoreChecks {
	return &ignoreChecks{
		start: func(workTree string) (*ignoreCheck, error) { return e.startIgnoreCheck(ctx, argv, env, workTree) },
		blob:  func(id string) ([]byte, error) { return e.readIgnoreBlob(ctx, argv, env, id) },
	}
}

// frame is a folder on the walk's current path, open through its parent.
// fromIndex is set when git would read its .gitignore, or an enclosing
// folder's, from the index; mirrored once its rules are in the rule tree.
type frame struct {
	folder              *os.Root
	dir                 string
	fromIndex, mirrored bool
}

type walker struct {
	tree       checkoutTree
	check      *ignoreChecks
	skip       []string
	idx        indexPaths
	listing    *checkoutListing
	stack      []frame
	boundaries []string
	// ignoredDirs are the folders git ignores that the walk looked into
	// for the paths the index holds there.
	ignoredDirs map[string]bool
}

// untracked reports whether the index holds nothing at or below dir.
func (w *walker) untracked(dir string) bool {
	return !w.idx.tracked[dir] && !w.idx.holdsTracked[dir]
}

// push makes folder, at dir, the walk's current folder. git reads a
// skip-worktree .gitignore it cannot open from the index.
func (w *walker) push(folder *os.Root, dir string) {
	f := frame{folder: folder, dir: dir}
	if n := len(w.stack); n > 0 {
		f.fromIndex = w.stack[n-1].fromIndex
	}
	if _, sparse := w.idx.sparseIgnores[dir]; sparse && !regularIn(folder, ".gitignore") {
		f.fromIndex = true
	}
	w.stack = append(w.stack, f)
}

func (w *walker) pop() {
	_ = w.stack[len(w.stack)-1].folder.Close()
	w.stack = w.stack[:len(w.stack)-1]
}

func regularIn(folder *os.Root, name string) bool {
	info, err := folder.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

// ignored asks git which of paths, entries of the current folder, are
// ignored; dirs are those among them that are folders. Below a folder
// whose rules come from the index, git matches them against the rule
// tree instead of the checkout.
func (w *walker) ignored(paths, dirs []string) (map[string]bool, error) {
	if !w.stack[len(w.stack)-1].fromIndex {
		return w.check.ask(false, paths)
	}
	if err := w.mirror(dirs); err != nil {
		return nil, err
	}
	return w.check.ask(true, paths)
}

// mirror writes into the rule tree the .gitignore of each folder on the
// walk's path, read through the folder's handle or, when git would, from
// the index, and creates dirs there so that git matches them as folders.
func (w *walker) mirror(dirs []string) error {
	rules, err := w.check.ruleTree()
	if err != nil {
		return err
	}
	for i := range w.stack {
		f := &w.stack[i]
		if f.mirrored {
			continue
		}
		f.mirrored = true
		var content []byte
		if content, err = w.ownRules(*f); err != nil {
			return err
		}
		target := filepath.Join(rules, filepath.FromSlash(f.dir))
		if err = os.MkdirAll(target, 0o700); err != nil {
			return fmt.Errorf("gitengine: ignore rules of %s: %w", f.dir, err)
		}
		if content != nil {
			if err = os.WriteFile(filepath.Join(target, ".gitignore"), content, 0o600); err != nil {
				return fmt.Errorf("gitengine: ignore rules of %s: %w", f.dir, err)
			}
		}
	}
	for _, dir := range dirs {
		if err = os.MkdirAll(filepath.Join(rules, filepath.FromSlash(dir)), 0o700); err != nil {
			return fmt.Errorf("gitengine: ignore rules of %s: %w", dir, err)
		}
	}
	return nil
}

// ownRules is the content of f's .gitignore as git reads it: the regular
// file reached without a link, else a skip-worktree copy in the index.
func (w *walker) ownRules(f frame) ([]byte, error) {
	content, err := readRootFile(f.folder, ".gitignore", maxIgnoreRulesBytes)
	if err == nil || !missingOrWrongType(err) {
		return content, err
	}
	if id, sparse := w.idx.sparseIgnores[f.dir]; sparse {
		return w.check.blob(id)
	}
	return nil, nil
}

// walkFrom walks dir, reached as the walk from the top would reach it:
// git is asked about each folder on the way only once its parent is known
// to be a folder that is no repository, and the first that is ignored,
// may be a repository, or is no folder ends the walk.
func (w *walker) walkFrom(dir string) error {
	root, err := rootfs.OpenRoot(w.tree.root, ".")
	if err != nil {
		return fmt.Errorf("gitengine: open checkout: %w", err)
	}
	w.push(root, ".")
	defer func() {
		for len(w.stack) > 0 {
			w.pop()
		}
	}()
	if dir != "." {
		parts := strings.Split(dir, "/")
		for i, part := range parts {
			next, nextErr := w.enterPrefix(part, strings.Join(parts[:i+1], "/"))
			if next == nil || nextErr != nil {
				return nextErr
			}
			w.push(next, strings.Join(parts[:i+1], "/"))
		}
	}
	entries, ignored, boundary, err := w.walk(dir)
	switch {
	case err != nil:
		return err
	case boundary:
		w.boundary(dir)
	case dir != "." && w.untracked(dir) && entries > 0 && ignored == entries:
		w.listing.ignored = append(w.listing.ignored, dir+"/")
	}
	return nil
}

// enterPrefix opens the folder name in the current folder, at p, for
// walkFrom; a nil folder ends the walk.
func (w *walker) enterPrefix(name, p string) (*os.Root, error) {
	if under(p, w.skip) || w.idx.gitlinks[p] != "" {
		return nil, nil
	}
	parent := w.stack[len(w.stack)-1].folder
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: inspect %s: %w", p, err)
	}
	ignored, err := w.ignored([]string{p}, []string{p})
	if err != nil {
		return nil, err
	}
	if ignored[p] && !w.idx.holdsTracked[p] {
		if !w.idx.tracked[p] {
			w.listing.ignored = append(w.listing.ignored, p+"/")
		}
		return nil, nil
	}
	folder, err := rootfs.OpenRoot(parent, name)
	if missingOrWrongType(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open %s: %w", p, err)
	}
	if w.tree.nestedAt(folder, p) {
		_ = folder.Close()
		w.boundary(p)
		return nil, nil
	}
	return folder, nil
}

// boundary records the folder p as one that may be a repository of its
// own: none of its tracked paths is listed, and an untracked one is listed
// as "p/" as git lists a nested repository.
func (w *walker) boundary(p string) {
	w.boundaries = append(w.boundaries, p)
	if w.untracked(p) {
		w.listing.untracked = append(w.listing.untracked, p+"/")
	}
}

// missingOrWrongType reports an open that failed because the path is
// missing, or is not, reached without a link, the type asked for.
func missingOrWrongType(err error) bool {
	return gone(err) || errors.Is(err, rootfs.ErrWrongType)
}

// walk lists the current folder, at dir, into the listing: it returns how
// many entries it counted and how many of them are ignored, or boundary
// when a .git that makes dir a possible repository appeared after it was
// classified, in which case nothing of it is listed.
func (w *walker) walk(dir string) (entries, ignoredEntries int, boundary bool, err error) {
	folder := w.stack[len(w.stack)-1].folder
	file, err := folder.Open(".")
	if err != nil {
		return 0, 0, false, fmt.Errorf("gitengine: open %s: %w", dir, err)
	}
	list, err := file.ReadDir(-1)
	_ = file.Close()
	if err != nil {
		return 0, 0, false, fmt.Errorf("gitengine: list %s: %w", dir, err)
	}
	type candidate struct {
		name, path string
		dir        bool
	}
	var batch []candidate
	var paths, dirs []string
	for _, entry := range list {
		p := path.Join(dir, entry.Name())
		kind := entry.Type()
		if entry.Name() == ".git" {
			if dir != "." && w.tree.nestedAt(folder, dir) {
				return 0, 0, true, nil
			}
			continue
		}
		// git leaves sockets, FIFOs and devices out.
		if under(p, w.skip) || !kind.IsDir() && !kind.IsRegular() && kind&fs.ModeSymlink == 0 {
			continue
		}
		entries++
		if kind.IsDir() && w.idx.gitlinks[p] == "" || !kind.IsDir() && !w.idx.tracked[p] {
			batch = append(batch, candidate{entry.Name(), p, kind.IsDir()})
			paths = append(paths, p)
			if kind.IsDir() {
				dirs = append(dirs, p)
			}
		}
	}
	ignored, err := w.ignored(paths, dirs)
	if err != nil {
		return 0, 0, false, err
	}
	for _, c := range batch {
		switch {
		case !c.dir && ignored[c.path]:
			w.listing.ignored = append(w.listing.ignored, c.path)
			ignoredEntries++
		case !c.dir:
			w.listing.untracked = append(w.listing.untracked, c.path)
		case ignored[c.path] && w.idx.tracked[c.path]:
			// git lists nothing for an ignored folder where the index
			// holds a file, but git add reads its .git.
			if folder, openErr := rootfs.OpenRoot(w.stack[len(w.stack)-1].folder, c.name); openErr == nil {
				if w.tree.nestedAt(folder, c.path) {
					w.ignoredDirs[c.path] = true
					w.boundary(c.path)
				}
				_ = folder.Close()
			}
		case ignored[c.path] && !w.idx.holdsTracked[c.path]:
			w.listing.ignored = append(w.listing.ignored, c.path+"/")
			ignoredEntries++
		default:
			if ignored[c.path] {
				w.ignoredDirs[c.path] = true
			}
			allIgnored, enterErr := w.enter(c.name, c.path)
			if enterErr != nil {
				return 0, 0, false, enterErr
			}
			if allIgnored {
				ignoredEntries++
			}
		}
	}
	return entries, ignoredEntries, false, nil
}

// enter walks the folder name in the current folder, at p, which git does
// not take as ignored as a whole, and reports whether it is listed as
// ignored because all its entries are. A folder that may be a repository
// of its own, even one holding tracked files, is not walked into.
func (w *walker) enter(name, p string) (allIgnored bool, err error) {
	folder, err := rootfs.OpenRoot(w.stack[len(w.stack)-1].folder, name)
	if missingOrWrongType(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("gitengine: open %s: %w", p, err)
	}
	if w.tree.nestedAt(folder, p) {
		_ = folder.Close()
		w.boundary(p)
		return false, nil
	}
	w.push(folder, p)
	entries, ignored, boundary, err := w.walk(p)
	w.pop()
	switch {
	case err != nil:
		return false, err
	case boundary:
		w.boundary(p)
	case w.untracked(p) && entries > 0 && ignored == entries:
		w.listing.ignored = append(w.listing.ignored, p+"/")
		return true, nil
	}
	return false, nil
}

// nestedAt reports whether git may take folder, at dir, as a repository of
// its own. Only what reading through the root proves git rejects is not
// one: no .git entry, an empty .git folder, or a .git file naming, as
// "gitdir: <path>", a path inside the checkout that is verified absent.
// Anything the server cannot inspect counts as a repository.
func (t checkoutTree) nestedAt(folder *os.Root, dir string) bool {
	info, err := folder.Lstat(".git")
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	switch {
	case info.IsDir():
		if empty, emptyErr := emptyFolder(folder, ".git"); emptyErr == nil && empty {
			return false
		}
	case info.Mode().IsRegular():
		if target, ok := readGitfile(folder); ok && t.absent(folder, dir, target) {
			return false
		}
	}
	return true
}

// maxGitfileBytes bounds the .git file nestedAt reads.
const maxGitfileBytes = 64 << 10

// readGitfile reads folder's .git file as git does: the whole file, less
// trailing line ends, must be "gitdir: " and a path.
func readGitfile(folder *os.Root) (string, bool) {
	data, err := readRootFile(folder, ".git", maxGitfileBytes)
	if err != nil {
		return "", false
	}
	content := strings.TrimRight(string(data), "\r\n")
	target, ok := strings.CutPrefix(content, "gitdir: ")
	return target, ok && target != ""
}

// absent reports whether target, as the .git file of folder, at dir,
// names it, is a path inside the checkout with a component verified
// missing, each one before it a folder reached without a link that is
// neither a .git nor, apart from dir, a folder with a .git entry. A
// relative target is followed from folder itself.
func (t checkoutTree) absent(folder *os.Root, dir, target string) bool {
	start, base, rel := folder, dir, target
	if filepath.IsAbs(target) {
		p, inside := t.inside(dir, target)
		if filepath.Clean(target) != target || !inside || !canonicalPath(p) {
			return false
		}
		start, base, rel = t.root, ".", p
	} else if !canonicalPath(target) {
		return false
	}
	current, err := rootfs.OpenRoot(start, ".")
	if err != nil {
		return false
	}
	defer func() { _ = current.Close() }()
	reached := base
	for part := range strings.SplitSeq(rel, "/") {
		if part == ".git" {
			return false
		}
		info, statErr := current.Lstat(part)
		if errors.Is(statErr, fs.ErrNotExist) {
			return true
		}
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		next, openErr := rootfs.OpenRoot(current, part)
		if openErr != nil {
			return false
		}
		_ = current.Close()
		current = next
		if reached = path.Join(reached, part); reached == dir {
			continue
		}
		if _, gitErr := current.Lstat(".git"); !errors.Is(gitErr, fs.ErrNotExist) {
			return false
		}
	}
	return false
}

// emptyFolder reports whether the folder name in parent, opened without
// following a link, holds no entry.
func emptyFolder(parent *os.Root, name string) (bool, error) {
	folder, err := rootfs.OpenRoot(parent, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = folder.Close() }()
	file, err := folder.Open(".")
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	entries, err := file.ReadDir(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return len(entries) == 0 && err == nil, err
}

// indexPaths is what the index lists: every path, once each in the
// index's order, which is byte order; those it marks assume-unchanged or
// skip-worktree; the gitlinks among them with their commits; every folder
// above a path; the folders holding a skip-worktree .gitignore, with its
// blob; and the length of its object ids.
type indexPaths struct {
	paths                          []string
	tracked, holdsTracked, flagged map[string]bool
	gitlinks                       map[string]string
	sparseIgnores                  map[string]string
	idLen                          int
}

// readIndexPaths reads indexPaths from a streamed `ls-files -z -s -v`.
func (e *Engine) readIndexPaths(ctx context.Context, argv, env []string) (indexPaths, error) {
	idx := indexPaths{tracked: map[string]bool{}, holdsTracked: map[string]bool{}, flagged: map[string]bool{},
		gitlinks: map[string]string{}, sparseIgnores: map[string]string{}}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, slices.Concat(argv, []string{"ls-files", "-z", "-s", "-v"})...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return idx, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return idx, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	records := bufio.NewReader(stdout)
	for {
		record, readErr := records.ReadString(0)
		// "<tag> <mode> <id> <stage>\t<path>"; tag S is skip-worktree, a
		// lowercase tag assume-unchanged.
		if meta, name, ok := strings.Cut(strings.TrimSuffix(record, "\x00"), "\t"); ok {
			if !idx.tracked[name] {
				idx.paths = append(idx.paths, name)
			}
			idx.tracked[name] = true
			if fields := strings.Fields(meta); len(fields) == 4 {
				idx.idLen = len(fields[2])
				tag := fields[0]
				idx.flagged[name] = tag == "S" || tag != strings.ToUpper(tag)
				if fields[1] == "160000" && (fields[3] == "0" || idx.gitlinks[name] == "") {
					idx.gitlinks[name] = fields[2]
				}
				if strings.ToUpper(tag) == "S" && path.Base(name) == ".gitignore" {
					idx.sparseIgnores[path.Dir(name)] = fields[2]
				}
			}
			for dir := path.Dir(name); dir != "." && !idx.holdsTracked[dir]; dir = path.Dir(dir) {
				idx.holdsTracked[dir] = true
			}
		}
		if readErr != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return idx, fmt.Errorf("gitengine: git ls-files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return idx, nil
}
