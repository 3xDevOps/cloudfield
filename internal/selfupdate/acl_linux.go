package selfupdate

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// aclReason says which access control list on p, its own or the one it hands
// to new files, lets others write or cannot be read, empty when none does.
// p must belong to this user or root: the kernel reads a list's entry for a
// folder's owner before one that names them.
func aclReason(p string) string {
	for _, l := range []struct{ attr, name string }{
		{"system.posix_acl_access", "access list"},
		{"system.posix_acl_default", "default access list"},
	} {
		list, err := readXattr(p, l.attr)
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
			continue
		}
		if err != nil {
			return fmt.Sprintf("the %s on %s could not be read fully: %v", l.name, p, err)
		}
		who, maskWrites, ok := aclWriter(list, currentUID())
		switch {
		case !ok:
			return fmt.Sprintf("the %s on %s could not be read fully", l.name, p)
		case who != "":
			return fmt.Sprintf("the %s on %s grants write to %s", l.name, p, who)
		case maskWrites && l.attr == "system.posix_acl_access":
			// The mode's group bits show this mask, so the mode test would
			// refuse p although no entry gives anyone else write.
			return fmt.Sprintf("the mask of the %s on %s allows write; its owner can clear that with `chmod g-w %s`", l.name, p, p)
		}
	}
	return ""
}

func readXattr(p, attr string) ([]byte, error) {
	size, err := unix.Lgetxattr(p, attr, nil)
	if err != nil {
		return nil, err
	}
	value := make([]byte, size)
	n, err := unix.Lgetxattr(p, attr, value)
	if err != nil {
		return nil, err
	}
	// An empty buffer asks for the size again, which may have grown.
	return value[:min(n, size)], nil
}
