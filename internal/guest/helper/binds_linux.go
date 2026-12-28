package helper

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// checkHomeBinds confirms that each file-service mount other than an
// overlay is still a mount point at its target and shows its own share
// there, by device and inode, as Docker checks a subpath mount. A mount
// covered by a later one, on its target or a directory above it, would show
// the session what lies beneath instead: for an added login, the home's own
// sign-in under the added login's name. Which file each share holds is the
// host's to decide; this proves only that the guest shows it. A later state
// mount covers a login on purpose, once it seeded its copy
// (runtime.ValidateMounts), so a mount beneath one is not checked.
func checkHomeBinds(root, mountinfo string, mounts []guest.Mount) error {
	var points map[string]bool
	for i, m := range mounts {
		if m.Volume != guest.VolumeHome || m.Overlay || underState(m.Target, mounts[i+1:]) {
			continue
		}
		if points == nil {
			var err error
			if points, err = mountPoints(mountinfo); err != nil {
				return fmt.Errorf("check the file-service mounts: %w", err)
			}
		}
		if err := checkHomeBind(root, m, points); err != nil {
			return err
		}
	}
	return nil
}

func checkHomeBind(root string, m guest.Mount, points map[string]bool) error {
	want, err := shareStat(root, m.Source)
	if err != nil {
		return fmt.Errorf("check the mount at %s: share %s: %w", m.Target, m.Source, err)
	}
	real, err := filepath.EvalSymlinks(m.Target)
	if err != nil {
		return fmt.Errorf("check the mount at %s: %w", m.Target, err)
	}
	if !points[real] {
		return fmt.Errorf("%s is not a mount point in the guest, so it does not show file-service share %s", m.Target, m.Source)
	}
	var have unix.Stat_t
	if err := unix.Stat(m.Target, &have); err != nil {
		return fmt.Errorf("check the mount at %s: %w", m.Target, err)
	}
	if have.Dev != want.Dev || have.Ino != want.Ino {
		return fmt.Errorf("%s in the guest is device %d inode %d, not file-service share %s (device %d inode %d): another mount covers it", m.Target, have.Dev, have.Ino, m.Source, want.Dev, want.Ino)
	}
	return nil
}

func underState(target string, later []guest.Mount) bool {
	for _, m := range later {
		if m.Volume == guest.VolumeState && (target == m.Target || strings.HasPrefix(target, m.Target+"/")) {
			return true
		}
	}
	return false
}

// shareStat stats the share's entry beneath the file service's root, as
// bind opens it.
func shareStat(root, source string) (unix.Stat_t, error) {
	var st unix.Stat_t
	rootFD, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return st, err
	}
	defer func() { _ = unix.Close(rootFD) }()
	fd, err := unix.Openat2(rootFD, source, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return st, err
	}
	defer func() { _ = unix.Close(fd) }()
	return st, unix.Fstat(fd, &st)
}

// mountPoints lists the mount points in a mountinfo file, decoded.
func mountPoints(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	points := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), " ")
		if len(fields) < 5 {
			return nil, fmt.Errorf("%s: malformed line %q", path, scanner.Text())
		}
		point, err := unescapeMountinfo(fields[4])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		points[point] = true
	}
	return points, scanner.Err()
}

// unescapeMountinfo decodes the kernel's \ooo escapes of space, tab,
// newline and backslash.
func unescapeMountinfo(s string) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+4 > len(s) {
			return "", errors.New("truncated escape in " + strconv.Quote(s))
		}
		n, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
		if err != nil {
			return "", fmt.Errorf("bad escape in %q: %w", s, err)
		}
		b.WriteByte(byte(n))
		i += 3
	}
	return b.String(), nil
}
