package selfupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// LockWait is how long an update waits for Lock.
const LockWait = 2 * time.Minute

// ErrLocked is a lock another process still held when the wait ended.
var ErrLocked = errors.New("another update of this binary is still running")

// Lock takes the update lock of the binary at self, a path with its
// symlinks resolved: a file beside it, so every process that replaces that
// binary meets at the same one. It waits at most limit and returns its
// release. The lock ends with the process that holds it.
func Lock(self string, limit time.Duration) (func(), error) {
	path := lockPath(self)
	f, err := openLock(path)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	type result struct {
		unlock func()
		err    error
	}
	locked := make(chan result, 1)
	go func() {
		unlock, lerr := lockFile(f)
		locked <- result{unlock, lerr}
	}()
	select {
	case got := <-locked:
		if got.err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, got.err)
		}
		return func() {
			got.unlock()
			_ = f.Close()
		}, nil
	case <-time.After(limit):
		// The wait goes on in the kernel; give the lock up once it comes.
		go func() {
			if got := <-locked; got.err == nil {
				got.unlock()
			}
			_ = f.Close()
		}()
		return nil, fmt.Errorf("%w after %v; it holds %s", ErrLocked, limit, path)
	}
}

func lockPath(self string) string {
	return filepath.Join(filepath.Dir(self), "."+filepath.Base(self)+".update.lock")
}

// TryLock is Lock without a wait: ErrLocked says an update is under way.
func TryLock(self string) (func(), error) {
	path := lockPath(self)
	f, err := openLock(path)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	unlock, err := tryLockFile(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		unlock()
		_ = f.Close()
	}, nil
}

// chown is a variable so a test can see it without being root.
var chown = (*os.File).Chown

// openLock opens the lock file, which only its owner may open: whoever can
// open it can hold it. A sudo run in another user's directory gives the file
// it makes there to that user. An existing file is never followed through a
// link, and its mode is changed only where nobody else could have put it.
func openLock(path string) (*os.File, error) {
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	owner, known := fileOwner(dir)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if known && owner != currentUID() && currentUID() == 0 {
			err = chown(f, int(owner), -1)
		}
	} else if errors.Is(err, os.ErrExist) {
		if f, err = os.OpenFile(path, os.O_RDWR|openExisting, 0); err != nil {
			return nil, err
		}
		var info os.FileInfo
		if info, err = f.Stat(); err == nil {
			uid, _ := fileOwner(info)
			switch {
			case !info.Mode().IsRegular():
				err = errors.New("it is not a regular file")
			case known && owner == currentUID() && uid == owner && info.Mode().Perm() != 0o600:
				err = f.Chmod(0o600)
			}
		}
	} else {
		return nil, err
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
