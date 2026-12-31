package vmimage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// failingMkfsXFS puts a mkfs.xfs that fails first on PATH, as when a disk
// is short of space for a moment, and returns the file each of its runs
// adds its arguments to, a line each.
func failingMkfsXFS(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\necho 'mkfs.xfs: no space left on device' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "mkfs.xfs"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return calls
}

// featureSets has fillXFS take its feature set from paths in turn.
func featureSets(t *testing.T, paths ...string) {
	t.Helper()
	old := xfsFeatures
	xfsFeatures = paths
	t.Cleanup(func() { xfsFeatures = old })
}

func writeF(_ context.Context, dir string) error {
	return os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644)
}

// filesystem is "XFSB" or "ext4", as the magic of the filesystem in the
// disk at path says, or else the first bytes of the disk.
func filesystem(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 4)
	if _, err = f.ReadAt(b, 0); err != nil {
		t.Fatal(err)
	}
	if string(b) == "XFSB" {
		return "XFSB"
	}
	if _, err = f.ReadAt(b[:2], 1080); err != nil {
		t.Fatal(err)
	}
	if b[0] == 0x53 && b[1] == 0xef {
		return "ext4"
	}
	return string(b)
}

// A mkfs.xfs that fails, as on a disk short of space for a moment, makes
// that one prepared disk ext4, under its key with no format mark; the next
// build tries XFS again, with the feature set the guest kernel mounts.
func TestAFailedMkfsXFSMakesThatOnePreparedDiskExt4(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img")
	features := filepath.Join(t.TempDir(), "lts.conf")
	if err := os.WriteFile(features, []byte("[metadata]\nreflink=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	featureSets(t, "/nonexistent/lts.conf", features)
	calls := failingMkfsXFS(t)
	s := openStore(t, nil)
	buildExt4(t, s, "k1", "k2")
	ran, _ := os.ReadFile(calls)
	if lines := strings.Split(strings.TrimSpace(string(ran)), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[1], "-q -c options="+features+" ") {
		t.Errorf("mkfs.xfs ran with %q, want twice, with the feature set", lines)
	}
	if s.xfsOff != nil {
		t.Errorf("a failure that may pass turned XFS off for the run: %v", s.xfsOff)
	}
}

// Without mkfs.xfs, or without a feature set the guest kernel mounts,
// prepared disks are ext4 for the rest of the run, and no later build
// tries XFS.
func TestPreparedDisksAreExt4ForTheRunWithoutXFS(t *testing.T) {
	needTools(t, "mkfs.ext4", "qemu-img")
	for name, setUp := range map[string]func(t *testing.T){
		"no mkfs.xfs": func(t *testing.T) {
			bin := t.TempDir()
			for _, tool := range []string{"mkfs.ext4", "qemu-img"} {
				path, err := exec.LookPath(tool)
				if err == nil {
					err = os.Symlink(path, filepath.Join(bin, tool))
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin)
		},
		"no feature set": func(t *testing.T) {
			featureSets(t, "/nonexistent/lts.conf")
			calls := failingMkfsXFS(t)
			t.Cleanup(func() {
				if _, err := os.Stat(calls); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("mkfs.xfs ran without a feature set: %v", err)
				}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			setUp(t)
			s := openStore(t, nil)
			buildExt4(t, s, "k1")
			if s.xfsOff == nil {
				t.Fatal("XFS is still on for the run")
			}
			buildExt4(t, s, "k2")
		})
	}
}

// buildExt4 makes a checkout disk over each key's prepared disk and checks
// that each prepared disk is ext4 under its key with no format mark.
func buildExt4(t *testing.T, s *Store, keys ...string) {
	t.Helper()
	for _, key := range keys {
		base, err := s.NewCheckoutDisk(t.Context(), key, 64<<20, noNeed, writeF, filepath.Join(t.TempDir(), "disk.qcow2"))
		if err != nil || base != "prepared:"+key {
			t.Fatalf("checkout disk over %q, %v; want it over prepared:%s", base, err, key)
		}
		if got := filesystem(t, filepath.Join(s.preparedDir(), key, "disk.raw")); got != "ext4" {
			t.Errorf("prepared disk %s holds %q, want ext4", key, got)
		}
	}
	if left, _ := os.ReadDir(s.tmpDir()); len(left) != 0 {
		t.Errorf("the builds left %d entries in the work directory", len(left))
	}
}

// needMounts skips a test that mounts XFS filesystems where it cannot.
func needMounts(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	needTools(t, "mkfs.xfs", "mkfs.ext4", "qemu-img", "cp")
}

// leftUnder lists what is mounted under dir and the loop devices a file
// under dir backs, after waiting up to wait for that list to empty: each
// such device detaches itself once its filesystem is gone.
func leftUnder(t *testing.T, dir string, wait time.Duration) []string {
	t.Helper()
	for deadline := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		var left []string
		info, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(info), "\n") {
			if fields := strings.Fields(line); len(fields) > 4 && strings.HasPrefix(fields[4], dir) {
				left = append(left, "mounted "+fields[4])
			}
		}
		files, _ := filepath.Glob("/sys/block/loop*/loop/backing_file")
		for _, f := range files {
			if backing, _ := os.ReadFile(f); strings.HasPrefix(string(backing), dir) {
				left = append(left, f+" "+strings.TrimSpace(string(backing)))
			}
		}
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
	}
}

// A server restarted with mkfs.xfs builds the next prepared disk of a key
// as XFS beside the ext4 one an older server left, which keeps serving the
// disk made over it until the sweep finds it unused. The XFS one holds the
// checkout as fill left it, its owners included, and clones files.
func TestStoreBuildsXFSBesideAnOlderExt4PreparedDisk(t *testing.T) {
	needMounts(t)
	dir := filepath.Join(t.TempDir(), "images")
	old, err := Open(dir, "/nonexistent/vmlinux", nil, unchecked)
	if err != nil {
		t.Fatal(err)
	}
	ext4Only(old)
	fill := func(_ context.Context, root string) error {
		checkout := filepath.Join(root, "checkout")
		fillErr := os.Mkdir(checkout, 0o755)
		if fillErr == nil {
			fillErr = os.WriteFile(filepath.Join(checkout, "f"), bytes.Repeat([]byte("x"), 1<<20), 0o644)
		}
		if fillErr == nil {
			fillErr = os.Symlink("f", filepath.Join(checkout, "link"))
		}
		for _, name := range []string{"", "f", "link"} {
			if fillErr == nil {
				fillErr = os.Lchown(filepath.Join(checkout, name), 1001, 1001)
			}
		}
		return fillErr
	}
	disks := t.TempDir()
	kept := filepath.Join(disks, "kept.qcow2")
	oldBase, err := old.NewCheckoutDisk(t.Context(), "k", 1<<30, noNeed, fill, kept)
	if err != nil || oldBase != "prepared:k" {
		t.Fatalf("an older server's checkout disk over %q, %v", oldBase, err)
	}

	s, err := Open(dir, "/nonexistent/vmlinux", nil, unchecked)
	if err != nil {
		t.Fatal(err)
	}
	base, err := s.NewCheckoutDisk(t.Context(), "k", 1<<30, noNeed, fill, filepath.Join(disks, "new.qcow2"))
	if err != nil || base != "prepared:k.xfs" {
		t.Fatalf("checkout disk over %q, %v; want it over prepared:k.xfs", base, err)
	}
	if left := leftUnder(t, dir, 5*time.Second); len(left) != 0 {
		t.Fatalf("the build left %v", left)
	}
	if entries, _ := os.ReadDir(s.tmpDir()); len(entries) != 0 {
		t.Fatalf("the build left %d entries in the work directory", len(entries))
	}
	xfs, ext4 := filepath.Join(s.preparedDir(), "k.xfs", "disk.raw"), filepath.Join(s.preparedDir(), "k", "disk.raw")
	if got := filesystem(t, xfs); got != "XFSB" {
		t.Fatalf("the new prepared disk holds %q, want XFS", got)
	}
	if err = s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(ext4); err != nil {
		t.Fatalf("the sweep removed the ext4 prepared disk a checkout disk is over: %v", err)
	}
	if err = os.Remove(kept); err == nil {
		err = os.Remove(RootPin(kept, "prepared:k"))
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(ext4); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the ext4 prepared disk no disk is over is still there: %v", err)
	}

	img, err := os.OpenFile(xfs, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = img.Close() }()
	mnt := t.TempDir()
	if err = mountLoop(img, mnt); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unmountErr := unmount(mnt); unmountErr != nil {
			t.Error(unmountErr)
		}
	}()
	for name, want := range map[string]string{"": "0:0 755", "checkout": "1001:1001 755", "checkout/f": "1001:1001 644", "checkout/link": "1001:1001 777"} {
		info, statErr := os.Lstat(filepath.Join(mnt, name))
		if statErr != nil {
			t.Fatal(statErr)
		}
		st := info.Sys().(*syscall.Stat_t)
		if got := fmt.Sprintf("%d:%d %o", st.Uid, st.Gid, info.Mode().Perm()); got != want {
			t.Errorf("%q is %s, want %s", name, got, want)
		}
	}
	if out, cpErr := exec.Command("cp", "--reflink=always", filepath.Join(mnt, "checkout", "f"), filepath.Join(mnt, "clone")).CombinedOutput(); cpErr != nil {
		t.Fatalf("clone a file on the XFS prepared disk: %v: %s", cpErr, out)
	}
}

