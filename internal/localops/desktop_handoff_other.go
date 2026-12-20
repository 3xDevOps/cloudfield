//go:build !windows

package localops

import (
	"errors"
	"os/exec"
	"time"
)

func detach(*exec.Cmd) {}

func waitForExit(int, time.Duration) error {
	return errors.New("waiting for a process by handle is only implemented on Windows")
}

// fileBusy is false off Windows, where an open file never blocks a rename
// or a write.
func fileBusy(error) bool { return false }
