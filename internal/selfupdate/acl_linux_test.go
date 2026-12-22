package selfupdate

import (
	"encoding/binary"
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCarriesACLSeesANamedUser(t *testing.T) {
	dir := t.TempDir()
	if carriesACL(dir) {
		t.Fatal("a directory without an access list was refused")
	}
	// Version 2, then tag, permissions and id of each entry: owner, user
	// 12345, group, mask, others.
	const noID = 0xffffffff
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range [][3]uint32{{0x01, 7, noID}, {0x02, 7, 12345}, {0x04, 5, noID}, {0x10, 7, noID}, {0x20, 5, noID}} {
		acl = binary.LittleEndian.AppendUint16(acl, uint16(e[0]))
		acl = binary.LittleEndian.AppendUint16(acl, uint16(e[1]))
		acl = binary.LittleEndian.AppendUint32(acl, e[2])
	}
	err := unix.Setxattr(dir, "system.posix_acl_access", acl, 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("this filesystem has no access lists")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !carriesACL(dir) {
		t.Fatal("an access list for another user was missed")
	}
}
