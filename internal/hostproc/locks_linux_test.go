package hostproc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// fakeHost is a fake /proc. The target is a real open file whose fdinfo in
// proc/self says it is inode 578521 on mount 37, device 254:32, "fe:20" in
// lock lines, written ID below.
type fakeHost struct {
	t      *testing.T
	proc   string
	target *Target
	file   *os.File
}

const id = "fe:20:578521"

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{t: t, proc: t.TempDir()}
	f, err := os.Create(filepath.Join(t.TempDir(), "target"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	h.file = f
	h.write(filepath.Join("self", "fdinfo", fmt.Sprint(f.Fd())), "pos:\t0\nflags:\t02\nmnt_id:\t37\nino:\t578521\n")
	h.write("uptime", "100000.00 90000.00\n")
	h.write(filepath.Join("self", "mountinfo"), "21 1 254:1 / / rw - ext4 /dev/vda rw\n37 21 254:32 / /home rw - xfs /dev/vdc rw\n")
	if h.target, err = NewTarget(h.proc, f); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { beforeRecheck = func(string) {} })
	return h
}

func (h *fakeHost) write(rel, body string) {
	h.t.Helper()
	path := filepath.Join(h.proc, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// locks writes /proc/locks; ID in a line is the target's device and inode.
func (h *fakeHost) locks(lines ...string) {
	h.t.Helper()
	body := ""
	for i, l := range lines {
		body += fmt.Sprintf("%d: %s\n", i+1, strings.ReplaceAll(l, "ID", id))
	}
	h.write("locks", body)
}

// process puts pid, with command name comm, in cgroup, started 5 s after
// boot.
func (h *fakeHost) process(pid int, cgroup, comm string) {
	h.t.Helper()
	h.write(filepath.Join(fmt.Sprint(pid), "cgroup"), "0::"+cgroup+"\n")
	h.stat(pid, comm, "S", 500)
	if err := os.MkdirAll(filepath.Join(h.proc, fmt.Sprint(pid), "fd"), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeHost) stat(pid int, comm, state string, start uint64) {
	h.t.Helper()
	h.write(filepath.Join(fmt.Sprint(pid), "stat"), fmt.Sprintf("%d (%s) %s 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 %d 0 0\n", pid, comm, state, start))
}

// descriptor gives pid descriptor fd, linked to link, with an fdinfo of the
// header and then body; ID in body is the target's device and inode.
func (h *fakeHost) descriptor(pid, fd int, link, body string) {
	h.t.Helper()
	if err := os.Symlink(link, filepath.Join(h.proc, fmt.Sprint(pid), "fd", fmt.Sprint(fd))); err != nil {
		h.t.Fatal(err)
	}
	h.write(filepath.Join(fmt.Sprint(pid), "fdinfo", fmt.Sprint(fd)), "pos:\t0\nflags:\t02\nmnt_id:\t52\nino:\t578521\n"+strings.ReplaceAll(body, "ID", id))
}

func (h *fakeHost) find(candidates ...Candidate) Holders {
	h.t.Helper()
	got, err := h.target.Find(context.Background(), candidates)
	if err != nil {
		h.t.Fatalf("Find: %v", err)
	}
	return got
}

// posix gives pid a descriptor whose fdinfo shows its classic write lock
// on byte at.
func (h *fakeHost) posix(pid, at int) {
	h.t.Helper()
	h.descriptor(pid, 9, "/home/db", fmt.Sprintf("lock:\t1: POSIX  ADVISORY  WRITE %d ID %d %d\n", pid, at, at))
}

func lock(kind string, write bool, start, end int64) Lock {
	return Lock{Kind: kind, Write: write, Start: start, End: end}
}

func TestFindPlacesClassicAndFlockLocksByPid(t *testing.T) {
	h := newFakeHost(t)
	h.locks(
		"POSIX  ADVISORY  WRITE 101 ID 1 1",
		"FLOCK  ADVISORY  WRITE 102 ID 0 EOF",
		"FLOCK  ADVISORY  WRITE 103 ID 0 EOF",
		"FLOCK  ADVISORY  WRITE 104 ID 0 EOF",
		"POSIX  ADVISORY  WRITE 105 ID 5 5",
		"POSIX  ADVISORY  WRITE 106 fe:21:578521 6 6",
		"-> POSIX  ADVISORY  WRITE 107 ID 7 7",
		"LEASE  ACTIVE    READ 108 ID 0 EOF",
		"POSIX  ADVISORY  WRITE 109 ID 9 9",
		"POSIX  ADVISORY  WRITE 110 ID 10 10",
		"FLOCK  ADVISORY  WRITE 111 ID 0 EOF",
		"FLOCK  ADVISORY  WRITE 112 ID 0 EOF",
		"FLOCK  ADVISORY  READ  113 ID 0 EOF",
		"FLOCK  ADVISORY  READ  113 ID 0 EOF",
		"POSIX  ADVISORY  WRITE 115 ID 15 15",
		"FLOCK  ADVISORY  READ  116 ID 0 EOF",
		"POSIX  ADVISORY  WRITE 117 ID 17 17",
		"FLOCK  ADVISORY  READ  118 ID 0 EOF",
		"FLOCK  ADVISORY  READ  119 ID 0 EOF",
		"FLOCK  ADVISORY  READ  120 ID 0 EOF",
		"POSIX  ADVISORY  WRITE 121 ID 21 21",
		"POSIX  ADVISORY  WRITE 122 ID 22 22",
		"POSIX  ADVISORY  WRITE 123 ID 23 23",
	)
	// A classic lock in a child cgroup of the session's root, as Sysbox
	// puts its init in /init.scope and its services beside it; its command
	// name holds ") ".
	h.process(101, "/s.scope/system.slice/x.service", "job) R 1 2")
	// 122 started after the table was read. 123's lock outlived its taker
	// in a process sharing the taker's descriptor table, and 123 is now
	// another process, whose own fdinfo does not show it.
	h.process(122, "/s.scope", "agent")
	h.stat(122, "agent", "S", 10000001)
	h.process(123, "/s.scope", "agent")
	// A flock whose taker still holds it.
	h.process(102, "/s.scope", "codex")
	h.descriptor(102, 3, "/home/.codex/auth.lock", "lock:\t1: FLOCK  ADVISORY  WRITE 102 ID 0 EOF\n")
	// 103 exited; 104 is another process with the taker's number now.
	h.process(104, "/s.scope", "other")
	h.descriptor(104, 3, "/home/notes", "")
	// 105 is in no candidate's cgroup.
	h.process(105, "/elsewhere.scope", "host")
	// 109 has exited, a zombie; 110 started in the tick the table was read.
	h.process(109, "/s.scope", "agent")
	h.stat(109, "agent", "Z", 500)
	h.process(110, "/s.scope", "agent")
	h.stat(110, "agent", "S", 10000000)
	// 111's flock line names another taker; 112's another mode.
	h.process(111, "/s.scope", "agent")
	h.descriptor(111, 3, "/home/db", "lock:\t1: FLOCK  ADVISORY  WRITE 999 ID 0 EOF\n")
	h.process(112, "/s.scope", "agent")
	h.descriptor(112, 3, "/home/db", "lock:\t1: FLOCK  ADVISORY  READ  112 ID 0 EOF\n")
	// 113 shows one flock for two identical rows.
	h.process(113, "/s.scope", "agent")
	h.descriptor(113, 3, "/home/db", "lock:\t1: FLOCK  ADVISORY  READ  113 ID 0 EOF\n")
	// 115 is in the second candidate.
	h.process(115, "/t.scope", "agent")
	// 116 shows its flock, and another descriptor's fdinfo is gone.
	h.process(116, "/s.scope", "agent")
	h.descriptor(116, 3, "/home/db", "lock:\t1: FLOCK  ADVISORY  READ  116 ID 0 EOF\n")
	h.descriptor(116, 4, "/home/gone", "")
	if err := os.Remove(filepath.Join(h.proc, "116", "fdinfo", "4")); err != nil {
		t.Fatal(err)
	}
	// 117's cgroup climbs out of the candidate's.
	h.process(117, "/s.scope/../elsewhere.scope", "agent")
	// 118's lock line is driver text after the header; 119's descriptor
	// names no path; 120's header has a key this reader does not know.
	h.process(118, "/s.scope", "agent")
	h.descriptor(118, 3, "/dmabuf:x", "size:\t4096\nname:\tx\nlock:\t1: FLOCK  ADVISORY  READ  118 ID 0 EOF\n")
	h.process(119, "/s.scope", "agent")
	h.descriptor(119, 3, "anon_inode:inotify", "lock:\t1: FLOCK  ADVISORY  READ  119 ID 0 EOF\n")
	h.process(120, "/s.scope", "agent")
	h.descriptor(120, 3, "/home/db", "")
	h.write(filepath.Join("120", "fdinfo", "3"), "pos:\t0\nflags:\t02\nodd:\t1\nino:\t578521\nlock:\t1: FLOCK  ADVISORY  READ  120 "+id+" 0 EOF\n")
	// 121 is in a candidate nested in the first.
	h.process(121, "/s.scope/inner.scope/a", "agent")
	// Each process with a classic row shows that lock, but for 123.
	for pid, at := range map[int]int{101: 1, 105: 5, 109: 9, 110: 10, 115: 15, 117: 17, 121: 21, 122: 22} {
		h.posix(pid, at)
	}

	got := h.find(Candidate{Cgroup: "/s.scope"}, Candidate{Cgroup: "/t.scope"}, Candidate{Cgroup: "/s.scope/inner.scope"})
	flockWrite, flockRead := lock("flock", true, 0, -1), lock("flock", false, 0, -1)
	if want := []Lock{lock("fcntl", true, 1, 1), flockWrite, flockRead}; !slices.Equal(got.Held[0], want) {
		t.Errorf("held by the first = %+v, want %+v", got.Held[0], want)
	}
	if want := []Lock{lock("fcntl", true, 15, 15)}; !slices.Equal(got.Held[1], want) {
		t.Errorf("held by the second = %+v, want %+v", got.Held[1], want)
	}
	if want := []Lock{lock("fcntl", true, 21, 21)}; !slices.Equal(got.Held[2], want) {
		t.Errorf("held by the nested = %+v, want %+v", got.Held[2], want)
	}
	want := []Lock{
		flockWrite, flockWrite, lock("fcntl", true, 5, 5), lock("fcntl", true, 9, 9), lock("fcntl", true, 10, 10),
		flockWrite, flockWrite, flockRead, flockRead, lock("fcntl", true, 17, 17), flockRead, flockRead, flockRead,
		lock("fcntl", true, 22, 22), lock("fcntl", true, 23, 23),
	}
	if !slices.Equal(got.Unknown, want) {
		t.Errorf("unknown =\n%+v\nwant\n%+v", got.Unknown, want)
	}
}

func TestFindRechecksEachProcess(t *testing.T) {
	h := newFakeHost(t)
	h.locks("POSIX  ADVISORY  WRITE 101 ID 1 1", "POSIX  ADVISORY  WRITE 102 ID 2 2", "POSIX  ADVISORY  WRITE 103 ID 3 3", "POSIX  ADVISORY  WRITE 104 ID 4 4")
	for pid := 101; pid <= 104; pid++ {
		h.process(pid, "/s.scope", "agent")
		h.posix(pid, pid-100)
	}
	// While each is placed, 101 moves to another cgroup below the root, 102
	// is replaced and 103 exits.
	beforeRecheck = func(dir string) {
		switch filepath.Base(dir) {
		case "101":
			h.write(filepath.Join("101", "cgroup"), "0::/s.scope/other.service\n")
		case "102":
			h.stat(102, "agent", "S", 600)
		case "103":
			h.stat(103, "agent", "Z", 500)
		}
	}
	got := h.find(Candidate{Cgroup: "/s.scope"})
	if want := []Lock{lock("fcntl", true, 4, 4)}; !slices.Equal(got.Held[0], want) || len(got.Unknown) != 3 {
		t.Fatalf("Find = %+v, want only the lock at 4 held, three unknown", got)
	}
}

func TestFindNamesOFDLocksOnlyThroughMonitors(t *testing.T) {
	h := newFakeHost(t)
	rows := []string{
		"OFDLCK ADVISORY  READ  -1 ID 124 124",
		"OFDLCK ADVISORY  READ  -1 ID 124 124",
		"OFDLCK ADVISORY  WRITE -1 ID 0 9",
		"OFDLCK ADVISORY  READ  -1 ID 300 300",
		"OFDLCK ADVISORY  READ  -1 ID 400 400",
		"OFDLCK ADVISORY  READ  -1 ID 500 500",
		"OFDLCK ADVISORY  READ  -1 ID 600 600",
	}
	h.locks(append(rows, "OFDLCK ADVISORY  READ  -1 ID 700 700")...)
	// Read again after the monitors, the table has a second read lock at
	// 500, which VM a took after the first read while another holder kept
	// the first, and none at 700, which VM a's monitor shows: its row in
	// the first read may have been another holder's. It has two at 300,
	// which both VMs' monitors show, one of them newer than the first read.
	beforeRecheck = func(path string) {
		if path == filepath.Join(h.proc, "locks") {
			h.locks(append(rows, "OFDLCK ADVISORY  READ  -1 ID 500 500", "OFDLCK ADVISORY  READ  -1 ID 300 300")...)
		}
	}
	read124 := lock("fcntl", false, 124, 124)
	// VM a's monitor shows the read lock at 124 on two descriptors, a
	// classic lock of the OFD lock's shape at 0-9, and the read locks at
	// 300, 500 and 700.
	h.process(201, "/vm-a.service", "cloudfield-server")
	h.descriptor(201, 7, "/data/homes/ada/db", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 124 124\n")
	h.descriptor(201, 8, "/data/homes/ada/db", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 124 124\nlock:\t2: POSIX  ADVISORY  WRITE 201 ID 0 9\nlock:\t3: OFDLCK ADVISORY  READ  -1 ID 300 300\nlock:\t4: OFDLCK ADVISORY  READ  -1 ID 500 500\nlock:\t5: OFDLCK ADVISORY  READ  -1 ID 700 700\n")
	// VM b's monitor shows the read locks at 124 and 300: two monitors for
	// one row at 300.
	h.process(202, "/vm-b.service", "cloudfield-server")
	h.descriptor(202, 7, "/data/homes/ada/db", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 124 124\nlock:\t2: OFDLCK ADVISORY  READ  -1 ID 300 300\n")
	// VM c's monitor pid now names a process outside its unit.
	h.process(203, "/elsewhere.service", "other")
	h.descriptor(203, 7, "/data/x", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 400 400\n")
	// VM d's monitor pid names a process in VM a's unit.
	h.process(204, "/vm-a.service", "cloudfield-server")
	h.descriptor(204, 7, "/data/x", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 600 600\n")
	// A container's process holds the lock at 400; containers are not read.
	h.process(301, "/c.scope", "omp")
	h.descriptor(301, 3, "/home/db", "lock:\t1: OFDLCK ADVISORY  READ  -1 ID 400 400\n")
	monitor := func(pid int) func() (int, error) { return func() (int, error) { return pid, nil } }
	got := h.find(
		Candidate{Cgroup: "/vm-a.service", Monitor: monitor(201)},
		Candidate{Cgroup: "/c.scope"},
		Candidate{Cgroup: "/vm-b.service", Monitor: monitor(202)},
		Candidate{Cgroup: "/vm-c.service", Monitor: monitor(203)},
		Candidate{Cgroup: "/vm-d.service", Monitor: monitor(204)},
	)
	if !slices.Equal(got.Held[0], []Lock{read124}) || !slices.Equal(got.Held[2], []Lock{read124}) || len(got.Held) != 2 {
		t.Errorf("held = %+v, want the read lock at 124 for VMs a and b only", got.Held)
	}
	want := []Lock{lock("fcntl", true, 0, 9), lock("fcntl", false, 300, 300), lock("fcntl", false, 400, 400), lock("fcntl", false, 500, 500), lock("fcntl", false, 600, 600), lock("fcntl", false, 700, 700)}
	if !slices.Equal(got.Unknown, want) {
		t.Errorf("unknown = %+v, want %+v", got.Unknown, want)
	}
}

func TestFindStaysWithinItsLimits(t *testing.T) {
	h := newFakeHost(t)
	// A first read with no row for the target is read once more.
	h.locks()
	beforeRecheck = func(path string) {
		if path == filepath.Join(h.proc, "locks") {
			h.locks("POSIX  ADVISORY  WRITE 101 ID 1 1")
		}
	}
	h.process(101, "/s.scope", "agent")
	h.posix(101, 1)
	if got := h.find(Candidate{Cgroup: "/s.scope"}); len(got.Held[0]) != 1 {
		t.Fatalf("Find after an empty read = %+v, want the lock held", got)
	}
	beforeRecheck = func(string) {}

	dir := filepath.Join(h.proc, "101")
	for _, b := range []budget{{fds: maxDescriptors}, {bytes: maxFdinfoBytes}} {
		if got := h.target.fdLocks(context.Background(), &b, dir); len(got) != 0 {
			t.Errorf("past budget %+v: %+v, want nothing read", b, got)
		}
	}
	s := &scan{t: h.target, ctx: context.Background(), candidates: []Candidate{{Cgroup: "/s.scope"}}, budgets: make([]budget, 1), since: 1 << 62, places: map[int]place{}}
	for pid := range maxPids {
		s.places[-1-pid] = place{at: -1}
	}
	past := Holders{Held: map[int][]Lock{}}
	if s.byPid(&past, []lockLine{{Lock: lock("fcntl", true, 1, 1), pid: 101, dev: h.target.dev, ino: h.target.ino}}); len(past.Unknown) != 1 {
		t.Errorf("past the process limit: %+v, want the lock unknown", past)
	}

	// Only complete lines are read: cut after "19", the range would end at
	// 19.
	h.write(filepath.Join("101", "fdinfo", "4"), "pos:\t0\nflags:\t02\nmnt_id:\t52\nino:\t578521\nlock:\t1: OFDLCK ADVISORY  READ  -1 "+id+" 100 199\n")
	info, err := os.ReadFile(filepath.Join(h.proc, "101", "fdinfo", "4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, locks, _, err := readFdinfo(filepath.Join(h.proc, "101", "fdinfo", "4"), int64(len(info)-2)); err != nil || len(locks) != 0 {
		t.Errorf("cut fdinfo = %+v, %v; want no lock", locks, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.target.lockLines(ctx); err == nil {
		t.Error("canceled read of /proc/locks succeeded")
	}
	// Over the limit, the pid with the most rows is named; OFD rows name none.
	h.write("locks", strings.Repeat("1: OFDLCK ADVISORY  READ  -1 fe:20:1 0 EOF\n", 150000)+
		"1: FLOCK  ADVISORY  WRITE 8 fe:20:1 0 EOF\n"+strings.Repeat("1: FLOCK  ADVISORY  WRITE 9 fe:20:1 0 EOF\n", maxLines-150000))
	if _, err := h.target.Find(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "pid 9 holds 49999 of the first 200000") {
		t.Errorf("Find over the line limit = %v, want the pid with the most rows named", err)
	}
	h.write(filepath.Join("self", "mountinfo"), strings.Repeat("21 1 254:1 / / rw - ext4 /dev/vda rw\n", maxLines)+"37 21 254:32 / /home rw - xfs /dev/vdc rw\n")
	if _, err := NewTarget(h.proc, h.file); err == nil {
		t.Error("NewTarget read mountinfo past the line limit")
	}
}

func TestMountIDAndStartTime(t *testing.T) {
	h := newFakeHost(t)
	if got, err := MountID(h.proc, h.file); err != nil || got != "37" {
		t.Fatalf("MountID = %q, %v", got, err)
	}
	h.process(101, "/c.scope", "job) Z 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20")
	if got, alive, err := startTime(filepath.Join(h.proc, "101")); err != nil || got != 500 || !alive {
		t.Fatalf("startTime = %d, %v, %v; want 500, alive", got, alive, err)
	}

	// Before Linux 5.14 fdinfo has no ino line: the mount and lock lines
	// still read, but the target cannot be known.
	h.write(filepath.Join("self", "fdinfo", fmt.Sprint(h.file.Fd())), "pos:\t0\nflags:\t02\nmnt_id:\t37\nlock:\t1: FLOCK  ADVISORY  READ  101 "+id+" 0 EOF\n")
	if got, err := MountID(h.proc, h.file); err != nil || got != "37" {
		t.Fatalf("MountID without ino = %q, %v", got, err)
	}
	if _, _, locks, _, err := readFdinfo(filepath.Join(h.proc, "self", "fdinfo", fmt.Sprint(h.file.Fd())), maxFdinfoFile); err != nil || len(locks) != 1 {
		t.Fatalf("lock lines without ino = %+v, %v", locks, err)
	}
	var old *OldKernelError
	if _, err := NewTarget(h.proc, h.file); !errors.As(err, &old) || old.Release != "" {
		t.Fatalf("NewTarget without an inode or a release = %v, want an OldKernelError with no release", err)
	}
	h.write(filepath.Join("sys", "kernel", "osrelease"), "5.10.0-test\n")
	if _, err := NewTarget(h.proc, h.file); !errors.As(err, &old) || old.Release != "5.10.0-test" {
		t.Fatalf("NewTarget without an inode = %v, want an OldKernelError naming 5.10.0-test", err)
	}
}

func TestFindRealKernel(t *testing.T) {
	t.Parallel()
	cgroup, err := Cgroup("/proc", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if cgroup == "/" {
		t.Skip("this process is in the root of its cgroup namespace, which no session's cgroup is")
	}
	path := filepath.Join(t.TempDir(), "db")
	if err = os.WriteFile(path, []byte("db"), 0o644); err != nil {
		t.Fatal(err)
	}
	open := func() *os.File {
		f, openErr := os.OpenFile(path, os.O_RDWR, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	posix, ofd, flock, target := open(), open(), open(), open()
	if err = unix.FcntlFlock(posix.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK, Start: 0, Len: 10}); err != nil {
		t.Fatal(err)
	}
	if err = unix.FcntlFlock(ofd.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK, Start: 100, Len: 100}); err != nil {
		t.Fatal(err)
	}
	if err = unix.Flock(int(flock.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	tgt, err := NewTarget("/proc", target)
	if err != nil {
		t.Fatal(err)
	}
	// Find refuses a process that started in the tick it reads the table.
	start, _, err := startTime("/proc/self")
	if err != nil {
		t.Fatal(err)
	}
	for {
		var seconds, hundredths uint64
		uptime, readErr := os.ReadFile("/proc/uptime")
		if readErr != nil {
			t.Fatal(readErr)
		}
		if _, err = fmt.Sscanf(string(uptime), "%d.%d", &seconds, &hundredths); err != nil {
			t.Fatal(err)
		}
		if seconds*userHZ+hundredths > start {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// This process is its own cgroup's monitor.
	got, err := tgt.Find(context.Background(), []Candidate{{Cgroup: cgroup, Monitor: func() (int, error) { return os.Getpid(), nil }}})
	if err != nil {
		t.Fatal(err)
	}
	want := []Lock{lock("fcntl", true, 0, 9), lock("flock", false, 0, -1), lock("fcntl", true, 100, 199)}
	held := got.Held[0]
	if len(got.Unknown) != 0 || len(held) != len(want) || slices.ContainsFunc(want, func(l Lock) bool { return !slices.Contains(held, l) }) {
		t.Fatalf("Find = %+v, want %+v held", got, want)
	}
}
