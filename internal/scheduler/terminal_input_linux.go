//go:build linux

package scheduler

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// drainTerminalInput reads and drops the input arriving on the terminal on
// stdin until none has come for quiet, for at most limit, or until stop
// receives, and then drops what still waits. Reading, not only dropping,
// lets a write blocked on a full terminal finish inside that time. Echo,
// line editing and the signal keys are off meanwhile and restored after.
func drainTerminalInput(quiet, limit time.Duration, stop <-chan os.Signal) (err error) {
	saved, err := unix.IoctlGetTermios(0, unix.TCGETS)
	if err != nil {
		return err
	}
	raw := *saved
	raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err = unix.IoctlSetTermios(0, unix.TCSETS, &raw); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, unix.IoctlSetInt(0, unix.TCFLSH, unix.TCIFLUSH), unix.IoctlSetTermios(0, unix.TCSETS, saved))
	}()
	buf := make([]byte, 64<<10)
	last, end := time.Now(), time.Now().Add(limit)
	for {
		wait := min(quiet-time.Since(last), time.Until(end), 50*time.Millisecond)
		if len(stop) > 0 || wait <= 0 {
			return nil
		}
		var n int
		n, err = unix.Poll([]unix.PollFd{{Fd: 0, Events: unix.POLLIN}}, int(wait.Milliseconds()))
		switch {
		case errors.Is(err, unix.EINTR), err == nil && n == 0:
			continue
		case err != nil:
			return err
		}
		if n, err = unix.Read(0, buf); err != nil || n == 0 {
			return err
		}
		last = time.Now()
	}
}
