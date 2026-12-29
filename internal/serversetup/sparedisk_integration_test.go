//go:build integration && linux

package serversetup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// Use only a freshly attached loop as the test disk. The formatter must
// work while the kernel's exclusive claim on this disk remains in force.
func TestIntegrationSpareDisk(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to attach a disposable loop device")
	}
	for _, tool := range []string{"mkfs.xfs", "blkid"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	ctrl, err := os.Open("/dev/loop-control")
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = ctrl.Close() }()
	for _, sector := range []uint32{512, 4096} {
		t.Run(fmt.Sprint(sector), func(t *testing.T) {
			image, err := os.CreateTemp(t.TempDir(), "disk")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = image.Close() }()
			if err = image.Truncate(384 << 20); err != nil {
				t.Fatal(err)
			}
			n, err := unix.IoctlRetInt(int(ctrl.Fd()), unix.LOOP_CTL_GET_FREE)
			if err != nil {
				t.Skip(err)
			}
			dev, err := os.OpenFile(fmt.Sprintf("/dev/loop%d", n), os.O_RDWR|unix.O_EXCL|unix.O_NOFOLLOW, 0)
			if err != nil {
				t.Skip(err)
			}
			defer func() { _ = dev.Close() }()
			cfg := unix.LoopConfig{Fd: uint32(image.Fd()), Size: sector, Info: unix.LoopInfo64{Flags: unix.LO_FLAGS_AUTOCLEAR}}
			if err = unix.IoctlLoopConfigure(int(dev.Fd()), &cfg); err != nil {
				if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EBUSY) {
					t.Skip(err)
				}
				t.Fatal(err)
			}
			// A device probe can briefly hold a shared lock after loop setup.
			deadline := time.Now().Add(5 * time.Second)
			for {
				err = unix.Flock(int(dev.Fd()), unix.LOCK_EX|unix.LOCK_NB)
				if err == nil {
					break
				}
				if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
					t.Fatalf("lock %s: %v", dev.Name(), err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			id := uuid.NewString()
			if err = formatExclusive(t.Context(), dev, id); err != nil {
				t.Fatal(err)
			}
			out, err := storageCommand(t.Context(), "blkid", "-p", "-o", "export", image.Name())
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"UUID=" + id, "TYPE=xfs", fmt.Sprintf("BLOCK_SIZE=%d", sector)} {
				if !strings.Contains(out+"\n", "\n"+field+"\n") {
					t.Errorf("missing %s in blkid output:\n%s", field, out)
				}
			}
		})
	}
}
