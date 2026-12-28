package operator

import (
	"cmp"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// BootCeilings resolves defaults and caps from the same operator snapshot.
type BootCeilings struct {
	VCPUs       int
	MemoryBytes int64
	limit       Limits
}

func (p *Policy) SessionBoot(vm bool) BootCeilings {
	current := p.Status()
	settings := current.Settings
	b := BootCeilings{limit: current.Limits}
	if vm {
		b.VCPUs, b.MemoryBytes = settings.BootVCPUs, settings.BootMemoryBytes
	} else {
		// Containers inherit the server defaults but still respect the caps.
		b.limit.VCPUs = ceiling(settings.BootVCPUs, b.limit.VCPUs)
		b.limit.MemoryBytes = ceiling(settings.BootMemoryBytes, b.limit.MemoryBytes)
	}
	return b
}

// Clamp preserves zero fields on a launch that follows the server defaults.
func (b BootCeilings) Clamp(l domain.RunLimits) domain.RunLimits {
	if cpu := ceiling(b.VCPUs, b.limit.VCPUs); cpu > 0 {
		l.CPUs = min(l.CPUs, float64(cpu))
	}
	if memory := ceiling(b.MemoryBytes, b.limit.MemoryBytes); memory > 0 {
		l.MemoryBytes = min(l.MemoryBytes, memory)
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
