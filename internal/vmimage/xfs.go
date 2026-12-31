package vmimage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// xfsSuffix ends the key of a prepared disk that holds XFS, whose files
	// a guest can clone. A key without it holds ext4: built by an older
	// server, or where XFS could not be made.
	xfsSuffix = ".xfs"
	// xfsMount is where fillXFS mounts the filesystem in its work directory.
	xfsMount = "mnt"
)

// noXFSError is a failure to make or mount an XFS filesystem, after which
// the prepared disk is built as ext4. A durable one, which the next build
// would meet too, keeps every later build of the run ext4.
type noXFSError struct {
	error
	durable bool
}

func (e noXFSError) Unwrap() error { return e.error }

// xfsFeatures are mkfs.xfs's own feature sets for the 6.6 and 6.1 LTS
// kernels, each with reflink, which the guest kernel (images/kernel, Linux
// 6.18) mounts. A newer mkfs.xfs turns newer features on by default, which
// the host's kernel may mount and the guest's not.
var xfsFeatures = []string{"/usr/share/xfsprogs/mkfs/lts_6.6.conf", "/usr/share/xfsprogs/mkfs/lts_6.1.conf"}

// fillXFS makes an XFS filesystem with reflink of size bytes in a new
// sparse file at path and has fill write into it, mounted on mnt, a new
// directory. mkfs.xfs cannot fill a filesystem from a directory.
func fillXFS(ctx context.Context, path, mnt string, size int64, fill func(ctx context.Context, dir string) error) error {
	features := ""
	for _, f := range xfsFeatures {
		if _, err := os.Stat(f); err == nil {
			features = f
			break
		}
	}
	if features == "" {
		return noXFSError{fmt.Errorf("vmimage: mkfs.xfs has neither of the feature sets the guest kernel mounts: %s", strings.Join(xfsFeatures, ", ")), true}
	}
	if err := sparseFile(path, size); err != nil {
		return err
	}
	// mkfs.xfs takes a label of at most 12 characters.
	if err := run(ctx, "mkfs.xfs", "-q", "-c", "options="+features, "-L", "cfd-repo", path); err != nil {
		return noXFSError{err, errors.Is(err, exec.ErrNotFound)}
	}
	img, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("vmimage: open %s: %w", path, err)
	}
	defer func() { _ = img.Close() }()
	if err = os.Mkdir(mnt, 0o755); err != nil {
		return fmt.Errorf("vmimage: %w", err)
	}
	if err = mountLoop(img, mnt); err != nil {
		// No loop device, or a kernel without XFS, stays so for the run.
		return noXFSError{err, errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENODEV)}
	}
	if err = fill(ctx, mnt); err != nil {
		err = fmt.Errorf("fill: %w", err)
	}
	if unmountErr := unmount(mnt); unmountErr != nil {
		return errors.Join(err, unmountErr)
	}
	if err != nil {
		return err
	}
	if err = img.Sync(); err != nil {
		return fmt.Errorf("vmimage: sync %s: %w", path, err)
	}
	return os.Remove(mnt)
}

// mountLoop mounts the XFS filesystem in img on dir through a new loop
// device, which detaches itself once nothing holds it: at the unmount, or
// when this process ends before the mount.
func mountLoop(img *os.File, dir string) error {
	ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("vmimage: %w", err)
	}
	defer func() { _ = ctl.Close() }()
	for range 8 {
		n, err := unix.IoctlRetInt(int(ctl.Fd()), unix.LOOP_CTL_GET_FREE)
		if err != nil {
			return fmt.Errorf("vmimage: find a free loop device: %w", err)
		}
		dev := "/dev/loop" + strconv.Itoa(n)
		// The device is writable only when attached through a writable
		// open, and a kernel without CONFIG_BLK_DEV_WRITE_MOUNTED mounts
		// it only once no such open is left; the read-only one keeps it
		// attached until the mount holds it.
		rw, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("vmimage: %w", err)
		}
		err = unix.IoctlLoopConfigure(int(rw.Fd()), &unix.LoopConfig{Fd: uint32(img.Fd()), Info: unix.LoopInfo64{Flags: unix.LO_FLAGS_AUTOCLEAR}})
		if errors.Is(err, unix.EBUSY) {
			// Another process took the device first.
			_ = rw.Close()
			continue
		}
		if err != nil {
			return errors.Join(fmt.Errorf("vmimage: attach %s to %s: %w", img.Name(), dev, err), rw.Close())
		}
		ro, err := os.Open(dev)
		if err = errors.Join(err, rw.Close()); err != nil {
			return fmt.Errorf("vmimage: %w", err)
		}
		if err = unix.Mount(dev, dir, "xfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
			err = fmt.Errorf("vmimage: mount xfs from %s at %s: %w", dev, dir, err)
		}
		return errors.Join(err, ro.Close())
	}
	return errors.New("vmimage: other processes took every free loop device first")
}

// unmountWait is how long unmount tries a filesystem that is in use.
const unmountWait = 5 * time.Second

// unmount unmounts dir. A child this process forks holds every file open
// here until its exec, so a filesystem can be busy for a moment after its
// last file is closed. When it stays so, unmount detaches dir lazily, so
// nothing more reaches the filesystem through it, and fails.
func unmount(dir string) error {
	deadline := time.Now().Add(unmountWait)
	err := unix.Unmount(dir, 0)
	for errors.Is(err, unix.EBUSY) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		err = unix.Unmount(dir, 0)
	}
	if err == nil {
		return nil
	}
	err = fmt.Errorf("vmimage: unmount %s: %w", dir, err)
	if lazyErr := unix.Unmount(dir, unix.MNT_DETACH); lazyErr != nil {
		err = errors.Join(err, fmt.Errorf("vmimage: detach %s: %w", dir, lazyErr))
	}
	return err
}

// unmountLeftovers detaches the filesystems that builds a stopped server
// cut short left mounted in the work directories under tmp. Their loop
// devices then detach themselves.
func unmountLeftovers(tmp string) error {
	entries, err := os.ReadDir(tmp)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("vmimage: %w", err)
	}
	var errs []error
	for _, e := range entries {
		work := filepath.Join(tmp, e.Name())
		mnt, err := os.Lstat(filepath.Join(work, xfsMount))
		if err != nil {
			continue
		}
		parent, err := os.Lstat(work)
		if err != nil || mnt.Sys().(*syscall.Stat_t).Dev == parent.Sys().(*syscall.Stat_t).Dev {
			continue
		}
		if err = unix.Unmount(filepath.Join(work, xfsMount), unix.MNT_DETACH); err != nil {
			errs = append(errs, fmt.Errorf("vmimage: detach %s: %w", filepath.Join(work, xfsMount), err))
		}
	}
	return errors.Join(errs...)
}
