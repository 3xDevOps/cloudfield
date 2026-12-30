package workersample

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// storeFile writes a file of size bytes at path and has the disk hold it,
// so the blocks it reads as holding no longer change.
func storeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	chunk := []byte(strings.Repeat("x", 1<<20))
	for left := size; left > 0 && err == nil; left -= len(chunk) {
		_, err = f.Write(chunk[:min(left, len(chunk))])
	}
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// blocksOf adds up the blocks of each of paths.
func blocksOf(t *testing.T, paths ...string) uint64 {
	t.Helper()
	var total uint64
	for _, path := range paths {
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			t.Fatal(err)
		}
		total += uint64(st.Blocks) * 512
	}
	return total
}

func TestObserveCarriesAMeasuredReserve(t *testing.T) {
	w := twoTeams()
	w.machine.DiskHeldBackBytes = u64(5 << 30)
	s := w.sampler(t)
	reading := ReserveReading{CPUUsec: u64(10), MemoryBytes: u64(2 << 30), DiskBytes: u64(20 << 30)}
	var readErr error
	var asked []teamkey.Key
	s.src.Reserve = func(_ context.Context, teams []teamkey.Key, _ *disk.FileSet) (ReserveReading, error) {
		asked = teams
		return reading, readErr
	}

	first, gaps := observe(t, s)
	if !slices.Equal(asked, []teamkey.Key{teamA, teamB}) {
		t.Errorf("the reserve was read outside %q, want the sample's two teams", asked)
	}
	if r := first.Reserve; r.CPUMillicores != nil || r.MemoryBytes == nil || *r.MemoryBytes != 2<<30 ||
		r.DiskBytes == nil || *r.DiskBytes != 25<<30 {
		t.Errorf("first reserve = %s, want no CPU yet, 2 GiB and 20 GiB with the 5 GiB held back", encode(t, first))
	}
	if len(gaps) != 0 {
		t.Errorf("gaps = %+v, want none", gaps)
	}

	var full Sample
	for range int(Window / Interval) {
		w.step(Interval)
		reading.CPUUsec = u64(*reading.CPUUsec + 625_000)
		full, _ = observe(t, s)
	}
	if cpu := full.Reserve.CPUMillicores; cpu == nil || *cpu != 125 {
		t.Errorf("reserve after a window = %s, want 125 millicores", encode(t, full))
	}

	reading.DiskBytes, readErr = nil, errors.New("lstat /var/lib/secret-path: permission denied")
	w.step(Interval)
	partial, gaps := observe(t, s)
	if r := partial.Reserve; r.DiskBytes != nil || r.MemoryBytes == nil {
		t.Errorf("reserve with no disk reading = %s, want memory and no disk", encode(t, partial))
	}
	if len(gaps) != 1 || gaps[0] != (Gap{Source: SourceReserve, Err: readErr}) {
		t.Errorf("gaps = %+v, want the reserve with its error", gaps)
	}
	if strings.Contains(encode(t, partial), "secret") {
		t.Errorf("the sample carries the error: %s", encode(t, partial))
	}

	reading.DiskBytes, readErr = u64(20<<30), nil
	w.machine.DiskHeldBackBytes = nil
	w.step(Interval)
	if unheld, _ := observe(t, s); unheld.Reserve.DiskBytes != nil {
		t.Errorf("reserve with no reading of the room held back = %s, want no disk", encode(t, unheld))
	}
}

func TestMachineReadsTheRoomHeldBack(t *testing.T) {
	data := t.TempDir()
	m, err := Machine("/proc", data)()
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Statfs_t
	if err = unix.Statfs(data, &st); err != nil {
		t.Fatal(err)
	}
	if m.DiskHeldBackBytes == nil || *m.DiskFreeBytes+*m.DiskHeldBackBytes > *m.DiskBytes ||
		*m.DiskHeldBackBytes%uint64(st.Frsize) != 0 {
		t.Errorf("reading = %+v, want the room held back in whole blocks and beside the free room", m)
	}
}