// A fill that fails, or that leaves a process in the filesystem, fails the
// build and leaves nothing mounted, attached or in the work directory, and
// the next build is XFS again.
func TestStoreLeavesNothingMountedWhenAFillFails(t *testing.T) {
	needMounts(t)
	s := openStore(t, nil)
	var held *exec.Cmd
	for _, c := range []struct {
		name string
		fill func(ctx context.Context, dir string) error
		want string
	}{
		{"a failed fill", func(ctx context.Context, dir string) error {
			if err := writeF(ctx, dir); err != nil {
				return err
			}
			return errors.New("the clone failed")
		}, "fill: the clone failed"},
		{"a process left in the filesystem", func(_ context.Context, dir string) error {
			held = exec.Command("sleep", "60")
			held.Dir = dir
			return held.Start()
		}, "unmount"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.NewCheckoutDisk(t.Context(), "k", 1<<30, noNeed, c.fill, filepath.Join(t.TempDir(), "disk.qcow2"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("checkout disk = %v, want an error naming %q", err, c.want)
			}
			if held != nil {
				_ = held.Process.Kill()
				_ = held.Wait()
			}
			if left := leftUnder(t, s.dir, 5*time.Second); len(left) != 0 {
				t.Errorf("the build left %v", left)
			}
			if entries, _ := os.ReadDir(s.tmpDir()); len(entries) != 0 {
				t.Errorf("the build left %d entries in the work directory", len(entries))
			}
			if entries, _ := os.ReadDir(s.preparedDir()); len(entries) != 0 {
				t.Errorf("the build left %d prepared disks", len(entries))
			}
		})
	}
	if base, err := s.NewCheckoutDisk(t.Context(), "k", 1<<30, noNeed, writeF, filepath.Join(t.TempDir(), "disk.qcow2")); err != nil || base != "prepared:k.xfs" {
		t.Fatalf("after the failed fills, checkout disk over %q, %v; want it over prepared:k.xfs", base, err)
	}
}

