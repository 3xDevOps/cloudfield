//go:build !linux

package memberhome

import (
	"os"
	"time"
)

// bornBefore needs Linux's statx for a birth time; elsewhere nothing can be
// shown to be newer, so everything is kept.
func bornBefore(*os.Root, string, time.Time) (bool, error) {
	return true, nil
}
