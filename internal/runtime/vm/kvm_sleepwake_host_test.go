//go:build kvm

package vm

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// written is the bytes written so far to the device under the data
// directory.
func (s *sleepWake) written() uint64 {
	s.t.Helper()
	var st unix.Stat_t
	err := unix.Stat(s.e.root, &st)
	var stat []byte
	if err == nil {
		stat, err = os.ReadFile(fmt.Sprintf("/sys/dev/block/%d:%d/stat", unix.Major(st.Dev), unix.Minor(st.Dev)))
	}
	// The seventh field counts the 512-byte sectors written.
	var sectors uint64
	if fields := strings.Fields(string(stat)); err == nil && len(fields) > 6 {
		sectors, err = strconv.ParseUint(fields[6], 10, 64)
	}
	if err != nil || sectors == 0 {
		s.t.Fatalf("the writes to the device under %s: %q, %v", s.e.root, stat, err)
	}
	return sectors * 512
}

func allocatedBytes(t *testing.T, path string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Blocks) * 512
}

func extentCount(t *testing.T, path string) int {
	t.Helper()
	out, err := exec.Command("filefrag", path).CombinedOutput()
	var extents int
	if err == nil {
		// "<path>: 123 extents found"
		_, err = fmt.Sscanf(strings.TrimPrefix(strings.TrimSpace(string(out)), path+": "), "%d extent", &extents)
	}
	if err != nil {
		t.Fatalf("filefrag %s: %v: %s", path, err, out)
	}
	return extents
}

// dropCache has the page cache let go of path, whose data is on the disk.
func dropCache(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err == nil {
		err = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
		_ = f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
}

type earlyReader struct {
	stop, done chan struct{}
	reads      int
}

// readEarly reads the guest memory of key's next Cloud Hypervisor through
// /proc/<pid>/mem from the moment its mappings show, as a host agent that
// scans new processes does: the first page of each writable mapping of 256
// MiB or more and 64 pages at random, again whenever the mappings change.
// No wake may depend on being the first to touch a page.
func readEarly(e *engine, key string) *earlyReader {
	r := &earlyReader{stop: make(chan struct{}), done: make(chan struct{})}
	cgroup := filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key))
	go func() {
		defer close(r.done)
		var mem *os.File
		defer func() {
			if mem != nil {
				_ = mem.Close()
			}
		}()
		var pid, last string
		page := make([]byte, frameSize)
		for rounds := 0; rounds < 8; {
			select {
			case <-r.stop:
				return
			default:
			}
			if mem == nil {
				procs, _ := os.ReadFile(filepath.Join(cgroup, "cgroup.procs"))
				for field := range strings.FieldsSeq(string(procs)) {
					if comm, _ := os.ReadFile("/proc/" + field + "/comm"); strings.TrimSpace(string(comm)) == hypervisorComm {
						pid = field
						mem, _ = os.Open("/proc/" + field + "/mem")
					}
				}
				if mem == nil {
					goruntime.Gosched()
					continue
				}
			}
			maps, _ := os.ReadFile("/proc/" + pid + "/maps")
			var starts, sizes []uint64
			for line := range strings.SplitSeq(string(maps), "\n") {
				fields := strings.Fields(line)
				var from, to uint64
				if len(fields) < 5 || !strings.HasPrefix(fields[1], "rw") {
					continue
				}
				if _, err := fmt.Sscanf(fields[0], "%x-%x", &from, &to); err == nil && to-from >= 256<<20 {
					starts, sizes = append(starts, from), append(sizes, to-from)
				}
			}
			seen := fmt.Sprint(starts, sizes)
			if len(starts) == 0 || seen == last {
				time.Sleep(200 * time.Microsecond)
				continue
			}
			last = seen
			rounds++
			for i, start := range starts {
				for n := range 65 {
					addr := start
					if n > 0 {
						addr += rand.Uint64N(sizes[i]/frameSize) * frameSize
					}
					if _, err := mem.ReadAt(page, int64(addr)); err == nil {
						r.reads++
					}
				}
			}
		}
	}()
	return r
}

// end stops the reader and returns the pages it read.
func (r *earlyReader) end() int {
	close(r.stop)
	<-r.done
	return r.reads
}

