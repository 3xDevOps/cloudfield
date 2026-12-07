package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproc"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

// MachineStatus is the machine as admission and the memory and disk guards
// measure it. A measurement that failed leaves its figures zero and its
// error says why.
type MachineStatus struct {
	MemoryTotalBytes     uint64
	MemoryAvailableBytes uint64
	// MemoryFloorBytes is the available memory admission keeps. Under it
	// the session VMs are frozen and saved to disk.
	MemoryFloorBytes uint64
	// StartMemoryBytes is what a launch needs above the floor.
	StartMemoryBytes uint64
	MemoryError      string
	// ServerStall is the percentage of the last 60 seconds in which the
	// server's own cgroup stalled on memory, nil when it has no cgroup of
	// its own that reports it. Launches are refused at ServerStallLimit.
	ServerStall      *float64
	ServerStallLimit float64
	// HostStall is the percentage of the last 10 seconds in which the whole
	// host stalled on memory, nil when the kernel does not report it. The
	// memory guard saves VMs once it has stayed at HostStallLimit.
	HostStall      *float64
	HostStallLimit float64
	StallError     string
	Filesystems    []MachineFilesystem
	// StartDiskBytes is what a launch needs above what a filesystem keeps.
	StartDiskBytes uint64
	DiskError      string
	// DiskUnchecked is set when a negative --min-free-disk turned the disk
	// check off: no launch is refused for disk, and Filesystems is empty.
	DiskUnchecked bool
}

// MachineFilesystem is a filesystem admission checks and the free space a
// launch leaves on it: the reserve, SaveBandBytes of it for saving VM
// memory, and BookedBytes, which the server's writes under way have
// booked.
type MachineFilesystem struct {
	Name          string
	TotalBytes    uint64
	FreeBytes     uint64
	ReserveBytes  uint64
	SaveBandBytes uint64
	BookedBytes   uint64
}

// serverMemoryPressure is the "some avg60" memory pressure of the cgroup of
// the server running as pid. It is nil on a host without cgroup v2 pressure
// accounting and for a server in the root cgroup, whose file would be
// host-wide.
func serverMemoryPressure(pid int) (*float64, error) {
	cgroup, err := hostproc.Cgroup(procRoot, pid)
	if err == nil && cgroup != "/" {
		var pressure *float64
		if pressure, err = sysstats.CgroupMemoryPressure(filepath.Join(cgroupRoot, cgroup)); err == nil {
			return pressure, nil
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return nil, err
}

// MeasureMachine measures the machine for the server running as serverPID
// with its data directory, --min-free-disk and the RAM disk.SaveBand takes,
// without asking that server: it answers while the server cannot.
func MeasureMachine(serverPID int, dataDir string, minFree int64, saveMemory uint64) MachineStatus {
	m := MachineStatus{StartMemoryBytes: startupMemoryBytes, ServerStallLimit: maxMemoryPressure, HostStallLimit: memoryStallLimit, StartDiskBytes: startupDiskBytes}
	total, available, err := sysstats.HostMemory(procRoot)
	m.setMemory(total, available, err)
	var stallErr error
	if serverPID != 0 {
		m.ServerStall, stallErr = serverMemoryPressure(serverPID)
	}
	host, hostErr := sysstats.HostMemoryStall(procRoot)
	m.HostStall = host
	if err = errors.Join(stallErr, hostErr); err != nil {
		m.StallError = err.Error()
	}
	m.DiskUnchecked = minFree < 0
	if !m.DiskUnchecked {
		data, diskErr := disk.Filesystem(dataDir)
		if diskErr != nil {
			m.DiskError = diskErr.Error()
		} else {
			m.setFilesystems([]runtime.FilesystemCapacity{{Name: disk.DataFilesystem, TotalBytes: data.TotalBytes, FreeBytes: data.FreeBytes}},
				func(_ string, total uint64) disk.Lines { return disk.LinesFor(total, minFree, saveMemory) })
		}
	}
	return m
}

func (m *MachineStatus) setMemory(total, available uint64, err error) {
	if err != nil {
		m.MemoryError, m.MemoryTotalBytes, m.MemoryAvailableBytes, m.MemoryFloorBytes = err.Error(), 0, 0, 0
		return
	}
	m.MemoryTotalBytes, m.MemoryAvailableBytes, m.MemoryFloorBytes = total, available, memoryFloor(total)
}

func (m *MachineStatus) setFilesystems(filesystems []runtime.FilesystemCapacity, lines func(name string, total uint64) disk.Lines) {
	m.Filesystems = nil
	for _, f := range filesystems {
		l := lines(f.Name, f.TotalBytes)
		m.Filesystems = append(m.Filesystems, MachineFilesystem{Name: f.Name, TotalBytes: f.TotalBytes, FreeBytes: f.FreeBytes, ReserveBytes: l.Growth, SaveBandBytes: l.Growth - l.Reserve})
	}
}

// Machine is MeasureMachine by the running server, with the filesystems of
// its runtime and the memory its admission reads.
func (s *Scheduler) Machine(ctx context.Context) MachineStatus {
	m := MeasureMachine(os.Getpid(), "", -1, 0)
	total, available, err := s.hostMemoryTotal()
	m.MemoryError = ""
	m.setMemory(total, available, err)
	m.DiskUnchecked = s.cfg.MinFreeBytes < 0
	probeCtx, cancel := context.WithTimeout(ctx, capacityProbeTimeout)
	defer cancel()
	// Admission asks the runtime with the disk check off too, and refuses
	// every launch while it cannot answer.
	filesystems, err := s.measureCapacity(probeCtx)
	switch {
	case err != nil:
		m.DiskError = err.Error()
	case !m.DiskUnchecked:
		m.setFilesystems(filesystems, s.cfg.Ledger.Lines)
		for i := range m.Filesystems {
			m.Filesystems[i].BookedBytes = s.cfg.Ledger.BookedOn(m.Filesystems[i].Name)
		}
	}
	return m
}

// VMs counts the session VMs by what they hold of the host.
func (s *Scheduler) VMs() domain.VMCounts {
	frozen := map[runtime.ID]bool{}
	if vms, ok := s.cfg.Runtime.(runtime.FreezeRuntime); ok {
		for _, id := range vms.Frozen() {
			frozen[id] = true
		}
	}
	var c domain.VMCounts
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.runs {
		// A spare is in no count a member reads.
		if _, vm := s.saver(e.containerID); !vm || e.spare != nil {
			continue
		}
		switch {
		case e.retained:
			// A closed session's VM counts while it can still hold memory:
			// running until the guard stops it. One whose removal is owed
			// may be gone already.
			if !e.destroyPending && e.asleepSince.IsZero() {
				c.Closed++
			}
		case e.asleepSince.IsZero() && frozen[e.containerID]:
			c.Frozen++
		case e.asleepSince.IsZero():
			c.Awake++
		case e.asleepRunning:
			c.Paused++
		case e.asleepSaved:
			c.Saved++
		default:
			c.Stopped++
		}
	}
	return c
}
