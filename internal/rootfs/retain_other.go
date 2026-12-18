//go:build !linux

package rootfs

import "os"

func retain(current *os.Root, part string, _ *os.File) (*os.Root, error) {
	return current.OpenRoot(part)
}
