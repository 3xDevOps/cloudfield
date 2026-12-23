package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Automatic is what InstallAutomatic left at the binary's path. The update
// lock stays held until Unlock, which may be called more than once.
type Automatic struct {
	Version string
	Unlock  func()
	// Restore puts the previous build back when the new one cannot start.
	// It is nil when another process had already installed Version.
	Restore func() error
}

// InstallAutomatic installs tag over the binary at self, a path the caller
// found allowed, for an update nobody asked for. It refuses when this
// process's own path leads to another file by now, as a symlink pointed
// elsewhere does. Under the update lock it then reads what is installed,
// and leaves a build that is as new as tag in place.
func InstallAutomatic(ctx context.Context, baseURL, self, tag string) (Automatic, error) {
	unlock, err := Lock(self, LockWait)
	if err != nil {
		return Automatic{}, err
	}
	out := Automatic{Version: tag, Unlock: sync.OnceFunc(unlock)}
	if err = stillAt(self); err != nil {
		out.Unlock()
		return Automatic{}, err
	}
	installed, behind, err := InstalledBehind(ctx, baseURL, self, tag)
	if err == nil && installed != Running().Version && !behind {
		out.Version = installed
		return out, nil
	}
	if err == nil {
		out.Restore, err = UpdateStarted(ctx, baseURL, self, tag)
	}
	if err != nil {
		out.Unlock()
		return Automatic{}, err
	}
	_ = Link(filepath.Dir(self))
	return out, nil
}

func stillAt(self string) error {
	now, err := executable()
	if err == nil {
		now, err = filepath.EvalSymlinks(now)
	}
	if err != nil {
		return fmt.Errorf("locate this binary: %w", err)
	}
	if now != self {
		return fmt.Errorf("this client was found at %s and is now at %s; restart it to update", self, now)
	}
	return nil
}

// CheckRootHome refuses root whose cache directory is another user's, as
// under a sudo that keeps HOME: what root made there would lock that user
// out of their own updates.
func CheckRootHome() error {
	if currentUID() != 0 {
		return nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	for p := cache; ; p = filepath.Dir(p) {
		info, serr := os.Stat(p)
		if errors.Is(serr, os.ErrNotExist) && p != filepath.Dir(p) {
			continue
		}
		if serr != nil {
			return serr
		}
		if uid, ok := fileOwner(info); ok && uid != 0 {
			return fmt.Errorf("this runs as root with the home of another user, who owns %s", p)
		}
		return nil
	}
}
