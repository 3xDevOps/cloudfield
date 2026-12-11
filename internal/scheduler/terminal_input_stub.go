//go:build !linux

package scheduler

import (
	"errors"
	"os"
	"time"
)

// drainTerminalInput needs Linux's terminal calls; the server only ships
// for Linux.
func drainTerminalInput(_, _ time.Duration, _ <-chan os.Signal) error {
	return errors.New("scheduler: draining terminal input requires a linux host")
}
