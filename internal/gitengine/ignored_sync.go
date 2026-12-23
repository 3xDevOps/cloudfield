package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// syncWorkers is how many files syncPaths has the disk write at once: most
// of a sync is the wait for the disk, not its work.
const syncWorkers = 32

// SyncIgnored returns once the ignored files of each checkout of saved, and
// the directories that name them, are on the server's disk. It syncs them
// one by one, never the filesystem with what other sessions write. A
// checkout on a VM's disk was synced by its guest as it was proven.
func (e *Engine) SyncIgnored(ctx context.Context, saved []domain.SavedCheckout) error {
	for _, c := range saved {
		if len(c.Ignored) == 0 || e.IsVMCheckout(c.Key) {
			continue
		}
		checkout, err := e.existingCheckoutPath(c.Key)
		if err == nil {
			err = syncPaths(ctx, checkout, c.Ignored, (*os.File).Sync)
		}
		if err != nil {
			return fmt.Errorf("gitengine: save the ignored files of session %s to disk: %w", c.Key, err)
		}
	}
	return nil
}

// syncPaths calls sync for each regular file and directory at and beneath
// names in checkout, and for each directory above them. A symlink or a
// special file has nothing of its own beyond its directory's entry.
func syncPaths(ctx context.Context, checkout string, names []string, flush func(*os.File) error) error {
	root, err := os.OpenRoot(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	files := make(chan string)
	var workers sync.WaitGroup
	for range syncWorkers {
		workers.Go(func() {
			for name := range files {
				f, syncErr := rootfs.Open(root, name)
				if syncErr == nil {
					syncErr = errors.Join(flush(f), f.Close())
				}
				if syncErr != nil {
					cancel(fmt.Errorf("%q: %w", name, syncErr))
				}
			}
		})
	}
	dirs := map[string]bool{".": true}
	var walk func(name string) error
	walk = func(name string) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		info, statErr := root.Lstat(name)
		switch {
		case statErr != nil:
			return statErr
		case info.Mode().IsRegular():
			select {
			case files <- name:
				return nil
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		case !info.IsDir():
			return nil
		}
		dirs[name] = true
		entries, readErr := readRootDir(root, name)
		if readErr != nil {
			return readErr
		}
		for _, entry := range entries {
			if walkErr := walk(path.Join(name, entry.Name())); walkErr != nil {
				return walkErr
			}
		}
		return nil
	}
	for _, name := range names {
		name = strings.TrimSuffix(name, "/")
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			dirs[dir] = true
		}
		if err = walk(name); err != nil {
			break
		}
	}
	close(files)
	workers.Wait()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		return err
	}
	for name := range dirs {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err = syncRootDir(root, name, flush); err != nil {
			return fmt.Errorf("%q: %w", name, err)
		}
	}
	return nil
}

func readRootDir(root *os.Root, name string) ([]fs.DirEntry, error) {
	dir, err := rootfs.OpenRoot(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.ReadDir(-1)
}

func syncRootDir(root *os.Root, name string, flush func(*os.File) error) error {
	dir, err := rootfs.OpenRoot(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(flush(f), f.Close())
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
