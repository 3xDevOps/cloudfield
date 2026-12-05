package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/gitview"
)

// View is git that started in a view of an engine's checkouts folder.
type View struct {
	git *gitview.Git
	// root is the empty folder every view's root is mounted on.
	root string
}

// ViewError is NewView's error when git cannot start in a view.
type ViewError struct{ err error }

func (e *ViewError) Error() string { return "gitengine: " + e.err.Error() }

func (e *ViewError) Unwrap() error { return e.err }

// OldKernelError is NewView's error when git cannot start in a view on a
// kernel older than the view needs. Release is the kernel's release from
// /proc/sys/kernel/osrelease.
type OldKernelError struct {
	Release string
	err     error
}

func (e *OldKernelError) Error() string {
	return fmt.Sprintf("gitengine: %v: the view staging git runs in needs Linux 5.14 or newer; this host runs Linux %s. "+
		"Update the kernel to Linux 5.14 or newer, or turn the view off with `sudo cloudfield-server config set git-view false`; "+
		"the server then runs staging git without a view.", e.err, e.Release)
}

func (e *OldKernelError) Unwrap() error { return e.err }

// viewError is NewView's error for err, from starting git in a view: an
// OldKernelError when the kernel release read from osrelease is older than
// the view needs, whichever step failed first.
func viewError(err error, osrelease string) error {
	data, readErr := os.ReadFile(osrelease)
	if readErr != nil {
		return &ViewError{err: fmt.Errorf("%w; read the kernel release: %w", err, readErr)}
	}
	release := strings.TrimSpace(string(data))
	var major, minor int
	if _, scanErr := fmt.Sscanf(release, "%d.%d", &major, &minor); scanErr == nil && (major < 5 || major == 5 && minor < 14) {
		return &OldKernelError{Release: release, err: err}
	}
	return &ViewError{err: err}
}

// NewView creates checkoutsDir, the CheckoutsDir of the engine to be given
// the view, and starts gitPath once in a view of it. The caller closes the
// view after the engine.
func NewView(gitPath, checkoutsDir string) (*View, error) {
	dir, err := filepath.Abs(checkoutsDir)
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: create %s: %w", checkoutsDir, err)
	}
	// The check binds the checkouts folder as a view binds a checkout,
	// so a file system or kernel that refuses that bind fails here and
	// not at a session's first staging.
	var checkouts, root string
	var git *gitview.Git
	if checkouts, err = filepath.EvalSymlinks(dir); err == nil {
		root, err = os.MkdirTemp(filepath.Dir(dir), ".git-view-")
	}
	if err == nil {
		git, err = gitview.New(gitPath, root, gitview.View{Binds: []gitview.Bind{{Target: dir, Source: checkouts, NoSymfollow: true}}})
	}
	if err != nil {
		if root != "" {
			_ = os.Remove(root)
		}
		return nil, viewError(err, "/proc/sys/kernel/osrelease")
	}
	return &View{git: git, root: root}, nil
}

// Close removes the view's root folder.
func (v *View) Close() error {
	return os.Remove(v.root)
}

// checkoutView is what a git over workTree, a session checkout, with gitDir,
// objects and index sees in its view: the checkout and the empty exec
// folder read-only, gitDir and the index's folder read-write, and the object
// folders objects borrows read-only, which must all be the session's. When those include the checkout's own
// objects folder, it is read-write instead, following no link
// (gitview.Bind's NoFollow). It is nil when the engine runs git without
// views.
func (e *Engine) checkoutView(workTree, gitDir, objects, index string) (*gitview.View, error) {
	if e.view == nil {
		return nil, nil
	}
	borrowed, err := e.borrowedObjects(objects)
	if err != nil {
		return nil, err
	}
	for _, p := range borrowed {
		if !e.sessionPath(p.target) {
			return nil, fmt.Errorf("gitengine: git over the checkout %s would read the objects in %s, which are not the session's", workTree, p.target)
		}
	}
	view, err := e.viewOf([]string{gitDir, filepath.Dir(index)}, append(borrowed, viewPath{workTree, workTree}, viewPath{e.noExecDir, e.noExecDir}))
	if err != nil {
		return nil, err
	}
	own := filepath.Join(workTree, ".git", "objects")
	// Git refreshes the time of an object it finds here rather than write
	// a copy into gitDir.
	if slices.ContainsFunc(borrowed, func(p viewPath) bool { return p.target == own }) {
		source, err := e.viewSource(workTree)
		if err != nil {
			return nil, err
		}
		view.Binds = append(view.Binds, gitview.Bind{Target: own, Source: filepath.Join(source, ".git", "objects"), NoFollow: true})
	}
	return view, nil
}

// repoView is what a git in the repository dir sees: dir read-write and the
// object folders its objects borrow read-only. It is nil when the engine
// runs git without views, and when neither dir nor anything it borrows is a
// session's: a checkout, a store or a scratch folder beside one.
func (e *Engine) repoView(dir string) (*gitview.View, error) {
	if e.view == nil || dir == "" {
		return nil, nil
	}
	borrowed, err := e.borrowedObjects(filepath.Join(dir, "objects"))
	if err != nil || !e.sessionPath(dir) && !slices.ContainsFunc(borrowed, func(p viewPath) bool { return e.sessionPath(p.host) }) {
		return nil, err
	}
	return e.viewOf([]string{dir}, borrowed)
}

