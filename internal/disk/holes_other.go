//go:build !linux

package disk

import "os"

// NextData is offset: only Linux is asked where a file has holes.
func NextData(_ *os.File, offset int64) int64 { return offset }