// A child this process forks holds its open files until its exec, so a
// filesystem can still be in use for a moment when a build is done with it.
func TestStoreWaitsForAFilesystemBrieflyInUse(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	dir := t.TempDir()
	if err := unix.Mount("tmpfs", dir, "tmpfs", 0, ""); err != nil {
		t.Fatal(err)
	}
	held := exec.Command("sleep", "0.3")
	held.Dir = dir
	if err := held.Start(); err != nil {
		t.Fatal(errors.Join(err, unix.Unmount(dir, unix.MNT_DETACH)))
	}
	if err := unmount(dir); err != nil {
		t.Error(err)
	}
	if err := held.Wait(); err != nil {
		t.Fatal(err)
	}
}

// A server stopped in the middle of a build leaves its filesystem mounted;
// the next open of the store unmounts it, which detaches its loop device.
func TestStoreOpenDetachesWhatAStoppedBuildLeftMounted(t *testing.T) {
	needMounts(t)
	s := openStore(t, nil)
	work, err := os.MkdirTemp(s.tmpDir(), "prepared-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(work, "disk.raw")
	if err = sparseFile(path, 1<<30); err != nil {
		t.Fatal(err)
	}
	if err = run(t.Context(), "mkfs.xfs", "-q", path); err != nil {
		t.Fatal(err)
	}
	img, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	mnt := filepath.Join(work, xfsMount)
	if err = os.Mkdir(mnt, 0o755); err == nil {
		err = mountLoop(img, mnt)
	}
	if err = errors.Join(err, img.Close()); err != nil {
		t.Fatal(err)
	}
	if left := leftUnder(t, s.dir, 0); len(left) != 2 {
		t.Fatalf("before the open: %v, want the mount and its loop device", left)
	}
	if _, err = Open(s.dir, "/nonexistent/vmlinux", nil, unchecked); err != nil {
		t.Fatal(err)
	}
	if left := leftUnder(t, s.dir, 5*time.Second); len(left) != 0 {
		t.Errorf("after the open: %v", left)
	}
	if entries, _ := os.ReadDir(s.tmpDir()); len(entries) != 0 {
		t.Errorf("the open left %d entries in the work directory", len(entries))
	}
}
