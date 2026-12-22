package selfupdate

import (
	"errors"

	"golang.org/x/sys/unix"
)

// carriesACL reports whether p has an access control list, its own or one
// it hands to new files. A list that cannot be read counts as one.
func carriesACL(p string) bool {
	for _, attr := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Lgetxattr(p, attr, nil)
		if !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) {
			return true
		}
	}
	return false
}
