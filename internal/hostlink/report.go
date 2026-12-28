package hostlink

import (
	"os"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

const kvmDevice = "/dev/kvm"

// measure is this machine as a server measures itself before it starts a
// session, keeping saveMemory's band of the disk free for saving VMs.
func measure(dataDir string, minFreeDisk int64, saveMemory uint64) *hostpb.MachineReport {
	m := scheduler.MeasureMachine(0, dataDir, minFreeDisk, saveMemory)
	r := &hostpb.MachineReport{
		MemTotalBytes:     m.MemoryTotalBytes,
		MemAvailableBytes: m.MemoryAvailableBytes,
		MemFloorBytes:     m.MemoryFloorBytes,
		CpuCount:          int32(goruntime.NumCPU()),
		Load1:             load1(),
	}
	if m.HostStall != nil {
		r.StallAvg60, r.StallMeasured = *m.HostStall, true
	}
	if len(m.Filesystems) > 0 {
		f := m.Filesystems[0]
		r.DiskTotalBytes, r.DiskFreeBytes, r.DiskFloorBytes = f.TotalBytes, f.FreeBytes, f.ReserveBytes
	}
	if err := serversetup.CheckKVM(kvmDevice); err != nil {
		r.VmHostError = err.Error()
	} else {
		r.Kvm = true
	}
	return r
}

func load1() float64 {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return v
}
