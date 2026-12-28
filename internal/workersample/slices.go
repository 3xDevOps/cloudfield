package workersample

import (
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// SliceOf reads a team's slice through m, for Sources.Slice.
func SliceOf(m *teamslice.Manager) func(teamkey.Key) (SliceReading, error) {
	return func(key teamkey.Key) (SliceReading, error) {
		usage, err := m.Usage(key)
		if err != nil {
			return SliceReading{}, err
		}
		return SliceReading{CPUUsec: usage.CPU.UsageUsec, MemoryBytes: usage.MemoryBytes}, nil
	}
}
