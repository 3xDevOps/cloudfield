//go:build !linux

package gitengine

import (
	"os"
	"time"
)

func setFileTime(f *os.File, t time.Time) error {
	return os.Chtimes(f.Name(), t, t)
}
