package selfupdate

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	aclMode  = regexp.MustCompile(`^d[-rwxsStT]{9}([+@]?) +[0-9]+ `)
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
