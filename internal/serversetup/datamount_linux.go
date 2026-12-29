package serversetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func storageCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

type dataMount struct {
	id   string
	file bool
}

const diskRecovery = "reconnect the original disk or, only if a new format was interrupted, run sudo /usr/local/bin/cloudfield-server remove-data-mount to clear the mount entry without erasing the disk"

func (m dataMount) checkDisk() error {
	if m.file {
		return nil
	}
	if _, err := os.Stat("/dev/disk/by-uuid/" + m.id); err != nil {
		return fmt.Errorf("%w: %s", err, diskRecovery)
	}
	return nil
}

// The unit is also the ownership record. Only accept exactly what we
// wrote, even during uninstall.
func (m dataMount) unit() string {
	kind := "disk"
	wait := ""
	if m.file {
		kind = "file"
	} else {
		device := "dev-disk-by\\x2duuid-" + strings.ReplaceAll(m.id, "-", "\\x2d") + ".device"
		wait = "Requires=" + device + "\nAfter=" + device + "\n"
	}
	return "# cloudfield-data " + kind + " " + m.id + "\n" + `[Unit]
Description=Mount the Cloudfield data directory
RequiresMountsFor=/var/lib
Before=cloudfield-server.service
` + wait + `
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/bin/cloudfield-server mount-data
ExecStop=/usr/bin/umount /var/lib/cloudfield

[Install]
RequiredBy=cloudfield-server.service
`
}

func parseDataUnit(body string) (dataMount, error) {
	var kind, id string
	_, err := fmt.Sscanf(body, "# cloudfield-data %s %s", &kind, &id)
	m := dataMount{id, kind == "file"}
	if err != nil || uuid.Validate(id) != nil || len(id) != 36 || m.unit() != body {
		return dataMount{}, fmt.Errorf("refusing to change unrecognized %s", dataUnit)
	}
	return m, nil
}

func installedMount() (dataMount, error) {
	fi, err := os.Lstat(dataUnit)
	if err != nil {
		return dataMount{}, err
	}
	uid, _ := fileOwner(fi)
	if !fi.Mode().IsRegular() || fi.Mode()&0022 != 0 || uid != 0 {
		return dataMount{}, fmt.Errorf("unsafe %s", dataUnit)
	}
	body, err := os.ReadFile(dataUnit)
	if err != nil {
		return dataMount{}, err
	}
	return parseDataUnit(string(body))
}

func (m dataMount) write() error {
	f, err := os.OpenFile(dataUnit, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(m.unit())
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dataUnit))
}

func (m dataMount) activate(ctx context.Context, ctl systemctl) error {
	if _, err := ctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := ctl(ctx, "enable", "--now", dataService); err != nil {
		return fmt.Errorf("%w (see journalctl -u %s)", err, dataService)
	}
	return m.verify(ctx, dataPath)
}

func (m dataMount) verify(ctx context.Context, target string) error {
	src, err := storageCommand(ctx, "findmnt", "-nr", "-o", "SOURCE", "-M", target)
	if err != nil {
		return err
	}
	if err := m.checkID(ctx, src); err != nil {
		return err
	}
	return CheckReflink(target)
}

func (m dataMount) checkID(ctx context.Context, path string) error {
	id, err := storageCommand(ctx, "blkid", "-p", "-o", "value", "-s", "UUID", path)
	if err != nil {
		return err
	}
	if id != m.id {
		return fmt.Errorf("%s has UUID %s, expected %s", path, id, m.id)
	}
	return nil
}

func checkImage(ctx context.Context, path string) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Nlink != 1 || st.Mode&0077 != 0 || st.Blocks*512 < st.Size {
		return fmt.Errorf("%s must be a fully reserved private file owned by root", path)
	}
	used, err := storageCommand(ctx, "losetup", "-j", path)
	if err != nil {
		return err
	}
	if used != "" {
		return fmt.Errorf("%s is in use: %s", path, used)
	}
	return nil
}

// MountData runs at boot. It can only mount the recorded UUID, never
// allocate a file or format a device.
func MountData() error {
	m, err := installedMount()
	if err != nil {
		return err
	}
	return m.mount(context.Background(), dataPath, dataImage)
}

