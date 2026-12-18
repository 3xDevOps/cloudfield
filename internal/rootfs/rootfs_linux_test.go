//go:build linux

package rootfs

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOpenRootNeverBlocksOnAComponentSwappedForAFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "f"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = parent.Close() }()

	stop := make(chan struct{})
	swapped := make(chan struct{})
	var swaps atomic.Int64
	go func() {
		defer close(swapped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := unix.Renameat2(unix.AT_FDCWD, filepath.Join(dir, "d"), unix.AT_FDCWD, filepath.Join(dir, "f"), unix.RENAME_EXCHANGE); err != nil {
				t.Errorf("swap: %v", err)
				return
			}
			swaps.Add(1)
		}
	}()
	defer func() {
		close(stop)
		<-swapped
	}()

	opened := 0
	for i := 0; i < 5000; i++ {
		done := make(chan error, 1)
		go func() {
			root, err := OpenRoot(parent, "d")
			if err == nil {
				_ = root.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				opened++
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("OpenRoot call %d did not return after %d swaps", i, swaps.Load())
		}
	}
	if opened == 0 {
		t.Fatal("no OpenRoot call reached the directory")
	}
}
