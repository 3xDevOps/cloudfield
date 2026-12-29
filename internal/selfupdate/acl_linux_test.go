package selfupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCheckSoleOwnerReadsAccessLists(t *testing.T) {
	const access, byDefault = "system.posix_acl_access", "system.posix_acl_default"
	// list gives group 12345 perm, which the mask allows in full.
	list := func(perm uint32) []byte {
		return aclBytes([3]uint32{0x01, 7, noID}, [3]uint32{0x04, 0, noID}, [3]uint32{0x08, perm, 12345}, [3]uint32{0x10, perm, noID}, [3]uint32{0x20, 0, noID})
	}
	youWrite := aclBytes([3]uint32{0x01, 7, noID}, [3]uint32{0x02, 7, uint32(os.Geteuid())}, [3]uint32{0x04, 0, noID}, [3]uint32{0x10, 7, noID}, [3]uint32{0x20, 0, noID})
	reads, writes := list(5), list(7)
	for name, tc := range map[string]struct {
		attr string
		list []byte
		// before and after surround the folder's path in the reason.
		before, after string
		sticky        os.FileMode
	}{
		"group reads":                    {access, reads, "", "", 0},
		"group writes":                   {access, writes, "the access list on ", " grants write to group 12345", 0},
		"only you in a wide mask":        {access, youWrite, "the mask of the access list on ", " allows write; its owner can clear that with `chmod g-w 'FOLDER'`", 0},
		"a wide mask on a sticky folder": {access, youWrite, "the mask of the access list on ", " allows write; its sticky bit does not change that, so keep the client in a folder of your own, such as ~/.local/bin", os.ModeSticky},
		"new files, group reads":         {byDefault, reads, "", "", 0},
		"new files, group writes":        {byDefault, writes, "the default access list on ", " grants write to group 12345", 0},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			folder := filepath.Join(top, "a folder")
			self := filepath.Join(folder, "bin", "cloudfield")
			if err := errors.Join(os.Chmod(top, 0o700), os.MkdirAll(filepath.Dir(self), 0o700), os.WriteFile(self, nil, 0o700), os.Chmod(folder, 0o700|tc.sticky)); err != nil {
				t.Fatal(err)
			}
			was := soleOwnerTop
			soleOwnerTop = top
			t.Cleanup(func() { soleOwnerTop = was })
			err := unix.Setxattr(folder, tc.attr, tc.list, 0)
			if errors.Is(err, unix.ENOTSUP) {
				t.Skip("this filesystem has no access lists")
			}
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tc.before != "" {
				want = tc.before + folder + strings.ReplaceAll(tc.after, "FOLDER", folder) + "; that folder holds " + self
			}
			got := ""
			if err = CheckSoleOwner(self); err != nil {
				got = err.Error()
			}
			if got != want {
				t.Fatalf("CheckSoleOwner = %q, want %q", got, want)
			}
		})
	}
}

func TestSharedReasonNamesTheOwnerBeforeAList(t *testing.T) {
	folder := t.TempDir()
	owner := uint32(os.Geteuid())
	if owner == 0 {
		owner = 1
		if err := os.Chown(folder, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	you := owner + 1
	was := currentUID
	currentUID = func() uint32 { return you }
	t.Cleanup(func() { currentUID = was })
	// The owner's own entry has no write, and the kernel reads it before the
	// one that names them.
	list := aclBytes([3]uint32{0x01, 5, noID}, [3]uint32{0x02, 7, owner}, [3]uint32{0x04, 5, noID}, [3]uint32{0x10, 7, noID}, [3]uint32{0x20, 5, noID})
	err := unix.Setxattr(folder, "system.posix_acl_access", list, 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("this filesystem has no access lists")
	}
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%s belongs to user %d, not to you or root", folder, owner)
	if got := sharedReason(folder, aclReason, you, 0); got != want {
		t.Fatalf("sharedReason = %q, want %q", got, want)
	}
}
