package workersample

import (
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

// Machine reads the machine for Sources.Machine: its CPUs and their idle
// time from procRoot's stat, memory from its meminfo, and the file system
// that holds dataDir. Each is the kernel's own figure, read apart from any
// team's.
func Machine(procRoot, dataDir string) func() (MachineReading, error) {
	return func() (MachineReading, error) {
		var m MachineReading
		cpus, cpuTime, cpuErr := readCPU(filepath.Join(procRoot, "stat"))
		if cpuErr == nil {
			millicores := cpus * 1000
			m.CPUMillicores, m.CPUTime = &millicores, &cpuTime
		}
		total, available, memErr := sysstats.HostMemory(procRoot)
		if memErr == nil {
			m.MemoryBytes, m.MemoryFreeBytes = &total, &available
		}
		diskErr := m.readDisk(dataDir)
		return m, errors.Join(cpuErr, memErr, diskErr)
	}
}

func (m *MachineReading) readDisk(dataDir string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dataDir, &st); err != nil {
		return fmt.Errorf("statfs %s: %w", dataDir, err)
	}
	unit := uint64(st.Frsize)
	if st.Frsize <= 0 {
		unit = uint64(st.Bsize)
	}
	totalHi, total := bits.Mul64(st.Blocks, unit)
	freeHi, free := bits.Mul64(st.Bavail, unit)
	if unit == 0 || totalHi != 0 || freeHi != 0 {
		return fmt.Errorf("statfs %s: %d blocks of %d bytes", dataDir, st.Blocks, unit)
	}
	m.DiskBytes, m.DiskFreeBytes = &total, &free
	// Bfree counts the blocks kept for privileged writes and Bavail does
	// not. Both are below Blocks, so the product fits.
	if st.Bfree >= st.Bavail {
		heldBack := (st.Bfree - st.Bavail) * unit
		m.DiskHeldBackBytes = &heldBack
	}
	return nil
}

// readCPU counts the CPUs in a /proc/stat and reads its first line: user,
// nice, system, idle, iowait, irq, softirq and steal, where idle and
// iowait are the time no task ran.
func readCPU(path string) (cpus uint64, t CPUTime, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, t, err
	}
	found := false
	for line := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] != "cpu" {
			cpus++
			continue
		}
		if len(f) < 9 {
			return 0, t, fmt.Errorf("parse %s: the cpu line has %d fields, want at least 9", path, len(f))
		}
		for i, field := range f[1:9] {
			v, parseErr := strconv.ParseUint(field, 10, 64)
			if parseErr != nil {
				return 0, t, fmt.Errorf("parse %s: %w", path, parseErr)
			}
			t.Total += v
			if i == 3 || i == 4 {
				t.Idle += v
			}
		}
		found = true
	}
	if !found || cpus == 0 {
		return 0, t, fmt.Errorf("parse %s: no cpu lines", path)
	}
	return cpus, t, nil
}
