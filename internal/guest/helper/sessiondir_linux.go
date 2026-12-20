package helper

import (
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// sessionDirMounted reports whether the VM mounts a session directory at
// coordtransport.MountDir, as every session VM with coordination does.
func sessionDirMounted(mounts []guest.Mount) bool {
	return slices.ContainsFunc(mounts, func(m guest.Mount) bool { return m.Target == coordtransport.MountDir })
}

// bindSessionDir binds the session directory at
// coordtransport.CloudfieldMountDir too, read-only. The directory's mount is
// made shared first, so the second path is its peer: each socket the helper
// binds over an entry of the directory, and binds again after the host
// replaces it, shows at both paths.
func bindSessionDir(mounts []guest.Mount) error {
	if !sessionDirMounted(mounts) {
		return nil
	}
	dir, alias := coordtransport.MountDir, coordtransport.CloudfieldMountDir
	if err := unix.Mount("", dir, "", unix.MS_SHARED, ""); err != nil {
		return fmt.Errorf("make %s shared: %w", dir, err)
	}
	if err := ensureTarget(alias, true); err != nil {
		return err
	}
	if err := unix.Mount(dir, alias, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s at %s: %w", dir, alias, err)
	}
	if err := unix.Mount("", alias, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return fmt.Errorf("make %s read-only: %w", alias, err)
	}
	return nil
}
