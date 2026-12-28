package serversetup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const (
	dataPath    = "/var/lib/aether"
	dataImage   = dataPath + ".xfs"
	dataService = "aether-data.service"
	dataUnit    = "/etc/systemd/system/" + dataService
)

type systemctl func(context.Context, ...string) (string, error)

func lockStorage() (*os.File, error) {
	f, err := os.Open(filepath.Dir(dataPath))
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock installer storage: %w", err)
	}
	return f, nil
}

func requireAbsent(paths ...string) error {
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s already exists, refusing to prepare new storage", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func emptyTarget(path string) error {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS, &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Mode&0022 != 0 ||
		st.Attributes_mask&unix.STATX_ATTR_MOUNT_ROOT == 0 || st.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0 {
		return fmt.Errorf("%s must be an unmounted directory owned and writable only by root", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("refusing to hide files in %s, see docs/install.md#moving-the-data-directory-to-xfs", path)
	}
	return nil
}

func fileGiB(free, requested int64) (int64, error) {
	size := requested
	if size == 0 {
		size = min(100, free-30)
	}
	if size < 16 || size > free-30 {
		return 0, fmt.Errorf("have %d GiB free, need at least 16 GiB for Cloudfield and 30 GiB left for the system and Docker", free)
	}
	return size, nil
}

var ErrInstallDeclined = errors.New("installation declined")

const MissingStorage = "without a terminal, pass --data-storage existing, --data-storage /dev/DISK or --data-storage file --data-file-size-gib N"

// A nil input means a script. Only an explicit disk path or a file and
// size can authorize new storage without a terminal.
type DataOptions struct {
	Mode    string
	SizeGiB int64
	Input   io.Reader
}

func (o DataOptions) chooseStorage(ctx context.Context, w io.Writer) (*spareDisk, int64, error) {
	var d *spareDisk
	if o.Mode != "file" {
		requested := o.Mode
		if requested == "auto" {
			requested = ""
		}
		var err error
		d, err = findSpare(ctx, w, requested, o.Input != nil)
		if err != nil {
			return nil, 0, err
		}
	}
	var size int64
	if d == nil {
		fs, err := disk.Filesystem(filepath.Dir(dataImage))
		if err != nil {
			return nil, 0, err
		}
		size, err = fileGiB(int64(fs.FreeBytes>>30), o.SizeGiB)
		if err != nil {
			return nil, 0, err
		}
	}
	if o.Input != nil {
		if err := confirmNewStorage(ctx, w, o.Input, d, size); err != nil {
			return nil, 0, err
		}
	}
	return d, size, nil
}

func confirmNewStorage(ctx context.Context, w io.Writer, input io.Reader, d *spareDisk, size int64) error {
	if d != nil {
		return ConfirmStorage(ctx, w, input, fmt.Sprintf("Format %s (%d GiB) for Cloudfield?", d.path, d.bytes>>30))
	}
	return ConfirmStorage(ctx, w, input, fmt.Sprintf("Reserve %d GiB in %s for Cloudfield?", size, dataImage))
}

// ConfirmStorage requires an affirmative, newline-terminated answer.
func ConfirmStorage(ctx context.Context, w io.Writer, r io.Reader, question string) error {
	if _, err := fmt.Fprintf(w, "%s [y/N] ", question); err != nil {
		return err
	}
	if tty, ok := r.(*os.File); ok {
		stop := context.AfterFunc(ctx, func() { _ = tty.SetReadDeadline(time.Now()) })
		defer stop()
	}
	reply, err := bufio.NewReader(r).ReadString('\n')
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("read confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(reply)) {
	case "yes", "y":
		return nil
	case "", "n", "no":
		return ErrInstallDeclined
	default:
		return errors.New("expected yes or no")
	}
}

// Prepare runs only for a VM install. The staged binary and packages
// must stay untouched until both storage and package questions pass.
func (o DataOptions) Prepare(ctx context.Context, w io.Writer, path string, ctl systemctl, ready func() error) error {
	if o.Input == nil && (o.Mode == "auto" || o.Mode == "file" && o.SizeGiB == 0) {
		return errors.New(MissingStorage)
	}
	if o.Mode == "" || o.Mode == "existing" || path != dataPath {
		if err := CheckReflink(path); err != nil {
			return err
		}
		return ready()
	}
	lock, err := lockStorage()
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	m, err := installedMount()
	switch {
	case err == nil:
		if err = m.checkDisk(); err != nil {
			return err
		}
		if err = ready(); err != nil {
			return err
		}
		return m.activate(ctx, ctl)
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	var fs unix.Statfs_t
	err = unix.Statfs(path, &fs)
	if errors.Is(err, unix.ENOENT) {
		err = unix.Statfs(filepath.Dir(path), &fs)
	}
	if err != nil {
		return err
	}
	if fs.Type == unix.XFS_SUPER_MAGIC {
		checkErr := CheckReflink(path)
		if checkErr == nil {
			return ready()
		}
		if !errors.Is(checkErr, unix.EOPNOTSUPP) {
			return checkErr
		}
	}
	if err = requireAbsent(UnitPath, DefaultConfigPath, NewConfigPath, dataImage, "/var/lib/cloudfield"); err != nil {
		return err
	}
	if err = emptyTarget(path); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(w, "A separate disk is better for a real server, and a file is fine for trying Cloudfield out.")
	d, n, err := o.chooseStorage(ctx, w)
	if err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	if _, err := ctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	for _, unit := range []string{"var-lib-aether.mount", dataService, ServiceName + ".service"} {
		state, err := ctl(ctx, "show", "-p", "LoadState", "--value", unit)
		if err != nil {
			return err
		}
		if strings.TrimSpace(state) != "not-found" {
			return fmt.Errorf("systemd already knows %s, refusing to prepare new storage", unit)
		}
	}
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		if err := InstallPackages(ctx, []string{"xfsprogs"}); err != nil {
			return err
		}
	}
	if err := emptyTarget(path); err != nil {
		return err
	}
	m = dataMount{uuid.NewString(), d == nil}
	if d == nil {
		_, _ = fmt.Fprintf(w, "Reserving %d GiB in %s for Cloudfield.\n", n, dataImage)
		if err := createImage(ctx, dataImage, n<<30, m.id); err != nil {
			return err
		}
		if err := m.write(); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(w, "Checking every block on %s before formatting it for Cloudfield.\n", d.path)
		if err := d.format(ctx, m); err != nil {
			return err
		}
	}
	return m.activate(ctx, ctl)
}

func createImage(ctx context.Context, path string, size int64, id string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".aether.xfs-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err := unix.Fallocate(int(f.Fd()), 0, 0, size); err != nil {
		return fmt.Errorf("reserve %s: %w", path, err)
	}
	// Match the loop sector even on 4Kn hosts. Discard would punch
	// holes in the reservation.
	if _, err := storageCommand(ctx, "mkfs.xfs", "-K", "-s", "size=4096", "-m", "reflink=1,uuid="+id, f.Name()); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	return syncDir(filepath.Dir(path))
}
