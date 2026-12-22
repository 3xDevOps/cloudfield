package workersample

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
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
// holds dataDir, outside what DiskOf counts for those teams, by the
// blocks each holds.
func ReserveOf(cgroupRoot, dataDir string) func(context.Context, []teamkey.Key) (ReserveReading, error) {
	return func(ctx context.Context, teams []teamkey.Key) (ReserveReading, error) {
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
		disk, diskErr := reserveDisk(ctx, dataDir, teams)
		if diskErr == nil {
			r.DiskBytes = &disk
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

// reserveDisk adds up the blocks of every file and folder on dataDir's
// file system outside the folders of teams. A folder is entered once and
// a file with several names counts once, so a second mount of the file
// system adds nothing. Another file system mounted inside it is passed
// over, and so is what it hides.
func reserveDisk(ctx context.Context, dataDir string, teams []teamkey.Key) (uint64, error) {
	dataDir, err := filepath.Abs(dataDir)
	if err == nil {
		dataDir, err = filepath.EvalSymlinks(dataDir)
	}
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

	root, err := fileSystemRoot(dataDir)
	if err != nil {
		return 0, err
	}
	return blocksOutside(ctx, root, folders)
}

// fileSystemRoot is the highest folder above dir on dir's file system.
func fileSystemRoot(dir string) (string, error) {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return "", fmt.Errorf("lstat %s: %w", dir, err)
	}
	dev := st.Dev
	for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(dir) {
		if err := unix.Lstat(parent, &st); err != nil {
			return "", fmt.Errorf("lstat %s: %w", parent, err)
		}
		if st.Dev != dev {
			break
		}
		dir = parent
	}
	return dir, nil
}

// blocksOutside adds up root and what is below it on its file system. Of
// each of folders it reads only what was quarantined there.
func blocksOutside(ctx context.Context, root string, folders map[string]bool) (uint64, error) {
	var st unix.Stat_t
	err := unix.Lstat(root, &st)
	if err != nil {
		return 0, fmt.Errorf("lstat %s: %w", root, err)
	}
	dev := st.Dev
	total := uint64(st.Blocks) * 512
	entered, linked := map[uint64]bool{st.Ino: true}, map[uint64]bool{}
	count := 0
	for stack := []string{root}; len(stack) > 0; {
		if err = ctx.Err(); err != nil {
			return 0, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, readErr := os.ReadDir(dir)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return 0, readErr
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if folders[path] {
				stack = append(stack, filepath.Join(path, quarantined))
				continue
			}
			if err = unix.Lstat(path, &st); errors.Is(err, unix.ENOENT) {
				continue
			}
			if err != nil {
				return 0, fmt.Errorf("lstat %s: %w", path, err)
			}
			if st.Dev != dev {
				continue
			}
			if count++; count > reserveEntries {
				return 0, fmt.Errorf("workersample: the file system of %s has over %d entries", root, reserveEntries)
			}
			folder := st.Mode&unix.S_IFMT == unix.S_IFDIR
			seen := linked
			if folder {
				seen = entered
			}
			if folder || st.Nlink > 1 {
				if seen[st.Ino] {
					continue
				}
				seen[st.Ino] = true
			}
			total += uint64(st.Blocks) * 512
			if folder {
				stack = append(stack, path)
			}
		}
	}
	return total, nil
}