func (m dataMount) mount(ctx context.Context, target, image string) (err error) {
	if err = emptyTarget(target); err != nil {
		return err
	}
	if err = os.Mkdir(target, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	dev := "/dev/disk/by-uuid/" + m.id
	if m.file {
		if err = checkImage(ctx, image); err != nil {
			return err
		}
		dev, err = storageCommand(ctx, "losetup", "--find", "--show", "--sector-size", "4096", "--direct-io=on", image)
		if err != nil {
			return err
		}
		// Detach on failure, or mark for automatic detach at unmount.
		defer func() {
			_, detachErr := storageCommand(context.Background(), "losetup", "-d", dev)
			err = errors.Join(err, detachErr)
		}()
		var dio string
		dio, err = storageCommand(ctx, "losetup", "-nO", "DIO", dev)
		if err != nil {
			return err
		}
		if dio != "1" {
			return fmt.Errorf("direct I/O is off for %s", dev)
		}
		// nodiscard alone still permits fstrim to punch holes in the file.
		if err = os.WriteFile("/sys/class/block/"+filepath.Base(dev)+"/queue/discard_max_bytes", []byte("0\n"), 0); err != nil {
			return err
		}
	}
	if err = m.checkID(ctx, dev); err != nil {
		return err
	}
	if err = unix.Mount(dev, target, "xfs", unix.MS_NOSUID|unix.MS_NODEV, "nodiscard"); err != nil {
		return fmt.Errorf("mount %s on %s: %w", dev, target, err)
	}
	if err = os.Chmod(target, 0700); err == nil {
		err = m.verify(ctx, target)
	}
	if err != nil {
		return errors.Join(err, unix.Unmount(target, 0))
	}
	return nil
}

func requireServerStopped(ctx context.Context, ctl systemctl) error {
	state, err := ctl(ctx, "show", "-p", "ActiveState", "--value", ServiceName+".service")
	if err != nil {
		return err
	}
	switch strings.TrimSpace(state) {
	case "inactive":
		return nil
	case "failed":
		pid, err := ctl(ctx, "show", "-p", "MainPID", "--value", ServiceName+".service")
		if err != nil {
			return err
		}
		if strings.TrimSpace(pid) == "0" {
			return nil
		}
	}
	return errors.New("stop cloudfield-server before removing its data mount")
}

func (m dataMount) removeImage(ctx context.Context, path string) error {
	// A previous removal may have unlinked the image before disabling the unit.
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := checkImage(ctx, path); err != nil {
		return err
	}
	if err := m.checkID(ctx, path); err != nil {
		return err
	}
	return os.Remove(path)
}

func (m dataMount) stop(ctx context.Context, ctl systemctl, target string) error {
	if _, err := ctl(ctx, "stop", dataService); err != nil {
		return fmt.Errorf("%w: close anything using %s and retry removal", err, target)
	}
	if err := emptyTarget(target); err != nil {
		// systemd skips ExecStop when a previous busy unmount left
		// the unit failed. Retry only on the original filesystem.
		if verifyErr := m.verify(ctx, target); verifyErr != nil {
			return errors.Join(err, verifyErr)
		}
		if unmountErr := unix.Unmount(target, 0); unmountErr != nil {
			return fmt.Errorf("unmount %s: %w: close anything using it and retry removal", target, unmountErr)
		}
		return emptyTarget(target)
	}
	return nil
}

// RemoveDataMount never removes a physical filesystem.
func RemoveDataMount(ctx context.Context, ctl systemctl, confirm func() error) error {
	unlock, err := lockStorage(storageLock)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := installedMount()
	if err != nil {
		return err
	}
	if err = requireServerStopped(ctx, ctl); err != nil {
		return err
	}
	if m.file {
		if err = confirm(); err != nil {
			return err
		}
	}
	if err = m.stop(ctx, ctl, dataPath); err != nil {
		return err
	}
	if m.file {
		if err = m.removeImage(ctx, dataImage); err != nil {
			return err
		}
	}
	if _, err = ctl(ctx, "disable", dataService); err != nil {
		return err
	}
	if err = os.Remove(dataUnit); err != nil {
		return err
	}
	_, err = ctl(ctx, "daemon-reload")
	return err
}
