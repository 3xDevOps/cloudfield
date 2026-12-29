package hostproc

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Lock is one flock or fcntl lock. End is -1 for a range to the end of the
// file, which a flock always covers.
type Lock struct {
	Kind  string // "flock" or "fcntl"
	Write bool
	Start int64
	End   int64
}

// Candidate is a cgroup whose processes may hold locks, by the cgroup v2
// path of its root, such as "/cloudfield.slice/docker-<id>.scope". Monitor, set
// for a VM, names the process in that cgroup whose descriptors hold the
// VM's OFD locks: Cloudfield's own monitor, not a process of the session.
type Candidate struct {
	Cgroup  string
	Monitor func() (int, error)
}

// Holders are the locks on a target that each candidate holds, by its
// index, and those whose holder could not be named. Both empty means no
// lock was seen: /proc/locks is not a snapshot, so a lock held throughout
// can be missed, and a caller may ask again.
type Holders struct {
	Held    map[int][]Lock
	Unknown []Lock
}

// Find reads at most maxLines of /proc/locks, which lists every lock on the
// host, and of mountinfo, and places at most maxPids processes. Per
// candidate it reads at most maxDescriptors descriptors and maxFdinfoBytes
// of fdinfo, maxFdinfoFile of it from one.
const (
	maxLines       = 200000
	maxPids        = 4096
	maxDescriptors = 65536
	maxFdinfoBytes = 16 << 20
	maxFdinfoFile  = 256 << 10
	// userHZ is the clock tick of /proc/<pid>/stat, 100 on x86 and arm64.
	userHZ = 100
)

// beforeRecheck runs before Find reads again something it read before.
var beforeRecheck = func(path string) {}

type device struct{ major, minor uint64 }

// Target is an open file whose locks are looked for, known by its
// superblock's device and inode number, as /proc/locks names a lock's file.
// The caller keeps the file open while Find runs, so its inode number
// cannot pass to another file meanwhile.
type Target struct {
	proc string
	dev  device
	ino  uint64
}

// OldKernelError is NewTarget's error on a kernel older than Linux 5.14,
// whose fdinfo names no inode. Release is the kernel's release from
// sys/kernel/osrelease, empty when that cannot be read.
type OldKernelError struct{ Release string }

func (e *OldKernelError) Error() string {
	return "hostproc: this kernel's fdinfo names no inode; naming lock holders needs Linux 5.14 or newer"
}

// MountID is the id of the mount f was opened through.
func MountID(proc string, f *os.File) (string, error) {
	mount, _, err := selfFdinfo(proc, f)
	return mount, err
}

func selfFdinfo(proc string, f *os.File) (string, uint64, error) {
	mount, ino, _, _, err := readFdinfo(filepath.Join(proc, "self", "fdinfo", strconv.FormatUint(uint64(f.Fd()), 10)), maxFdinfoFile)
	if err != nil {
		return "", 0, fmt.Errorf("hostproc: read this process's fdinfo: %w", err)
	}
	return mount, ino, nil
}

// NewTarget reads f's identity: its inode from this process's fdinfo, and
// its superblock's device from the mountinfo line of the mount f was
// opened through.
func NewTarget(proc string, f *os.File) (*Target, error) {
	mount, ino, err := selfFdinfo(proc, f)
	if err != nil {
		return nil, err
	}
	if ino == 0 {
		release, _ := os.ReadFile(filepath.Join(proc, "sys", "kernel", "osrelease"))
		return nil, &OldKernelError{Release: strings.TrimSpace(string(release))}
	}
	path := filepath.Join(proc, "self", "mountinfo")
	info, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("hostproc: %w", err)
	}
	defer func() { _ = info.Close() }()
	sc := bufio.NewScanner(info)
	for n := 0; n < maxLines && sc.Scan(); n++ {
		// 37 21 254:32 / /home rw,relatime - xfs /dev/vdc rw
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || fields[0] != mount {
			continue
		}
		var dev device
		if _, err := fmt.Sscanf(fields[2], "%d:%d", &dev.major, &dev.minor); err != nil {
			return nil, fmt.Errorf("hostproc: %s: device %q: %w", path, fields[2], err)
		}
		return &Target{proc: proc, dev: dev, ino: ino}, nil
	}
	return nil, errors.Join(sc.Err(), fmt.Errorf("hostproc: mount %s is not in the first %d lines of %s", mount, maxLines, path))
}

