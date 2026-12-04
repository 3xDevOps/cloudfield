package vm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	// memoryFile is the guest memory Cloud Hypervisor writes into a
	// snapshot directory, and maps a woken guest's memory from.
	memoryFile = "memory-ranges"
	frameSize  = 4096
)

// hypervisorComm is the kernel's name for a Cloud Hypervisor process, which
// holds 15 bytes.
var hypervisorComm = cloudHypervisor[:15]

// ramRange is one range of guest memory and where it starts in the memory
// file.
type ramRange struct{ gpa, length, offset uint64 }

// savedRanges reads the ranges of guest memory from the saved state in dir:
// the table Cloud Hypervisor wrote the memory file by and maps it back by.
// The ranges follow one another in the file.
func savedRanges(dir string) ([]ramRange, error) {
	data, err := readNoFollow(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, fmt.Errorf("vm runtime: saved VM state: %w", err)
	}
	// The memory manager's state is JSON inside a JSON string.
	var state struct {
		Snapshots map[string]struct {
			Data struct {
				State string `json:"state"`
			} `json:"snapshot_data"`
		} `json:"snapshots"`
	}
	var memory struct {
		Ranges struct {
			Data []struct {
				GPA    uint64 `json:"gpa"`
				Length uint64 `json:"length"`
			} `json:"data"`
		} `json:"memory_ranges"`
	}
	if err = json.Unmarshal(data, &state); err == nil {
		err = json.Unmarshal([]byte(state.Snapshots["memory-manager"].Data.State), &memory)
	}
	if err != nil {
		return nil, fmt.Errorf("vm runtime: saved VM state in %s: %w", dir, err)
	}
	var ranges []ramRange
	var offset uint64
	for _, r := range memory.Ranges.Data {
		if r.GPA%frameSize != 0 || r.Length%frameSize != 0 || r.Length == 0 {
			return nil, fmt.Errorf("vm runtime: saved VM state in %s: guest memory range %#x+%#x is not whole pages", dir, r.GPA, r.Length)
		}
		ranges = append(ranges, ramRange{r.GPA, r.Length, offset})
		offset += r.Length
	}
	if len(ranges) == 0 {
		return nil, fmt.Errorf("vm runtime: saved VM state in %s names no guest memory range", dir)
	}
	return ranges, nil
}

// frameBytes is the size of a list of the page frames ranges span: one bit
// per frame from frame 0 to the end of the last range.
func frameBytes(ranges []ramRange) int {
	last := ranges[len(ranges)-1]
	return int(((last.gpa+last.length)/frameSize + 7) / 8)
}

// hypervisor is the process ID of the Cloud Hypervisor that runs key's
// guest: the monitor's child, not the unit's main process.
func (e *engine) hypervisor(ctx context.Context, key string) (int, error) {
	st, err := e.units.State(ctx, unitName(key))
	if err != nil {
		return 0, err
	}
	procs, err := os.ReadFile(filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), "cgroup.procs"))
	if err != nil {
		return 0, err
	}
	for field := range strings.FieldsSeq(string(procs)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			return 0, err
		}
		stat, err := os.ReadFile(filepath.Join(e.procRoot, field, "stat"))
		if err != nil {
			continue
		}
		// "pid (comm) state ppid ...": comm may hold spaces and brackets.
		open, end := strings.IndexByte(string(stat), '('), strings.LastIndexByte(string(stat), ')')
		if open < 0 || end < open {
			continue
		}
		rest := strings.Fields(string(stat[end+1:]))
		if string(stat[open+1:end]) == hypervisorComm && len(rest) > 1 && rest[1] == strconv.Itoa(st.MainPID) {
			return pid, nil
		}
	}
	return 0, fmt.Errorf("the monitor %d has no %s child in its unit", st.MainPID, cloudHypervisor)
}

// fileMap is one mapping of a file in a process: length bytes of the file
// from offset, at the address addr.
type fileMap struct {
	addr, offset, length uint64
	private              bool
}

// fileMaps is where process pid maps the file st describes, in the order
// of the file. The file is matched by device and inode, as the kernel
// lists a mapping, so no other file of the same name can stand in.
func (e *engine) fileMaps(pid int, st *unix.Stat_t) ([]fileMap, error) {
	data, err := os.ReadFile(filepath.Join(e.procRoot, strconv.Itoa(pid), "maps"))
	if err != nil {
		return nil, err
	}
	inode := fmt.Sprintf("%02x:%02x %d", unix.Major(st.Dev), unix.Minor(st.Dev), st.Ino)
	var maps []fileMap
	for line := range strings.SplitSeq(string(data), "\n") {
		// "from-to perms offset major:minor inode path"
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[3]+" "+fields[4] != inode {
			continue
		}
		var from, to, offset uint64
		if _, err = fmt.Sscanf(fields[0]+" "+fields[2], "%x-%x %x", &from, &to, &offset); err != nil {
			return nil, fmt.Errorf("process %d maps %q: %w", pid, line, err)
		}
		maps = append(maps, fileMap{from, offset, to - from, fields[1] == "rw-p"})
	}
	slices.SortFunc(maps, func(a, b fileMap) int { return cmp.Compare(a.offset, b.offset) })
	return maps, nil
}

