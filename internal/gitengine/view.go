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

// checkoutView is what a git over workTree, a session checkout, with gitDir,
// objects and index sees in its view: the checkout read-only, gitDir and
// the index's folder read-write, the object folders objects borrows from
// the checkout's store read-only, and the empty exec folder. It is nil when
// the engine runs git without views.
func (e *Engine) checkoutView(workTree, gitDir, objects, index string) (*gitview.View, error) {
	if e.view == nil {
		return nil, nil
	}
	store := workTree + snapshotStoreSuffix
	paths := []string{workTree, gitDir}
	write := map[string]bool{gitDir: true}
	if dir := filepath.Dir(index); !within(gitDir, dir) {
		paths = append(paths, dir)
		write[dir] = true
	}
	alternates, err := os.ReadFile(filepath.Join(objects, "info", "alternates"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("gitengine: read the alternates of %s: %w", objects, err)
	}
	for line := range bytes.SplitSeq(alternates, []byte("\n")) {
		dir := filepath.Clean(string(line))
		if within(store, dir) && !within(gitDir, dir) {
			paths = append(paths, dir)
		}
	}
	paths = append(paths, e.noExecDir)
	view := &gitview.View{}
	for _, path := range paths {
		// Every folder holding one of these is the server's, so links in
		// it are resolved here; the helper refuses one in what remains.
		parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(path))
		if resolveErr != nil {
			return nil, fmt.Errorf("gitengine: resolve %s: %w", filepath.Dir(path), resolveErr)
		}
		view.Binds = append(view.Binds, gitview.Bind{Target: path, Source: filepath.Join(parent, filepath.Base(path)), Write: write[path]})
	}
	return view, nil
}

// within reports whether path is dir or beneath it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