// Find names the holders of the target's locks from /proc/locks, read once
// more when it shows none. A classic fcntl lock names its owner's pid, and
// a flock the pid that took it, which may have exited or been reused; a pid
// is placed by its cgroup, and must name one live process, in one cgroup,
// that started before the table was read, before and after, whose own
// fdinfo shows the lock. An OFD lock names no pid: it is named only for a
// VM whose monitor's descriptors show it, while the table has at least as
// many locks of its kind, mode and range as monitors show, and exactly as
// many read again after the monitors. A lock no holder is found for is in Unknown, never
// dropped.
func (t *Target) Find(ctx context.Context, candidates []Candidate) (Holders, error) {
	s := &scan{t: t, ctx: ctx, candidates: candidates, budgets: make([]budget, len(candidates)), places: map[int]place{}}
	var rows []lockLine
	for read := 0; read < 2 && len(rows) == 0; read++ {
		if read > 0 {
			beforeRecheck(filepath.Join(t.proc, "locks"))
		}
		// /proc/uptime is the boot clock stat's start times count on, in
		// hundredths of a second: userHZ ticks.
		uptime, err := os.ReadFile(filepath.Join(t.proc, "uptime"))
		var seconds, hundredths uint64
		if err == nil {
			_, err = fmt.Sscanf(string(uptime), "%d.%d", &seconds, &hundredths)
		}
		if err != nil {
			return Holders{}, fmt.Errorf("hostproc: read the boot clock: %w", err)
		}
		s.since = seconds*userHZ + hundredths
		if rows, err = t.lockLines(ctx); err != nil {
			return Holders{}, err
		}
	}
	h := Holders{Held: map[int][]Lock{}}
	s.byPid(&h, rows)
	s.byMonitor(&h, rows)
	return h, ctx.Err()
}

type scan struct {
	t          *Target
	ctx        context.Context
	candidates []Candidate
	budgets    []budget
	since      uint64 // boot clock ticks before the table was read
	places     map[int]place
}

type budget struct {
	fds   int
	bytes int64
}

// place is a pid's candidate, -1 for none, and the target's lock lines its
// fdinfo shows.
type place struct {
	at    int
	lines []lockLine
}

// byPid names the holders of classic and flock rows. Two identical rows of
// one pid cannot be told apart by its fdinfo, so neither is named.
func (s *scan) byPid(h *Holders, rows []lockLine) {
	same := map[lockLine]int{}
	for _, r := range rows {
		same[r]++
	}
	for _, r := range rows {
		if r.ofd {
			continue
		}
		if p := s.place(r.pid); p.at >= 0 && same[r] == 1 && slices.Contains(p.lines, r) {
			h.Held[p.at] = append(h.Held[p.at], r.Lock)
		} else {
			h.Unknown = append(h.Unknown, r.Lock)
		}
	}
}

// byMonitor names the VMs whose monitors show the OFD rows, each monitor
// once per kind, mode and range, however many descriptors show it. A
// monitor's lock may be newer than the row it matches, so the table is
// read again after the monitors: a shape is named only when the first read
// has at least as many rows of it as monitors show it, and the second
// exactly as many.
func (s *scan) byMonitor(h *Holders, rows []lockLine) {
	count := countOFD(rows)
	claimants := map[Lock][]int{}
	for i, c := range s.candidates {
		if len(count) == 0 || c.Monitor == nil || s.ctx.Err() != nil {
			continue
		}
		pid, err := c.Monitor()
		if err != nil {
			continue
		}
		p := s.place(pid)
		if p.at != i {
			continue
		}
		shown := map[Lock]bool{}
		for _, l := range p.lines {
			if l.ofd && !shown[l.Lock] && count[l.Lock] > 0 {
				shown[l.Lock] = true
				claimants[l.Lock] = append(claimants[l.Lock], i)
			}
		}
	}
	var again map[Lock]int
	if len(claimants) > 0 {
		beforeRecheck(filepath.Join(s.t.proc, "locks"))
		if after, err := s.t.lockLines(s.ctx); err == nil {
			again = countOFD(after)
		}
	}
	named := map[Lock]int{}
	for _, r := range rows {
		c := claimants[r.Lock]
		if r.ofd && named[r.Lock] == 0 && again != nil && len(c) > 0 && len(c) <= count[r.Lock] && again[r.Lock] == len(c) {
			for _, i := range c {
				h.Held[i] = append(h.Held[i], r.Lock)
			}
			named[r.Lock] = len(c)
		}
	}
	for _, r := range rows {
		switch {
		case !r.ofd:
		case named[r.Lock] > 0:
			named[r.Lock]--
		default:
			h.Unknown = append(h.Unknown, r.Lock)
		}
	}
}

