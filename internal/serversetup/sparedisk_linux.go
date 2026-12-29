package serversetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type spareDisk struct {
	path  string
	bytes int64
	dev   string
	seq   int
}

// Exclude synthetic disks such as zram and nbd, also reported as "disk".
var wholeDiskName = regexp.MustCompile(`^((sd|vd|xvd)[a-z]+|nvme[0-9]+n[0-9]+)$`)

func spareCandidates(ctx context.Context) ([]spareDisk, error) {
	out, err := storageCommand(ctx, "lsblk", "--json", "--bytes", "--tree", "--output",
		"KNAME,MODEL,TYPE,SIZE,MAJ:MIN,DISK-SEQ,RO,RM,FSTYPE,PTTYPE,MOUNTPOINTS")
	if err != nil {
		return nil, err
	}
	var tree struct {
		BlockDevices []struct {
			KName, Model, Type, FSType, PTType string
			Size                               int64
			Dev                                string `json:"maj:min"`
			Seq                                int    `json:"disk-seq"`
			RO, RM                             *bool
			Mountpoints                        []*string
			Children                           []json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(out), &tree); err != nil {
		return nil, fmt.Errorf("read lsblk: %w", err)
	}
	var disks []spareDisk
	for _, b := range tree.BlockDevices {
		// Azure local NVMe and EC2 instance storage can disappear on deallocation.
		if strings.HasPrefix(b.Model, "Microsoft NVMe Direct Disk") || strings.Contains(b.Model, "Instance Storage") {
			continue
		}
		if b.Type == "disk" && wholeDiskName.MatchString(b.KName) && b.Size >= 16<<30 && b.Dev != "" && b.Seq > 0 &&
			b.RO != nil && !*b.RO && b.RM != nil && !*b.RM && b.FSType == "" && b.PTType == "" &&
			len(b.Mountpoints) == 1 && b.Mountpoints[0] == nil && len(b.Children) == 0 {
			disks = append(disks, spareDisk{"/dev/" + b.KName, b.Size, b.Dev, b.Seq})
		}
	}
	return disks, nil
}

func findSpare(ctx context.Context, w io.Writer, requested string, interactive bool) (*spareDisk, error) {
	disks, err := spareCandidates(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range disks {
		if requested != "" && requested != d.path {
			continue
		}
		if !interactive && requested != "" {
			// An explicit scripted selection needs only the final exclusive scan.
			return &d, nil
		}
		_, _ = fmt.Fprintf(w, "Checking all %d GiB on %s for data.\n", d.bytes>>30, d.path)
		f, err := os.OpenFile(d.path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_EXCL, 0)
		if err == nil {
			err = d.check(ctx, f)
			_ = f.Close()
		}
		if err == nil {
			return &d, nil
		}
		if requested != "" {
			return nil, fmt.Errorf("check %s: %w", d.path, err)
		}
	}
	if requested != "" {
		return nil, fmt.Errorf("%s is not an unused whole disk of at least 16 GiB", requested)
	}
	return nil, ctx.Err()
}

// Signatures alone miss raw data, damaged filesystems and old partitions.
func checkAllZero(ctx context.Context, r io.Reader, size int64) error {
	zero := make([]byte, 1<<20)
	buf := make([]byte, len(zero))
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := buf[:min(size, int64(len(buf)))]
		if _, err := io.ReadFull(r, part); err != nil {
			return err
		}
		if !bytes.Equal(part, zero[:len(part)]) {
			return errors.New("disk contains data")
		}
		size -= int64(len(part))
	}
	return nil
}

// O_EXCL protects against mounts, swap and device holders. Watch the kernel's
// completed write and discard counts too, since raw writers can ignore flock.
func (d *spareDisk) writes() (string, error) {
	data, err := os.ReadFile("/sys/dev/block/" + d.dev + "/stat")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 15 || fields[8] != "0" {
		return "", errors.New("cannot establish that the disk is idle")
	}
	return fields[4] + "/" + fields[11], nil
}

func (d *spareDisk) check(ctx context.Context, f *os.File) error {
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFBLK || fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)) != d.dev || strconv.IntSize != 64 {
		return errors.New("unexpected disk device")
	}
	seq, err := unix.IoctlGetInt(fd, unix.BLKGETDISKSEQ)
	if err != nil {
		return err
	}
	if seq != d.seq {
		return errors.New("disk was replaced")
	}
	size, err := unix.IoctlGetInt(fd, unix.BLKGETSIZE64)
	if err != nil {
		return err
	}
	if int64(size) != d.bytes {
		return errors.New("disk size changed")
	}
	links, err := storageCommand(ctx, "udevadm", "info", "--query=symlink", "--name", d.path)
	if err != nil {
		return err
	}
	for _, link := range strings.Fields(links) {
		if strings.HasPrefix(link, "disk/azure/local/") || link == "disk/azure/resource" {
			return errors.New("temporary Azure storage cannot hold server data")
		}
	}
	before, err := d.writes()
	if err != nil {
		return err
	}
	if err = checkAllZero(ctx, f, d.bytes); err != nil {
		return err
	}
	disks, err := spareCandidates(ctx)
	if err != nil {
		return err
	}
	after, err := d.writes()
	if err != nil {
		return err
	}
	if before != after || !slices.Contains(disks, *d) {
		return errors.New("disk changed during the check")
	}
	return nil
}

func (d *spareDisk) format(ctx context.Context, m dataMount) error {
	f, err := os.OpenFile(d.path, os.O_RDWR|unix.O_NOFOLLOW|unix.O_EXCL, 0)
	if err != nil {
		return err
	}
	if err = d.check(ctx, f); err == nil {
		if err = emptyTarget(dataPath); err == nil {
			// After a crash we may only mount this UUID, never retry mkfs.
			err = m.write()
		}
	}
	if err == nil {
		if err = formatExclusive(ctx, f, m.id); err != nil {
			err = fmt.Errorf("%w: %s", err, diskRecovery)
		}
	}
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("prepare %s: %w", d.path, err)
	}
	_, err = storageCommand(ctx, "udevadm", "trigger", "--action=change", "--settle", "/sys/dev/block/"+d.dev)
	return err
}

// mkfs.xfs needs its own exclusive open. Give it a temporary loop backed
// by the checked descriptor so the disk stays claimed even across hotplug.
func formatExclusive(ctx context.Context, f *os.File, uuid string) error {
	sector, err := unix.IoctlGetUint32(int(f.Fd()), unix.BLKSSZGET)
	if err != nil {
		return err
	}
	ctrl, err := os.Open("/dev/loop-control")
	if err != nil {
		return err
	}
	defer func() { _ = ctrl.Close() }()
	n, err := unix.IoctlRetInt(int(ctrl.Fd()), unix.LOOP_CTL_GET_FREE)
	if err != nil {
		return err
	}
	loop, err := os.OpenFile(fmt.Sprintf("/dev/loop%d", n), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = loop.Close() }()
	config := unix.LoopConfig{Fd: uint32(f.Fd()), Size: sector, Info: unix.LoopInfo64{Flags: unix.LO_FLAGS_AUTOCLEAR | unix.LO_FLAGS_DIRECT_IO}}
	if err := unix.IoctlLoopConfigure(int(loop.Fd()), &config); err != nil {
		return fmt.Errorf("attach %s: %w", loop.Name(), err)
	}
	cmd := exec.CommandContext(ctx, "mkfs.xfs", "-K", "-m", "reflink=1,uuid="+uuid, "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{loop}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mkfs.xfs: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return loop.Sync()
}
