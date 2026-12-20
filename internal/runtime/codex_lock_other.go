//go:build !linux

package runtime

import (
	"errors"
	"os"
)

func lockCodexProbe(*os.File) error {
	return errors.New("runtime: named Codex logins require a Linux server")
}