func TestReserveOfReadsEveryCgroupOutsideTheTeams(t *testing.T) {
	root := t.TempDir()
	cgroup := func(usec, current, active, inactive string) map[string]string {
		return map[string]string{
			"cpu.stat":       "usage_usec " + usec + "\nuser_usec 1\n",
			"memory.current": current + "\n",
			"memory.stat":    "anon 10\ninactive_file " + inactive + "\nactive_file " + active + "\n",
		}
	}
	writeFiles(t, root, map[string]string{"cgroup.procs": "1\n"})
	writeFiles(t, filepath.Join(root, "system.slice"), cgroup("1000", "9000", "2000", "3000"))
	writeFiles(t, filepath.Join(root, "init.scope"), cgroup("200", "500", "0", "0"))
	writeFiles(t, filepath.Join(root, "cloudfield.slice", teamslice.System), cgroup("30", "100", "0", "0"))
	for key, files := range map[teamkey.Key]map[string]string{
		teamA: cgroup("7777", "70000", "0", "0"),
		teamB: cgroup("4", "40", "0", "0"),
	} {
		dir, err := teamslice.Path(root, key)
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, files)
	}

	// The disk is not read: this folder's file system is the machine's.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	data := t.TempDir()
	r, err := ReserveOf(root, data, data)(ctx, []teamkey.Key{teamA}, &disk.FileSet{})
	if !errors.Is(err, context.Canceled) || r.DiskBytes != nil {
		t.Errorf("reading = %+v, %v, want no disk and the cancellation", r, err)
	}
	if r.CPUUsec == nil || *r.CPUUsec != 1234 || r.MemoryBytes == nil || *r.MemoryBytes != 4640 {
		t.Errorf("reading = %+v, want 1234 usec and 4640 bytes, team B's with them", r)
	}

	if err = os.Remove(filepath.Join(root, "init.scope", "memory.stat")); err != nil {
		t.Fatal(err)
	}
	r, err = ReserveOf(root, data, data)(ctx, []teamkey.Key{teamA}, &disk.FileSet{})
	if r.MemoryBytes != nil || r.CPUUsec == nil || err == nil || !strings.Contains(err.Error(), "memory.stat") {
		t.Errorf("reading = %+v, %v, want CPU, no memory and the file that is missing", r, err)
	}
}

func TestReserveDiskCountsEachFileOutsideATeamOnce(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "data")
	teams := filepath.Join(data, "teams")
	kernel, image := filepath.Join(root, "os", "kernel"), filepath.Join(data, "vm", "images", "base")
	kept := filepath.Join(teams, teamA.String(), "quarantine", "g1", "old")
	other := filepath.Join(teams, teamB.String(), "s1", "disk")
	storeFile(t, kernel, 8192)
	storeFile(t, image, 4096)
	storeFile(t, filepath.Join(teams, teamA.String(), "s1", "disk"), 10000)
	storeFile(t, kept, 4096)
	storeFile(t, other, 4096)
	if err = os.Link(kernel, filepath.Join(root, "os", "kernel-again")); err != nil {
		t.Fatal(err)
	}

	folder, err := teamslice.Dir(data, teamA)
	if err != nil {
		t.Fatal(err)
	}
	var files disk.FileSet
	got, err := blocksOutside(t.Context(), root, map[string]bool{folder: true}, &files)
	if err != nil {
		t.Fatal(err)
	}
	want := blocksOf(t, root, filepath.Dir(kernel), kernel, data, filepath.Dir(filepath.Dir(image)), filepath.Dir(image), image,
		teams, filepath.Dir(kept), kept, filepath.Dir(filepath.Dir(other)), filepath.Dir(other), other)
	if got != want {
		t.Errorf("blocks outside team A = %d, want %d", got, want)
	}
	if held, diskErr := DiskOf(data)(t.Context(), teamA, &files); diskErr != nil || held != 10000 {
		t.Errorf("team A's disk = %d, %v, want the 10000 bytes the walk left out", held, diskErr)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = blocksOutside(ctx, root, nil, &disk.FileSet{}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled walk = %v, want the cancellation", err)
	}
	at, rootErr := fileSystemRoot(data, unix.Statx)
	if rootErr != nil {
		t.Fatal(rootErr)
	}
	defer func() { _ = at.Close() }()
	if !strings.HasPrefix(root, at.Name()) {
		t.Errorf("file system root of %s = %s, %v, want a folder above it", data, at.Name(), rootErr)
	}
}

