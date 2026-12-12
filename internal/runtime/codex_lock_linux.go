package runtime

import (
	"os"
	"syscall"
)

func lockCodexProbe(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
