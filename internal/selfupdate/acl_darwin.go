package selfupdate

import (
	"fmt"
	"os/exec"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// aclReason says why p's access control list may let others write, empty when
// it does not. Home folders carry one that only denies deletion, which does
// not count. Reading lists directly needs cgo, so this asks ls.
func aclReason(p string) string {
	cmd := exec.Command("/bin/ls", "-lde", p)
	// The person's own settings could color the output.
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Sprintf("`ls -lde %s` failed: %v", shellquote.Quote(p), err)
	}
	return macListReason(string(out), p)
}