// saveChecked saves the VM as save does, with the punch of the guest's
// free frames taken apart so that it can be checked against all of the
// guest's memory: the guest lists its free frames, is paused, and every
// page of its memory is read through the monitor; then the frames are
// punched, the paused guest is saved, the page cache lets go of the new
// memory file and every page is read from the disk. A page may differ only
// if the guest listed its frame as free and it now reads as zero. It
// returns how many pages differ and the file offsets of those that may
// not. shift moves the range table the punch goes by, which punches frames
// the guest uses: the control that this check can fail. The check finds a
// frame of a page by the range table the punch goes by, so it catches a
// punch of frames the guest did not list, and not a file Cloud Hypervisor
// lays out in another order than that table: the guest's own pattern and
// loops catch that, after the wake.
func (s *sleepWake) saveChecked(shift uint64) (differ int, wrong []int64) {
	t, e, key := s.t, s.e, s.key
	t.Helper()
	ctx := t.Context()
	if _, ok := e.syncGuest(ctx, key, 0); !ok {
		t.Fatal("the guest did not sync")
	}
	e.awaitReported(ctx, key)
	free, ok := e.syncGuest(ctx, key, e.listBytes(key))
	if !ok || free.Error != "" {
		t.Fatalf("the guest listed no free frames: %q", free.Error)
	}
	if err := newCHAPI(e.path(key, apiSocket)).pause(ctx); err != nil {
		t.Fatal(err)
	}
	dir := e.path(key, snapshotDir)
	ranges, err := savedRanges(dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, memoryFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err = e.mappedPrivately(ctx, key, f, ranges); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	pid, err := e.hypervisor(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	maps, err := e.fileMaps(pid, &st)
	if err != nil {
		t.Fatal(err)
	}
	mem, err := os.Open(fmt.Sprintf("/proc/%d/mem", pid))
	if err != nil {
		t.Fatal(err)
	}
	seed := maphash.MakeSeed()
	before := make([]uint64, st.Size/frameSize)
	for _, m := range maps {
		sumPages(t, io.NewSectionReader(mem, int64(m.addr), int64(m.length)), func(page int, data []byte) {
			before[m.offset/frameSize+uint64(page)] = maphash.Bytes(seed, data)
		})
	}
	_ = mem.Close()

	punchBy := slices.Clone(ranges)
	for i := range punchBy {
		punchBy[i].offset += shift
	}
	punched, err := punchFrames(f, punchBy, free.Bits)
	if err != nil {
		t.Fatal(err)
	}
	s.save()
	saved := filepath.Join(dir, memoryFile)
	dropCache(t, saved)
	after, err := os.Open(saved)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = after.Close() }()
	listed := func(offset uint64) bool {
		for _, r := range ranges {
			if offset >= r.offset && offset < r.offset+r.length {
				frame := (r.gpa + offset - r.offset) / frameSize
				return free.Bits[frame/8]&(1<<(frame%8)) != 0
			}
		}
		return false
	}
	zero := make([]byte, frameSize)
	sumPages(t, io.NewSectionReader(after, 0, st.Size), func(page int, data []byte) {
		if maphash.Bytes(seed, data) == before[page] {
			return
		}
		differ++
		if offset := uint64(page) * frameSize; !listed(offset) || !bytes.Equal(data, zero) {
			wrong = append(wrong, int64(offset))
		}
	})
	t.Logf("the punch freed %d MiB of the memory file; %d of %d pages differ between the paused guest and its saved memory, %d of them wrongly", punched>>20, differ, len(before), len(wrong))
	return differ, wrong
}

// sumPages calls page with each whole page r holds, in order.
func sumPages(t *testing.T, r io.Reader, page func(index int, data []byte)) {
	t.Helper()
	buf := make([]byte, 4<<20)
	for index := 0; ; {
		n, err := io.ReadFull(r, buf)
		for p := 0; p+frameSize <= n; p += frameSize {
			page(index, buf[p:p+frameSize])
			index++
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return
		}
		if err != nil {
			t.Fatalf("read page %d: %v", index, err)
		}
	}
}
