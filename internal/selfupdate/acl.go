package selfupdate

import (
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

var (
	aclMode  = regexp.MustCompile(`^d[-rwxsStT]{9}(\+?) +[0-9]+ `)
	aclMark  = regexp.MustCompile(`^d[-rwxsStT]{9}@ `)
	aclEntry = regexp.MustCompile(`^ ([0-9]+): (?:user|group):[^\s:]+ deny [a-z_]+(?:,[a-z_]+)*$`)
)

// deniesOnly reports whether out, what macOS `ls -lde dir` printed, shows no
// access control list or one that only denies, which lets nobody write. Any
// output it does not fully understand is false.
func deniesOnly(out, dir string) bool {
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	mode, entries := aclMode.FindStringSubmatch(lines[0]), lines[1:]
	if mode == nil || !strings.HasSuffix(lines[0], " "+dir) || (mode[1] == "+") != (len(entries) > 0) {
		return false
	}
	for i, line := range entries {
		if entry := aclEntry.FindStringSubmatch(line); entry == nil || entry[1] != strconv.Itoa(i) {
			return false
		}
	}
	return true
}

// macListReason says what in out, as deniesOnly takes it, refuses dir, empty
// when deniesOnly accepts it.
func macListReason(out, dir string) string {
	switch {
	case deniesOnly(out, dir):
		return ""
	case aclMark.MatchString(out):
		return fmt.Sprintf("%s has extended attributes (the @ in `ls -lde %s`), which automatic updates do not accept", dir, shellquote.Quote(dir))
	}
	return fmt.Sprintf("`ls -lde %s` shows an access list with more than plain deny entries, or output this client does not fully understand", shellquote.Quote(dir))
}

// aclWriter reads list, the bytes of a Linux system.posix_acl_* attribute as
// linux/posix_acl_xattr.h and posix_acl.h lay them out. who is the first
// account besides uid and root that the list lets write, empty for none.
// maskWrites reports a mask that allows write, whether or not an entry uses
// it. Any list it does not fully understand is not ok.
func aclWriter(list []byte, uid uint32) (who string, maskWrites, ok bool) {
	const (
		headerSize, entrySize = 4, 8

		userObj, user, groupObj, group, maskTag, other = 0x01, 0x02, 0x04, 0x08, 0x10, 0x20

		write, allPerms = 2, 7
	)
	le := binary.LittleEndian
	// The kernel's smallest list has the owner, the owning group and others.
	if len(list) < headerSize+3*entrySize || (len(list)-headerSize)%entrySize != 0 || le.Uint32(list) != 2 {
		return "", false, false
	}
	mask, masked := uint16(allPerms), false
	for e := range slices.Chunk(list[headerSize:], entrySize) {
		tag, perm := le.Uint16(e), le.Uint16(e[2:])
		if perm&^allPerms != 0 {
			return "", false, false
		}
		switch tag {
		case userObj, user, groupObj, group, other:
		case maskTag:
			if masked {
				return "", false, false
			}
			mask, masked = perm, true
		default:
			return "", false, false
		}
	}
	maskWrites = masked && mask&write != 0
	for e := range slices.Chunk(list[headerSize:], entrySize) {
		tag, perm, id := le.Uint16(e), le.Uint16(e[2:]), le.Uint32(e[4:])
		switch {
		case perm&write == 0:
		case tag == other:
			return "others", maskWrites, true
		case perm&mask&write == 0:
		case tag == user && id != uid && id != 0:
			return fmt.Sprintf("user %d", id), maskWrites, true
		case tag == groupObj:
			return "its owning group", maskWrites, true
		case tag == group:
			return fmt.Sprintf("group %d", id), maskWrites, true
		}
	}
	return "", maskWrites, true
}