// repoCommand is git with args, in the view of dir, the repository args
// name.
func (e *Engine) repoCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	view, err := e.repoView(dir)
	if err != nil {
		return nil, err
	}
	return e.gitCommand(ctx, view, args...), nil
}

// viewPath is a folder of a view: git finds host at target.
type viewPath struct{ target, host string }

// viewOf is the view of a git that writes in write and reads read.
//
// An alternates entry naming a checkout's objects is bound at that path,
// and the helper opens it without following a link, so git reads that
// folder and no other through it. Where the whole checkout is bound
// read-only, the entry resolves inside it. A checkout's folder is bound so
// that opening a path through a link in it fails; git still reads a link
// itself.
func (e *Engine) viewOf(write []string, read []viewPath) (*gitview.View, error) {
	type access struct {
		host  string
		write bool
	}
	paths := make(map[string]access)
	for _, p := range read {
		paths[filepath.Clean(p.target)] = access{host: filepath.Clean(p.host)}
	}
	for _, path := range write {
		paths[filepath.Clean(path)] = access{host: filepath.Clean(path), write: true}
	}
	// Shortest first, so a folder comes before what lies in it.
	targets := slices.SortedFunc(maps.Keys(paths), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	})
	view := &gitview.View{}
	for _, target := range targets {
		a := paths[target]
		if i := slices.IndexFunc(view.Binds, func(b gitview.Bind) bool { return within(b.Target, target) }); i >= 0 {
			if a.write && !view.Binds[i].Write {
				return nil, fmt.Errorf("gitengine: %s, which git writes, lies in %s, which it only reads", target, view.Binds[i].Target)
			}
			continue
		}
		if !a.write {
			if _, err := os.Lstat(a.host); errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		source, err := e.viewSource(a.host)
		if err != nil {
			return nil, err
		}
		view.Binds = append(view.Binds, gitview.Bind{Target: target, Source: source, Write: a.write, NoSymfollow: !a.write && e.inCheckout(target)})
	}
	return view, nil
}

// borrowedObjects lists the object folders objects borrows, following the
// alternates files the server wrote from folder to folder. A checkout's own
// are the session's to write, so they are not read: what they name is not
// in the view. A relative entry is where git in a view finds it from the
// folder's place in the view, and on the host from the folder's real path,
// as git outside a view resolves it.
func (e *Engine) borrowedObjects(objects string) ([]viewPath, error) {
	var found []viewPath
	seen := make(map[string]bool)
	for queue := []viewPath{{filepath.Clean(objects), filepath.Clean(objects)}}; len(queue) > 0; queue = queue[1:] {
		dir := queue[0]
		if seen[dir.target] || e.inCheckout(dir.target) || e.inCheckout(dir.host) {
			continue
		}
		seen[dir.target] = true
		data, err := os.ReadFile(filepath.Join(dir.host, "info", "alternates"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("gitengine: read the alternates of %s: %w", dir.host, err)
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			next := viewPath{line, line}
			if !filepath.IsAbs(line) {
				real, resolveErr := filepath.EvalSymlinks(dir.host)
				if resolveErr != nil {
					return nil, fmt.Errorf("gitengine: resolve %s: %w", dir.host, resolveErr)
				}
				next = viewPath{filepath.Join(dir.target, line), filepath.Join(real, line)}
			}
			found = append(found, next)
			queue = append(queue, next)
		}
	}
	return found, nil
}

// viewSource is where the view finds path. The folders that hold it are the
// server's up to the checkouts folder, or up to path's own folder outside
// it, so links in them are resolved here; the helper refuses a link in the
// rest, which in a checkout the session can write.
func (e *Engine) viewSource(path string) (string, error) {
	base := filepath.Dir(path)
	if e.sessionPath(path) {
		base = e.cfg.CheckoutsDir
	}
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", fmt.Errorf("gitengine: resolve %s: %w", base, err)
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return "", fmt.Errorf("gitengine: resolve %s: %w", path, err)
	}
	return filepath.Join(resolved, rel), nil
}

// sessionPath reports whether path is a session's: in the checkouts folder,
// which inside a VM also holds the workspace repositories.
func (e *Engine) sessionPath(path string) bool {
	return within(e.cfg.CheckoutsDir, path) && !within(e.cfg.ReposDir, path)
}

// inCheckout reports whether path lies in a session checkout: a session's,
// but not in a store or a scratch folder beside one.
func (e *Engine) inCheckout(path string) bool {
	if !e.sessionPath(path) {
		return false
	}
	rel, _ := filepath.Rel(e.cfg.CheckoutsDir, path)
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return !strings.Contains(first, snapshotStoreSuffix)
}

// within reports whether path is dir or beneath it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
