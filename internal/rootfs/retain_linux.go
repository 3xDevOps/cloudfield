//go:build linux

package rootfs

import (
	"os"
	"strconv"
)

// retain turns the directory already open as handled into a root. Opening its
// /proc descriptor link reaches that same directory, so a component swapped
// for a FIFO afterwards is never opened and cannot block the call.
func retain(_ *os.Root, _ string, handled *os.File) (*os.Root, error) {
	return os.OpenRoot("/proc/self/fd/" + strconv.Itoa(int(handled.Fd())))
}
