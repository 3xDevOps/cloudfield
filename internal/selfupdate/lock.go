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
	path := filepath.Join(filepath.Dir(self), "."+filepath.Base(self)+".update.lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if errors.Is(err, os.ErrPermission) {
		// A sudo run made it; reading is enough to lock it.
		f, err = os.Open(path)
	}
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
		return nil, fmt.Errorf("%w after %v; it holds %s", ErrLocked, limit, path)
	}
}
