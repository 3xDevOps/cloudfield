package cli

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// ErrAutoUpdateOff is wrapped by each reason AutoUpdateAllowed has that is
// no fault: this client is not one that updates itself.
var ErrAutoUpdateOff = errors.New("this client does not update itself")

// AutoUpdateAllowed is the whole rule for when a client may replace itself
// without being asked, for the command line and the desktop gateway alike.
// It returns the binary to replace, with its symlinks resolved, or why not.
func AutoUpdateAllowed() (self string, err error) {
	if !selfupdate.ValidTag(version.Version) {
		return "", fmt.Errorf("%w: %s is not a release", ErrAutoUpdateOff, version.Version)
	}
	if app := envname.Getenv(selfupdate.PackagedEnv); app != "" {
		return "", fmt.Errorf("%w: the %s installs its updates", ErrAutoUpdateOff, app)
	}
	if name := AutoUpdateOffEnv(); name != "" {
		return "", fmt.Errorf("%w: %s is set", ErrAutoUpdateOff, name)
	}
	cfg, err := Saved()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrAutoUpdateOff, err)
	}
	if !cfg.AutoUpdates() {
		return "", fmt.Errorf("%w: automatic updates are off", ErrAutoUpdateOff)
	}
	if self, err = selfFile(); err != nil {
		return "", fmt.Errorf("%w: %w", ErrAutoUpdateOff, err)
	}
	if selfupdate.ServerBeside(self) {
		return "", fmt.Errorf("%w: cloudfield-server is beside it", ErrAutoUpdateOff)
	}
	if err = selfupdate.CheckWritable(filepath.Dir(self)); err != nil {
		return "", err
	}
	if err = selfupdate.CheckSoleOwner(self); err != nil {
		return "", err
	}
	return self, selfupdate.CheckRootHome()
}
