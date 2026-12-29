package server

import (
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// SaveMemory is the RAM the data filesystem keeps room to save
// (disk.SaveBand): the host's with session VMs, whose memory a sleep and the
// memory guard write to disk, and none with containers, which are stopped.
func SaveMemory(sessionRuntime string) (uint64, error) {
	if sessionRuntime != SessionRuntimeVM {
		return 0, nil
	}
	total, _, err := sysstats.HostMemory("/proc")
	if err != nil {
		return 0, fmt.Errorf("server: read the host's memory, which sets the disk kept free for saving session VMs: %w", err)
	}
	return total, nil
}

// DataLedger is the ledger of dataDir's filesystem for a server with the
// reserve override minFree and sessionRuntime.
func DataLedger(dataDir string, minFree int64, sessionRuntime string) (*disk.Ledger, error) {
	memory, err := SaveMemory(sessionRuntime)
	if err != nil {
		return nil, err
	}
	return disk.NewLedger(func() (disk.Usage, error) { return disk.Filesystem(dataDir) }, minFree, memory), nil
}
