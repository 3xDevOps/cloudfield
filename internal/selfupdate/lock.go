package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Lock takes this user's update lock, a file in a directory only this user
// can write, waiting at most limit for another process to release it, and
// returns its release. The lock ends with the process that holds it.
func Lock(limit time.Duration) (func(), error) {
	dir, err := privateStageDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "update.lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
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
		return nil, fmt.Errorf("another update still held %s after %v", path, limit)
	}
}
