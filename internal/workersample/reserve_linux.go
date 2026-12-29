package workersample

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// reserveEntries is the most files and folders one disk measurement
// reads. A file system with more is not counted whole, and its reading is
// left out.
const reserveEntries = 4 << 20

// quarantined is the folder of a team's folder that teamslice.Account
// leaves out: what a removal kept for its receipt is the machine's.
const quarantined = "quarantine"

// ReserveOf measures the machine's own work for Sources.Reserve. CPU time
// and memory are those of every cgroup below cgroupRoot outside the
// slices of the sample's teams. Kernel threads are in no such cgroup and
// are not counted. Disk is every file and folder on the file system that
// holds store, outside what DiskOf counts for those teams, by the
// blocks each holds.
func ReserveOf(cgroupRoot, dataDir, store string) func(context.Context, []teamkey.Key, *disk.FileSet) (ReserveReading, error) {
	return func(ctx context.Context, teams []teamkey.Key, files *disk.FileSet) (ReserveReading, error) {
		var r ReserveReading
		var cpu, memory uint64
		cpuErr := outsideTeams(cgroupRoot, teams, func(dir string) error {
			stat, err := sysstats.CgroupCPU(dir)
			cpu += stat.UsageUsec
			return err
		})
		if cpuErr == nil {
			r.CPUUsec, r.CPUReadAt = &cpu, time.Now()
		}
		memErr := outsideTeams(cgroupRoot, teams, func(dir string) error {
			held, err := cgroupHeld(dir)
			memory += held
			return err
		})
		if memErr == nil {
			r.MemoryBytes = &memory
		}
		held, diskErr := reserveDisk(ctx, dataDir, store, teams, files)
		if diskErr == nil {
			r.DiskBytes = &held
		}
		return r, errors.Join(cpuErr, memErr, diskErr)
	}
}

// outsideTeams calls read once for each cgroup that holds no part of a
// slice of teams, and whose parent does: together they are every process
// of the machine outside those slices, each counted once. A cgroup that
// ended while it was read is passed over.
func outsideTeams(cgroupRoot string, teams []teamkey.Key, read func(dir string) error) error {
	own := map[string]bool{}
	for _, key := range teams {
		dir, err := teamslice.Path(cgroupRoot, key)
		if err != nil {
			return err
		}
		own[dir] = true
	}
	above := []string{cgroupRoot, filepath.Join(cgroupRoot, runtime.SessionSlice), filepath.Join(cgroupRoot, runtime.SessionSlice, teamslice.Parent)}
	for i, parent := range above {
		entries, err := os.ReadDir(parent)
		if i > 0 && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			dir := filepath.Join(parent, entry.Name())
			if !entry.IsDir() || own[dir] || i+1 < len(above) && dir == above[i+1] {
				continue
			}
			if err = read(dir); err == nil {
				continue
			}
			if _, statErr := os.Lstat(dir); errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return err
		}
	}
	return nil
}

// cgroupHeld is the memory of the cgroup at dir less its file cache, both
// lists of it: the machine reads that cache as unused.
func cgroupHeld(dir string) (uint64, error) {
	b, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return 0, err
	}
	current, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", filepath.Join(dir, "memory.current"), err)
	}
	b, err = os.ReadFile(filepath.Join(dir, "memory.stat"))
	if err != nil {
		return 0, err
	}
	var cache uint64
	found := 0
	for line := range strings.SplitSeq(string(b), "\n") {
		name, value, _ := strings.Cut(line, " ")
		if name != "active_file" && name != "inactive_file" {
			continue
		}
		v, parseErr := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("parse %s: %w", filepath.Join(dir, "memory.stat"), parseErr)
		}
		cache += v
		found++
	}
	if found != 2 {
		return 0, fmt.Errorf("%s has no active_file and inactive_file", filepath.Join(dir, "memory.stat"))
	}
	return current - min(cache, current), nil
}

