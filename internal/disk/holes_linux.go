package disk

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// NextData is where the first byte of f at or after offset that its
// filesystem stores is, and past every file where there is none: all before
// it reads as zero. A filesystem that does not tell answers offset. It moves
// f's own offset.
func NextData(f *os.File, offset int64) int64 {
	at, err := unix.Seek(int(f.Fd()), offset, unix.SEEK_DATA)
	switch {
	case errors.Is(err, unix.ENXIO):
		return math.MaxInt64
	case err != nil:
		return offset
	}
	return at
}
