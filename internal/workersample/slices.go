package workersample

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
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

// DiskOf adds up what a team holds under dataDir, for Sources.Disk.
func DiskOf(dataDir string) func(context.Context, teamkey.Key) (uint64, error) {
	return func(ctx context.Context, key teamkey.Key) (uint64, error) {
		sizes, uncounted, err := teamslice.AccountContext(ctx, dataDir, key)
		if err != nil {
			return 0, err
		}
		if uncounted {
			return 0, errors.New("workersample: the team's disk was not counted whole")
		}
		var total int64
		for entry, size := range sizes {
			if size < 0 || size > math.MaxInt64-total {
				return 0, fmt.Errorf("workersample: the team's disk does not add up at %s", entry)
			}
			total += size
		}
		return uint64(total), nil
	}
}
