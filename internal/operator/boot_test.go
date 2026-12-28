package operator

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestBootCeilings(t *testing.T) {
	defaults := domain.RunLimits{CPUs: 8, MemoryBytes: 8 << 30, Pids: 4096}
	saved := domain.RunLimits{CPUs: 2, MemoryBytes: 32 << 30, Pids: 2048}
	launch := domain.RunLimits{CPUs: 16, MemoryBytes: 1 << 30}
	boot := BootCeilings{VCPUs: 4, MemoryBytes: 16 << 30}
	empty := domain.RunLimits{}
	if got, want := boot.Resolve(defaults, empty, empty), (domain.RunLimits{CPUs: 4, MemoryBytes: 16 << 30, Pids: 4096}); got != want {
		t.Fatalf("default boot: got %+v, want %+v", got, want)
	}
	if got, want := boot.Resolve(defaults, saved, empty), (domain.RunLimits{CPUs: 2, MemoryBytes: 16 << 30, Pids: 2048}); got != want {
		t.Fatalf("saved limits: got %+v, want %+v", got, want)
	}
	if got, want := boot.Resolve(defaults, saved, launch), (domain.RunLimits{CPUs: 4, MemoryBytes: 1 << 30, Pids: 2048}); got != want {
		t.Fatalf("launch override: got %+v, want %+v", got, want)
	}
	if got, want := (BootCeilings{}).Resolve(defaults, saved, launch), (domain.RunLimits{CPUs: 16, MemoryBytes: 1 << 30, Pids: 2048}); got != want {
		t.Fatalf("no operator: got %+v, want %+v", got, want)
	}
	if got := boot.Clamp(empty); got != empty {
		t.Fatalf("queued override filled too early: %+v", got)
	}
}
