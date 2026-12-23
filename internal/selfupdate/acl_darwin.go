package selfupdate

import "os/exec"

// carriesACL reports whether p has an access control list that may let
// others write. Home folders carry one that only denies deletion, which does
// not count. Reading lists directly needs cgo, so this asks ls.
func carriesACL(p string) bool {
	cmd := exec.Command("/bin/ls", "-lde", p)
	// The person's own settings could color the output.
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return err != nil || !deniesOnly(string(out), p)
}

func aclReason(string) string { return "" }
