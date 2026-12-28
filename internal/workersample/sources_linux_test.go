package workersample

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const procMeminfo = "MemTotal:       16777216 kB\nMemFree:         1048576 kB\nMemAvailable:    8388608 kB\nSwapTotal:             0 kB\nSwapFree:              0 kB\n"

func TestMachineReadsTheKernelsFigures(t *testing.T) {
	proc, data := t.TempDir(), t.TempDir()
	writeFiles(t, proc, map[string]string{
		// guest time, the ninth figure, is inside user time already.
		"stat":    "cpu  100 20 30 4000 500 6 7 8 90 0\ncpu0 1 1 1 1 1 1 1 1 0 0\ncpu1 1 1 1 1 1 1 1 1 0 0\nintr 5\n",
		"meminfo": procMeminfo,
	})
	m, err := Machine(proc, data)()
	if err != nil {
		t.Fatal(err)
	}
	if *m.CPUMillicores != 2000 || *m.CPUTime != (CPUTime{Idle: 4500, Total: 4671}) {
		t.Errorf("CPU = %d millicores, %+v, want 2000 and idle 4500 of 4671", *m.CPUMillicores, *m.CPUTime)
	}
	if *m.MemoryBytes != 16<<30 || *m.MemoryFreeBytes != 8<<30 {
		t.Errorf("memory = %d, %d free, want 16 GiB and 8 GiB", *m.MemoryBytes, *m.MemoryFreeBytes)
	}
	var st unix.Statfs_t
	if err = unix.Statfs(data, &st); err != nil {
		t.Fatal(err)
	}
	if want := st.Blocks * uint64(st.Frsize); *m.DiskBytes != want || want == 0 || *m.DiskFreeBytes > want {
		t.Errorf("disk = %d, %d free, want %d in all", *m.DiskBytes, *m.DiskFreeBytes, want)
	}
}

func TestMachineKeepsWhatItCouldRead(t *testing.T) {
	proc := t.TempDir()
	writeFiles(t, proc, map[string]string{"stat": "cpu  1 2 3\ncpu0 1 2 3\n", "meminfo": procMeminfo})
	m, err := Machine(proc, filepath.Join(proc, "missing"))()
	if err == nil || !strings.Contains(err.Error(), "cpu line") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("error = %v, want it to name the CPU and the disk", err)
	}
	if m.CPUMillicores != nil || m.CPUTime != nil || m.DiskBytes != nil || m.DiskFreeBytes != nil {
		t.Errorf("reading = %+v, want no CPU and no disk", m)
	}
	if m.MemoryBytes == nil || *m.MemoryBytes != 16<<30 {
		t.Errorf("memory = %v, want 16 GiB", m.MemoryBytes)
	}
}

func TestSliceOfReadsTheTeamsSlice(t *testing.T) {
	root := t.TempDir()
	dir, err := teamslice.Path(root, teamA)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"memory.current": "5000\n",
		"memory.stat":    "anon 10\ninactive_file 1000\n",
		"cpu.stat":       "usage_usec 123456\nuser_usec 1\n",
	})
	read := SliceOf(teamslice.NewAt(nil, root))
	got, err := read(teamA)
	if err != nil {
		t.Fatal(err)
	}
	if got != (SliceReading{CPUUsec: 123456, MemoryBytes: 4000}) {
		t.Errorf("slice = %+v, want 123456 usec and 4000 bytes", got)
	}
	if _, err := read(teamB); err == nil {
		t.Error("a team with no slice was read")
	}
}

func TestDiskOfAddsUpOneTeam(t *testing.T) {
	data := t.TempDir()
	for key, files := range map[string]map[string]string{
		"taaaaaaaaaaaa/s1": {"disk": strings.Repeat("x", 3000), "log": strings.Repeat("x", 500)},
		"taaaaaaaaaaaa/s2": {"disk": strings.Repeat("x", 70)},
		"tbbbbbbbbbbbb/s1": {"disk": strings.Repeat("x", 9)},
	} {
		writeFiles(t, filepath.Join(data, "teams", key), files)
	}
	read := DiskOf(data)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := read(ctx, teamA, &disk.FileSet{}); got != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled disk measurement = %d, %v", got, err)
	}
	for key, want := range map[teamkey.Key]uint64{teamA: 3570, teamB: 9, "tcccccccccccc": 0} {
		got, err := read(t.Context(), key, &disk.FileSet{})
		if err != nil || got != want {
			t.Errorf("disk of %s = %d, %v, want %d", key, got, err, want)
		}
	}
	if _, err := read(t.Context(), "../taaaaaaaaaaaa", &disk.FileSet{}); err == nil {
		t.Error("a key that is no team's was read")
	}

	deep := filepath.Join(data, "teams", teamB.String(), "s2") + strings.Repeat("/d", disk.SessionDepth+1)
	writeFiles(t, deep, nil)
	if got, err := read(t.Context(), teamB, &disk.FileSet{}); err == nil {
		t.Errorf("disk of a team with a tree too deep to count = %d, want an error", got)
	}
}