func TestReserveCPUTracksTeamSetAndReadTime(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	start := w.now
	s.src.Reserve = func(_ context.Context, teams []teamkey.Key, _ *disk.FileSet) (ReserveReading, error) {
		at := w.now
		cpu := uint64(at.Sub(start).Microseconds())
		if !slices.Contains(teams, teamB) {
			cpu += 600_000_000
		}
		if at.Sub(start) == Window {
			w.now = w.now.Add(4 * time.Second)
		}
		return ReserveReading{CPUUsec: &cpu, CPUReadAt: at}, nil
	}
	observe(t, s)
	if full := watch(t, w, s, Window); full.Reserve.CPUMillicores == nil || *full.Reserve.CPUMillicores != 1000 {
		t.Fatalf("one core with a slow final disk walk = %s", encode(t, full))
	}
	w.assigned = []teamkey.Key{teamA}
	if next := watch(t, w, s, Interval); next.Reserve.CPUMillicores != nil || next.Teams[0].Slice.CPUMillicores == nil {
		t.Fatalf("after withdrawal = %s, want only reserve CPU reset", encode(t, next))
	}
	if full := watch(t, w, s, Window); full.Reserve.CPUMillicores == nil || *full.Reserve.CPUMillicores != 1000 {
		t.Fatalf("after another window = %s", encode(t, full))
	}
	w.assigned = nil
	if empty := watch(t, w, s, Interval); empty.Reserve.CPUMillicores != nil {
		t.Fatalf("after all teams left = %s", encode(t, empty))
	}
}

func TestObserveCountsSharedImagesOnce(t *testing.T) {
	data := t.TempDir()
	teams := filepath.Join(data, "teams")
	store := filepath.Join(data, "vm")
	image := filepath.Join(store, "images", "base")
	storeFile(t, image, 8192)
	folders := map[string]bool{}
	for _, key := range []teamkey.Key{teamA, teamB} {
		dir := filepath.Join(teams, key.String())
		folders[dir] = true
		vm := filepath.Join(dir, "vm", "run")
		storeFile(t, filepath.Join(vm, "data.img"), 4096)
		if err := os.Link(image, filepath.Join(vm, "root.img.id.base")); err != nil {
			t.Fatal(err)
		}
	}
	a := filepath.Join(teams, teamA.String(), "shared")
	storeFile(t, a, 4096)
	if err := os.Link(a, filepath.Join(teams, teamB.String(), "shared")); err != nil {
		t.Fatal(err)
	}
	w := twoTeams()
	w.machine.DiskHeldBackBytes = u64(0)
	s := w.sampler(t)
	s.src.Disk = DiskOf(data)
	s.src.Reserve = func(ctx context.Context, _ []teamkey.Key, files *disk.FileSet) (ReserveReading, error) {
		n, err := blocksOutside(ctx, data, folders, files)
		return ReserveReading{DiskBytes: &n}, err
	}
	want := blocksOf(t, data, teams, store, filepath.Dir(image), image)
	free := *w.machine.DiskFreeBytes
	reserveWalk, teamWalk := s.src.Reserve, s.src.Disk
	interrupted := errors.New("interrupted")
	checkComplete := func() {
		sample, _ := observe(t, s)
		reserve := sample.Reserve.DiskBytes
		first, second := sample.Teams[0].Slice.DiskBytes, sample.Teams[1].Slice.DiskBytes
		if sample.Free.DiskBytes == nil || *sample.Free.DiskBytes != free ||
			reserve == nil || *reserve != want || first == nil || *first != 8192 || second == nil || *second != 4096 {
			t.Fatalf("want reserve %d and teams 8192, 4096, got %s", want, encode(t, sample))
		}
		w.step(Interval)
	}
	checkComplete()
	s.src.Reserve = func(ctx context.Context, _ []teamkey.Key, files *disk.FileSet) (ReserveReading, error) {
		// Stop after the image store has claimed the shared image.
		if _, err := blocksOutside(ctx, store, nil, files); err != nil {
			t.Fatal(err)
		}
		return ReserveReading{}, interrupted
	}
	partial, _ := observe(t, s)
	first, second := partial.Teams[0].Slice.DiskBytes, partial.Teams[1].Slice.DiskBytes
	if partial.Free.DiskBytes == nil || *partial.Free.DiskBytes != free ||
		partial.Reserve.DiskBytes != nil || first == nil || *first != 16384 || second == nil || *second != 4096 {
		t.Fatalf("team totals without reserve = %s", encode(t, partial))
	}
	w.step(Interval)
	s.src.Reserve = reserveWalk
	w.machine.DiskFreeBytes = nil
	s.src.Disk = func(ctx context.Context, key teamkey.Key, files *disk.FileSet) (uint64, error) {
		if key != teamA {
			return teamWalk(ctx, key, files)
		}
		// Claim the shared file but leave the VM directory unread.
		sizes, incomplete, err := files.MeasureStoredTree(ctx, teams, key.String(), "vm")
		if err != nil || incomplete || sizes["shared"] != 4096 || sizes["vm"] != 0 {
			t.Fatalf("partial walk = %v, incomplete %v, %v", sizes, incomplete, err)
		}
		return uint64(sizes["shared"]), interrupted
	}
	partial, gaps := observe(t, s)
	if partial.Free.DiskBytes != nil || partial.Reserve.DiskBytes == nil || *partial.Reserve.DiskBytes != want ||
		partial.Teams[0].Slice.DiskBytes != nil || partial.Teams[1].Slice.DiskBytes != nil ||
		partial.Teams[1].Slice.MemoryBytes == nil ||
		!slices.Contains(gaps, Gap{Source: SourceSliceDisk, Team: teamA, Err: interrupted}) ||
		!slices.ContainsFunc(gaps, func(g Gap) bool { return g.Source == SourceSliceDisk && g.Team == teamB && g.Err != nil }) {
		t.Fatalf("team totals after interruption = %s, gaps %v", encode(t, partial), gaps)
	}
	w.step(Interval)
	s.src.Disk = teamWalk
	w.machine.DiskFreeBytes = u64(free)
	checkComplete()
	sizes, incomplete, err := teamslice.Account(data, teamB)
	if err != nil || incomplete || sizes["vm"] != 12288 || sizes["shared"] != 4096 {
		t.Fatalf("independent team accounting = %v, partial %v, %v", sizes, incomplete, err)
	}
}