func countOFD(rows []lockLine) map[Lock]int {
	count := map[Lock]int{}
	for _, r := range rows {
		if r.ofd {
			count[r.Lock]++
		}
	}
	return count
}

// place places pid once per lookup, at most maxPids of them, by its cgroup
// and reads the target's lock lines from its fdinfo. at stays -1 unless the
// pid named one live process, in one cgroup, that started before the table
// was read, before and after: a process that started later cannot own a
// lock the table showed, and one that exited holds no classic lock.
func (s *scan) place(pid int) place {
	if p, seen := s.places[pid]; seen {
		return p
	}
	out := place{at: -1}
	if len(s.places) >= maxPids || s.ctx.Err() != nil {
		return out
	}
	defer func() { s.places[pid] = out }()
	dir := filepath.Join(s.t.proc, strconv.Itoa(pid))
	process := func() (uint64, string, bool) {
		start, alive, err := startTime(dir)
		if err != nil || !alive || start >= s.since {
			return 0, "", false
		}
		cgroup, err := Cgroup(s.t.proc, pid)
		return start, cgroup, err == nil && !strings.Contains("/"+cgroup+"/", "/../")
	}
	start, cgroup, ok := process()
	if !ok {
		return out
	}
	i, ok := under(cgroup, s.candidates)
	if !ok {
		return out
	}
	lines := s.t.fdLocks(s.ctx, &s.budgets[i], dir)
	beforeRecheck(dir)
	if again, cgroupAgain, ok := process(); ok && again == start && cgroupAgain == cgroup {
		out = place{at: i, lines: lines}
	}
	return out
}

// under is the candidate whose cgroup is cgroup or above it, the deepest.
func under(cgroup string, candidates []Candidate) (int, bool) {
	best := -1
	for i, c := range candidates {
		if within(cgroup, c.Cgroup) && (best < 0 || len(c.Cgroup) > len(candidates[best].Cgroup)) {
			best = i
		}
	}
	return best, best >= 0
}

func within(cgroup, root string) bool {
	root = strings.TrimSuffix(root, "/")
	return root != "" && (cgroup == root || strings.HasPrefix(cgroup, root+"/"))
}

// startTime is the 22nd field of a process's stat, read after the last ")",
// which closes a command name any process can set, and whether the process
// is neither a zombie nor dead.
func startTime(dir string) (uint64, bool, error) {
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return 0, false, err
	}
	end := bytes.LastIndexByte(stat, ')')
	fields := strings.Fields(string(stat[end+1:]))
	if end < 0 || len(fields) < 20 {
		return 0, false, fmt.Errorf("%s: no start time", filepath.Join(dir, "stat"))
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	return start, fields[0] != "Z" && fields[0] != "X", err
}

// fdLocks reads the target's lock lines from the fdinfo of a process's
// descriptors, within b. A descriptor that names no path, such as a socket
// or an inotify instance, whose fdinfo may run to a line per watch, is
// skipped unread, and so is one it cannot read. At a limit, the context's
// end or a listing error it returns what it found.
func (t *Target) fdLocks(ctx context.Context, b *budget, dir string) []lockLine {
	fds, err := os.Open(filepath.Join(dir, "fd"))
	if err != nil {
		return nil
	}
	defer func() { _ = fds.Close() }()
	var out []lockLine
	for {
		names, listErr := fds.Readdirnames(256)
		for _, name := range names {
			if ctx.Err() != nil || b.fds >= maxDescriptors || b.bytes >= maxFdinfoBytes {
				return out
			}
			b.fds++
			if link, err := os.Readlink(filepath.Join(dir, "fd", name)); err != nil || !strings.HasPrefix(link, "/") {
				continue
			}
			_, _, locks, n, _ := readFdinfo(filepath.Join(dir, "fdinfo", name), min(maxFdinfoFile, maxFdinfoBytes-b.bytes))
			b.bytes += n
			for _, l := range locks {
				if t.is(l) {
					out = append(out, l)
				}
			}
		}
		if listErr != nil {
			return out
		}
	}
}

