package gitengine

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
	// The check binds the checkouts folder too, so a file system that
	// refuses a bind fails here and not at a session's first staging.
	var checkouts, root string
	var git *gitview.Git
	if checkouts, err = filepath.EvalSymlinks(dir); err == nil {
		root, err = os.MkdirTemp(filepath.Dir(dir), ".git-view-")
	}
	if err == nil {
		git, err = gitview.New(gitPath, root, gitview.View{Binds: []gitview.Bind{{Target: dir, Source: checkouts}}})
	}
	if err != nil {
		if root != "" {
			_ = os.Remove(root)
		}
		return nil, &ViewError{err: err}
	}
	return &View{git: git, root: root}, nil
}

// Close removes the view's root folder.
func (v *View) Close() error {
	return os.Remove(v.root)
}

// checkoutView is what a git over workTree, a session checkout, with
// gitDir, objects and index sees in its view: the checkout read-only but
// for its objects folder (gitview.Bind's NoFollow), gitDir and the
// index's folder read-write, the object folders objects borrows from the
// checkout's store read-only, and the empty exec folder. When the store
// is in use and borrows a workspace repository's objects, as the history
// of a removed checkout does, that objects folder is in the view
// read-only, where git finds it. It is nil when the engine runs git
// without views.
func (e *Engine) checkoutView(workTree, gitDir, objects, index string) (*gitview.View, error) {
	if e.view == nil {
		return nil, nil
	}
	store := workTree + snapshotStoreSuffix
	binds := [][2]string{{workTree, workTree}, {gitDir, gitDir}}
	write := map[string]bool{gitDir: true}
	if dir := filepath.Dir(index); !within(gitDir, dir) {
		binds = append(binds, [2]string{dir, dir})
		write[dir] = true
	}
	alternates, err := alternateDirs(objects)
	if err != nil {
		return nil, err
	}
	usesStore := within(store, gitDir)
	for _, dir := range alternates {
		if within(store, dir) {
			usesStore = true
			if !within(gitDir, dir) {
				binds = append(binds, [2]string{dir, dir})
			}
		}
	}
	if usesStore {
		repo, borrowErr := e.borrowedRepo(store)
		if borrowErr != nil {
			return nil, fmt.Errorf("gitengine: read the alternates of %s: %w", store, borrowErr)
		}
		if repo != "" {
			// The one alternate borrowObjects wrote, as git in the view
			// resolves it from the store's objects folder.
			lent, lentErr := alternateDirs(filepath.Join(store, "objects"))
			if lentErr != nil {
				return nil, lentErr
			}
			if len(lent) == 1 {
				binds = append(binds, [2]string{lent[0], filepath.Join(repo, "objects")})
			}
		}
	}
	binds = append(binds, [2]string{e.noExecDir, e.noExecDir})
	view := &gitview.View{}
	for _, b := range binds {
		target, path := b[0], b[1]
		// Every folder holding one of these is the server's, so links in
		// it are resolved here; the helper refuses one in what remains.
		parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(path))
		if resolveErr != nil {
			return nil, fmt.Errorf("gitengine: resolve %s: %w", filepath.Dir(path), resolveErr)
		}
		view.Binds = append(view.Binds, gitview.Bind{Target: target, Source: filepath.Join(parent, filepath.Base(path)), Write: write[target]})
	}
	// Git refreshes the time of an object it finds here rather than write
	// a copy into gitDir. The session owns this path, so nothing in it is
	// resolved here.
	if !e.readOnlyObjects {
		view.Binds = append(view.Binds, gitview.Bind{
			Target: filepath.Join(workTree, ".git", "objects"), Source: filepath.Join(view.Binds[0].Source, ".git", "objects"), NoFollow: true,
		})
	}
	return view, nil
}

// alternateDirs is the object folders objects/info/alternates names, each
// as git finds it from objects.
func alternateDirs(objects string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(objects, "info", "alternates"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("gitengine: read the alternates of %s: %w", objects, err)
	}
	var dirs []string
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		dir := string(bytes.TrimSpace(line))
		if dir == "" {
			continue
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(objects, dir)
		}
		dirs = append(dirs, filepath.Clean(dir))
	}
	return dirs, nil
}

// within reports whether path is dir or beneath it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
