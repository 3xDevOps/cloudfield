package selfupdate

import "os/exec"

// carriesACL reports whether p has an access control list that may let
// others write. Home folders carry one that only denies deletion, which does
// not count. Reading lists directly needs cgo, so this asks ls.
func carriesACL(p string) bool {
	out, err := exec.Command("/bin/ls", "-lde", p).Output()
	return err != nil || !deniesOnly(string(out), p)
}