func TestReserveOwnsFirstImagePin(t *testing.T) {
	data := t.TempDir()
	image := filepath.Join(data, "vm", "images", "bases", "id", "disk.raw")
	storeFile(t, image, 8192)
	team := filepath.Join(data, "teams", teamA.String())
	vm := filepath.Join(team, "vm", "run")
	storeFile(t, filepath.Join(vm, "data.img"), 4096)
	var files disk.FileSet
	if _, err := blocksOutside(t.Context(), data, map[string]bool{team: true}, &files); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(image, filepath.Join(vm, "root.img.id.base")); err != nil {
		t.Fatal(err)
	}
	if got, err := DiskOf(data)(t.Context(), teamA, &files); err != nil || got != 4096 {
		t.Fatalf("team disk after first pin = %d, %v, want only its own 4096 bytes", got, err)
	}
}

type cancelDuringListing struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelDuringListing) Err() error {
	c.checks++
	if c.checks == 10 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestReserveCancelsInsideOneDirectory(t *testing.T) {
	root := t.TempDir()
	for i := range 1100 {
		if err := os.WriteFile(filepath.Join(root, strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	walk := &cancelDuringListing{Context: ctx, cancel: cancel}
	if _, err := blocksOutside(walk, root, nil, &disk.FileSet{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("single directory walk = %v, want cancellation", err)
	}
}

func TestReserveUsesStoreFilesystem(t *testing.T) {
	data := t.TempDir()
	store := filepath.Join(data, "vm")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// A missing store fails before the walk, even with a readable data directory.
	_, err := reserveDisk(ctx, data, store, []teamkey.Key{teamA}, &disk.FileSet{})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), store) {
		t.Fatalf("missing store = %v", err)
	}
}

func blocksOutside(ctx context.Context, root string, folders map[string]bool, files *disk.FileSet) (uint64, error) {
	f, err := os.Open(root)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	return mountOpen(unix.Openat2).blocksOutside(ctx, f, folders, files)
}
