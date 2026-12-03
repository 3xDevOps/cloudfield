package serversetup

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The check's answer depends on where the test's temporary directory is:
// ext4 and tmpfs cannot clone, any other filesystem that can, such as
// Btrfs, is refused by name, and only XFS made with reflink=1 passes.
func TestCheckReflinkPassesOnlyXFSThatClones(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.Command("stat", "--file-system", "--format=%T", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimSpace(string(out))
	err = CheckReflink(dir)
	t.Logf("CheckReflink on %s = %v", name, err)
	switch {
	case name == "xfs":
		if err != nil && !errors.Is(err, unix.EOPNOTSUPP) {
			t.Errorf("CheckReflink on XFS = %v, want nil, or the kernel's error from XFS made without reflink", err)
		}
	case err == nil || !strings.Contains(err.Error(), "docs/install.md#moving-the-data-directory-to-xfs"):
		t.Errorf("CheckReflink on %s = %v, want it refused, with where the migration is described", name, err)
	case !errors.Is(err, unix.EOPNOTSUPP) && !strings.Contains(err.Error(), "is on "+name+", which is not supported"):
		t.Errorf("CheckReflink on %s = %v, want the kernel's error from a filesystem that cannot clone, or the filesystem refused by name", name, err)
	}
	if left, _ := exec.Command("find", dir, "-type", "f").Output(); len(left) != 0 {
		t.Errorf("CheckReflink left files behind: %s", left)
	}
}