// reserveDisk adds up the blocks of every file and folder on store's
// file system outside the folders of teams. A folder is entered once and
// a file with several names counts once, so a second mount of the file
// system adds nothing. Another file system mounted inside it is passed
// over, and so is what it hides.
func reserveDisk(ctx context.Context, dataDir, store string, teams []teamkey.Key, files *disk.FileSet) (uint64, error) {
	resolve := func(path string) (string, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(abs)
	}
	dataDir, err := resolve(dataDir)
	if err != nil {
		return 0, err
	}
	folders := map[string]bool{}
	for _, key := range teams {
		dir, dirErr := teamslice.Dir(dataDir, key)
		if dirErr != nil {
			return 0, dirErr
		}
		folders[dir] = true
	}

	store, err = resolve(store)
	if err != nil {
		return 0, err
	}
	root, err := fileSystemRoot(store, unix.Statx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	return mountOpen(unix.Openat2).blocksOutside(ctx, root, folders, files)
}

type mountStat func(int, string, int, int, *unix.Statx_t) error

func fileSystemRoot(dir string, stat mountStat) (*os.File, error) {
	type object struct{ mount, inode uint64 }
	identity := func(fd int, path string) (object, error) {
		var st unix.Statx_t
		const mask = unix.STATX_MNT_ID | unix.STATX_INO
		if err := stat(fd, path, unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, mask, &st); err != nil {
			return object{}, fmt.Errorf("statx %s: %w", path, err)
		}
		if st.Mask&mask != mask {
			return object{}, fmt.Errorf("statx %s: %w", path, errors.ErrUnsupported)
		}
		return object{st.Mnt_id, st.Ino}, nil
	}
	store := dir
	id, err := identity(unix.AT_FDCWD, dir)
	if err != nil {
		return nil, err
	}
	original := id
	for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(dir) {
		next, err := identity(unix.AT_FDCWD, parent)
		if err != nil {
			return nil, err
		}
		if next.mount != id.mount {
			break
		}
		dir, id = parent, next
	}
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(fd), dir)
	pinned, err := identity(int(root.Fd()), "")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	current, err := identity(unix.AT_FDCWD, store)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if pinned != id || current != original {
		_ = root.Close()
		return nil, fmt.Errorf("workersample: %s changed during measurement", store)
	}
	return root, nil
}

func (open mountOpen) blocksOutside(ctx context.Context, base *os.File, folders map[string]bool, files *disk.FileSet) (uint64, error) {
	root := base.Name()
	var st unix.Stat_t
	if err := unix.Fstat(int(base.Fd()), &st); err != nil {
		return 0, err
	}
	total := uint64(st.Blocks) * 512
	entered := map[uint64]bool{st.Ino: true}
	count := 0
	stack := []string{"."}
	read := func(dir string) error {
		f, err := open.child(base, dir, directory)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.EXDEV) {
			return nil
		}
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		for {
			if err = ctx.Err(); err != nil {
				return err
			}
			names, readErr := f.Readdirnames(256)
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if readErr != nil {
				return readErr
			}
			for _, name := range names {
				if err = ctx.Err(); err != nil {
					return err
				}
				path := filepath.Join(dir, name)
				entry, err := open.child(f, name, unix.O_PATH|unix.O_NOFOLLOW)
				if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EXDEV) {
					continue
				}
				if err != nil {
					return err
				}
				err = unix.Fstat(int(entry.Fd()), &st)
				_ = entry.Close()
				if err != nil {
					return err
				}
				if folders[filepath.Join(root, path)] {
					if st.Mode&unix.S_IFMT != unix.S_IFDIR {
						return fs.ErrInvalid
					}
					stack = append(stack, filepath.Join(path, quarantined))
					continue
				}
				if count++; count > reserveEntries {
					return fmt.Errorf("workersample: the file system of %s has over %d entries", root, reserveEntries)
				}
				folder := st.Mode&unix.S_IFMT == unix.S_IFDIR
				if folder {
					if entered[st.Ino] {
						continue
					}
					entered[st.Ino] = true
					stack = append(stack, path)
				} else if st.Nlink > 1 || strings.HasSuffix(name, ".raw") {
					// A store disk can acquire its first pin before the team walk.
					if !files.Claim(st.Dev, st.Ino) {
						continue
					}
				}
				total += uint64(st.Blocks) * 512
			}
		}
	}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if err := read(dir); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// DiskOf adds up what a team holds under dataDir, for Sources.Disk.
func DiskOf(dataDir string) func(context.Context, teamkey.Key, *disk.FileSet) (uint64, error) {
	return mountOpen(unix.Openat2).diskOf(dataDir)
}

func (open mountOpen) diskOf(dataDir string) func(context.Context, teamkey.Key, *disk.FileSet) (uint64, error) {
	return func(ctx context.Context, key teamkey.Key, files *disk.FileSet) (uint64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		dir, err := teamslice.Dir(dataDir, key)
		if err != nil {
			return 0, err
		}
		base, err := os.Open(dataDir)
		if err != nil {
			return 0, err
		}
		defer func() { _ = base.Close() }()
		rel, err := filepath.Rel(dataDir, dir)
		if err != nil {
			return 0, err
		}
		team, err := open.child(base, rel, directory)
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		defer func() { _ = team.Close() }()
		sizes, uncounted, err := files.MeasureStoredFS(ctx, teamTree{open, team}, filepath.Base(dir), quarantined)
		if err != nil {
			return 0, err
		}
		if uncounted {
			return 0, errors.New("workersample: the team's disk was not counted whole")
		}
		var total int64
		for entry, size := range sizes {
			if size < 0 || size > math.MaxInt64-total {
				return 0, fmt.Errorf("workersample: the team's disk does not add up at %s", entry)
			}
			total += size
		}
		return uint64(total), nil
	}
}
