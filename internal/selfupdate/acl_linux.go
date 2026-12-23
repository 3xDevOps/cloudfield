package selfupdate

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// carriesACL reports whether p has an access control list, its own or one
// it hands to new files, that lets others write or cannot be read.
func carriesACL(p string) bool { return aclReason(p) != "" }

// aclReason says how an access control list on p refuses it, empty when
// none does.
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
			// The mode's group bits show this mask, so the mode test refuses
			// p although no entry gives anyone else write.
			return fmt.Sprintf("the mask of the %s on %s allows write; `chmod g-w` clears it", l.name, p)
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
