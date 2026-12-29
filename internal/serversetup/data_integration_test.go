//go:build integration && linux

package serversetup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func checkDetachedImage(t *testing.T, image string) {
	t.Helper()
	// Linux can defer loop detachment until the last opener closes the device.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		used, err := storageCommand(ctx, "losetup", "-j", image)
		if err != nil {
			t.Fatal(err)
		}
		if used == "" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s still attached: %s", image, used)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := checkImage(t.Context(), image); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationDataFile(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a disposable image")
	}
	for _, name := range []string{"mkfs.xfs", "losetup", "blkid", "findmnt"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(err)
		}
	}
	if _, err := os.Stat("/dev/loop-control"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	image, target := filepath.Join(dir, "data.xfs"), filepath.Join(dir, "data")
	m := dataMount{uuid.NewString(), true}
	ctx := t.Context()
	if err := createImage(ctx, image, 384<<20, m.id); err != nil {
		t.Fatal(err)
	}
	wrong := dataMount{uuid.NewString(), true}
	if err := wrong.mount(ctx, target, image); err == nil {
		t.Fatal("mounted a replacement file")
	}
	checkDetachedImage(t, image)
	for i := 0; i < 2; i++ {
		if err := m.mount(ctx, target, image); err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if err := unix.Unmount(target, 0); err != nil {
					t.Fatal(err)
				}
			}()
			if err := emptyTarget(target); err == nil {
				t.Fatal("accepted an existing mount")
			}
			dev, err := storageCommand(ctx, "findmnt", "-nr", "-o", "SOURCE", "-M", target)
			if err != nil {
				t.Fatal(err)
			}
			if dio, err := storageCommand(ctx, "losetup", "-nO", "DIO", dev); err != nil || dio != "1" {
				t.Fatalf("DIO %s, %v", dio, err)
			}
			if sector, err := os.ReadFile("/sys/class/block/" + filepath.Base(dev) + "/queue/logical_block_size"); err != nil || string(sector) != "4096\n" {
				t.Fatalf("loop logical sector %q, %v", sector, err)
			}
			if trim, err := os.ReadFile("/sys/class/block/" + filepath.Base(dev) + "/queue/discard_max_bytes"); err != nil || string(trim) != "0\n" {
				t.Fatalf("discard %q, %v", trim, err)
			}
			key := filepath.Join(target, "identity")
			if i == 0 {
				if err := os.WriteFile(key, []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			} else if b, err := os.ReadFile(key); err != nil || string(b) != "preserve" {
				t.Fatalf("lost identity: %q, %v", b, err)
			}
			if err := m.mount(ctx, target, image); err == nil {
				t.Fatal("stacked mount")
			}
		}()
		checkDetachedImage(t, image)
	}
	if err := createImage(ctx, image, 384<<20, uuid.NewString()); err == nil {
		t.Fatal("overwrote image")
	}
	if err := m.checkID(ctx, image); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationBusyDataMount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a disposable image")
	}
	for _, name := range []string{"mkfs.xfs", "losetup", "blkid", "findmnt"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(err)
		}
	}
	if _, err := os.Stat("/dev/loop-control"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	image, target := filepath.Join(dir, "data.xfs"), filepath.Join(dir, "data")
	m := dataMount{uuid.NewString(), true}
	ctx := t.Context()
	if err := createImage(ctx, image, 384<<20, m.id); err != nil {
		t.Fatal(err)
	}
	if err := m.mount(ctx, target, image); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Unmount(target, 0) }()
	f, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	failed := false
	ctl := func(_ context.Context, args ...string) (string, error) {
		if !failed {
			failed = true
			return "", unix.Unmount(target, 0)
		}
		return "", nil
	}
	for i := 0; i < 2; i++ {
		if err = m.stop(ctx, ctl, target); !errors.Is(err, unix.EBUSY) {
			t.Fatalf("busy stop %d: %v", i, err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	wrong := dataMount{uuid.NewString(), true}
	if err = wrong.stop(ctx, ctl, target); err == nil {
		t.Fatal("unmounted a different UUID")
	}
	if err = m.verify(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err = m.stop(ctx, ctl, target); err != nil {
		t.Fatal(err)
	}
	checkDetachedImage(t, image)
}
