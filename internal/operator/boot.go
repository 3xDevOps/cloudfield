package operator

import (
	"cmp"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// BootCeilings apply to a session VM, independently of aggregate team limits.
type BootCeilings struct {
	VCPUs       int
	MemoryBytes int64
}

func (p *Policy) SessionBoot() BootCeilings {
	cpus, memory := p.Boot()
	return BootCeilings{VCPUs: cpus, MemoryBytes: memory}
}

// Clamp preserves zero fields on a launch that follows the server defaults.
func (b BootCeilings) Clamp(l domain.RunLimits) domain.RunLimits {
	if b.VCPUs > 0 {
		l.CPUs = min(l.CPUs, float64(b.VCPUs))
	}
	if b.MemoryBytes > 0 {
		l.MemoryBytes = min(l.MemoryBytes, b.MemoryBytes)
	}
	return l
}

func (b BootCeilings) Resolve(defaults, saved, launch domain.RunLimits) domain.RunLimits {
	return b.Clamp(domain.RunLimits{
		CPUs:        cmp.Or(launch.CPUs, saved.CPUs, float64(b.VCPUs), defaults.CPUs),
		MemoryBytes: cmp.Or(launch.MemoryBytes, saved.MemoryBytes, b.MemoryBytes, defaults.MemoryBytes),
		Pids:        cmp.Or(launch.Pids, saved.Pids, defaults.Pids),
	})
}