type lockLine struct {
	Lock
	pid   int
	flock bool
	ofd   bool
	dev   device
	ino   uint64
}

func (t *Target) is(l lockLine) bool { return l.dev == t.dev && l.ino == t.ino }

// lockLines reads the target's locks from /proc/locks, in reads as large
// as the kernel gives, since it walks its list again for each:
//
//	1: POSIX  ADVISORY  WRITE 9553 fe:20:578521 0 9
//	2: FLOCK  ADVISORY  READ 9556 fe:20:578521 0 EOF
//	3: OFDLCK ADVISORY  WRITE -1 fe:20:578521 100 199
//
// A waiter, after "->", holds nothing; leases and delegations block no
// lock.
func (t *Target) lockLines(ctx context.Context) ([]lockLine, error) {
	f, err := os.Open(filepath.Join(t.proc, "locks"))
	if err != nil {
		return nil, fmt.Errorf("hostproc: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []lockLine
	rows, top := map[int]int{}, 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for n := 0; sc.Scan(); n++ {
		if n >= maxLines {
			return nil, fmt.Errorf("hostproc: /proc/locks has over %d locks; pid %d holds %d of the first %d", maxLines, top, rows[top], maxLines)
		}
		if n%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		l, ok := parseLock(sc.Text())
		if ok && l.pid > 0 {
			if rows[l.pid]++; rows[l.pid] > rows[top] {
				top = l.pid
			}
		}
		if ok && t.is(l) {
			out = append(out, l)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("hostproc: read /proc/locks: %w", err)
	}
	return out, nil
}

func parseLock(line string) (lockLine, bool) {
	f := strings.Fields(line)
	if len(f) != 8 {
		return lockLine{}, false
	}
	var l lockLine
	switch f[1] {
	case "POSIX":
		l.Kind = "fcntl"
	case "OFDLCK":
		l.Kind, l.ofd = "fcntl", true
	case "FLOCK":
		l.Kind, l.flock = "flock", true
	default:
		return lockLine{}, false
	}
	l.Write = f[3] == "WRITE"
	l.End = -1
	end := f[7]
	if end == "EOF" {
		end = "-1"
	}
	_, err := fmt.Sscanf(f[4]+" "+f[5]+" "+f[6]+" "+end, "%d %x:%x:%d %d %d", &l.pid, &l.dev.major, &l.dev.minor, &l.ino, &l.Start, &l.End)
	return l, err == nil && l.ofd == (l.pid == -1)
}

// readFdinfo reads a descriptor's header and the lock lines that directly
// follow it, from complete lines within limit. A driver's own lines come
// after those, and some print text a process chose, so nothing after the
// first other line is read.
func readFdinfo(path string, limit int64) (mount string, ino uint64, locks []lockLine, n int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, nil, 0, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	n = int64(len(data))
	if err != nil {
		return "", 0, nil, n, err
	}
	lines := strings.Split(string(data[:bytes.LastIndexByte(data, '\n')+1]), "\n")
	var pos, flags string
	if len(lines) < 4 {
		return "", 0, nil, n, fmt.Errorf("%s: no header", path)
	}
	if _, err = fmt.Sscanf(strings.Join(lines[:3], "\n"), "pos:\t%s\nflags:\t%s\nmnt_id:\t%s", &pos, &flags, &mount); err != nil {
		return "", 0, nil, n, fmt.Errorf("%s: header: %w", path, err)
	}
	lines = lines[3:]
	// Linux 5.14 added the ino line.
	if value, ok := strings.CutPrefix(lines[0], "ino:\t"); ok {
		if ino, err = strconv.ParseUint(value, 10, 64); err != nil {
			return "", 0, nil, n, fmt.Errorf("%s: ino: %w", path, err)
		}
		lines = lines[1:]
	}
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, "lock:\t")
		if !ok {
			break
		}
		if l, ok := parseLock(value); ok {
			locks = append(locks, l)
		}
	}
	return mount, ino, locks, n, nil
}