// mappedPrivately is nil when key's Cloud Hypervisor maps the file f, and
// all of it, as the private guest memory ranges names: a guest that reads
// its memory from f and never writes it.
func (e *engine) mappedPrivately(ctx context.Context, key string, f *os.File, ranges []ramRange) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	last := ranges[len(ranges)-1]
	if total := last.offset + last.length; uint64(st.Size) != total {
		return fmt.Errorf("%s holds %d bytes, and the saved guest memory ranges %d", f.Name(), st.Size, total)
	}
	pid, err := e.hypervisor(ctx, key)
	if err != nil {
		return err
	}
	maps, err := e.fileMaps(pid, &st)
	if err != nil {
		return err
	}
	var covered uint64
	for _, m := range maps {
		if !m.private {
			return fmt.Errorf("process %d maps %s, but not as private memory", pid, f.Name())
		}
		if m.offset == covered {
			covered += m.length
		}
	}
	if covered != uint64(st.Size) {
		return fmt.Errorf("process %d maps %d bytes of %s from its start, not all %d as guest memory", pid, covered, f.Name(), st.Size)
	}
	return nil
}

// punchFrames punches out of the memory file f every frame that free, one
// bit per guest page frame from frame 0 to the end of the last range, lists
// as free. A bitmap of any other length lists nothing. It returns the bytes
// punched.
func punchFrames(f *os.File, ranges []ramRange, free []byte) (uint64, error) {
	if len(free) != frameBytes(ranges) {
		return 0, fmt.Errorf("the guest listed %d bytes of free frames, and its memory takes %d", len(free), frameBytes(ranges))
	}
	isFree := func(frame uint64) bool { return free[frame/8]&(1<<(frame%8)) != 0 }
	var punched uint64
	for _, r := range ranges {
		end := (r.gpa + r.length) / frameSize
		for frame := r.gpa / frameSize; frame < end; frame++ {
			if !isFree(frame) {
				continue
			}
			first := frame
			for frame < end && isFree(frame) {
				frame++
			}
			offset, length := r.offset+first*frameSize-r.gpa, (frame-first)*frameSize
			if err := unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, int64(offset), int64(length)); err != nil {
				return punched, fmt.Errorf("punch %d bytes at %d out of %s: %w", length, offset, f.Name(), err)
			}
			punched += length
		}
	}
	return punched, nil
}

// punchFree frees the disk under the memory a woken guest no longer uses:
// the frames its allocator holds free are punched out of the memory file
// the guest is mapped from, so the next save, which starts from a clone of
// that file, carries none of them. A page the guest wrote is a private
// copy no punch reaches, and its kernel zeroes every page it hands out, so
// nothing reads what a free frame held. A VM that never slept maps no file
// and has nothing to punch. Any doubt about the file, the mapping or the
// list is an error and punches nothing: the save is then only larger.
func (e *engine) punchFree(ctx context.Context, rec *record, free []byte) (uint64, error) {
	dir := e.path(rec.Key, snapshotDir)
	f, err := os.OpenFile(filepath.Join(dir, memoryFile), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	if rec.Saved {
		return 0, errors.New("the memory file is the saved state a wake restores")
	}
	ranges, err := savedRanges(dir)
	if err != nil {
		return 0, err
	}
	if err = e.mappedPrivately(ctx, rec.Key, f, ranges); err != nil {
		return 0, err
	}
	return punchFrames(f, ranges, free)
}

// privateMemory rewrites the VM configuration saved in dir to private guest
// memory, which mapping the memory file copy-on-write needs. Every save of
// a guest woken that way already says so, and is left alone.
func privateMemory(dir string) error {
	path := filepath.Join(dir, "config.json")
	data, err := readNoFollow(path)
	if err != nil {
		return fmt.Errorf("vm runtime: saved VM configuration: %w", err)
	}
	var cfg, memory map[string]json.RawMessage
	if err = json.Unmarshal(data, &cfg); err == nil {
		err = json.Unmarshal(cfg["memory"], &memory)
	}
	if err != nil {
		return fmt.Errorf("vm runtime: saved VM configuration in %s: %w", dir, err)
	}
	if string(memory["shared"]) != "true" {
		return nil
	}
	memory["shared"] = json.RawMessage("false")
	if cfg["memory"], err = json.Marshal(memory); err == nil {
		data, err = json.Marshal(cfg)
	}
	if err != nil {
		return fmt.Errorf("vm runtime: saved VM configuration in %s: %w", dir, err)
	}
	return writeFileAtomic(dir, path, data)
}

// swapSnapshot puts the saved state in next at dir. What dir held, the
// state a woken guest is mapped from, moves to next in the same step, so
// dir is a complete saved state at every moment. With its arguments
// exchanged it undoes itself.
func swapSnapshot(next, dir string) error {
	err := unix.Renameat2(unix.AT_FDCWD, next, unix.AT_FDCWD, dir, unix.RENAME_EXCHANGE)
	if errors.Is(err, fs.ErrNotExist) {
		err = os.Rename(next, dir)
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(dir))
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
