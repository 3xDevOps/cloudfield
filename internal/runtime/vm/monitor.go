package vm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

// MonitorCommand is the cloudfield-server subcommand a VM's unit runs.
const MonitorCommand = "vm-monitor"

type launch struct {
	Shares []share      `json:"shares,omitempty"`
	Home   *home.Config `json:"home,omitempty"`
	Args   []string     `json:"args"`
	// Reveal is each host path the unit's processes need, by whether they
	// write it, bound back through the tmpfs that hides the data directory.
	Reveal map[string]bool `json:"reveal,omitempty"`
	// MinFreeDisk is the server's --min-free-disk as this monitor started,
	// the reserve its file service leaves on the data filesystem.
	MinFreeDisk int64 `json:"min_free_disk,omitempty"`
	// UnitID is the record's: the uid and gid the monitor takes once the
	// share is made, before Cloud Hypervisor and the file service start.
	UnitID int `json:"unit_id,omitempty"`
}

func readLaunch(dir string) (launch, error) {
	data, err := os.ReadFile(filepath.Join(dir, launchFile))
	if err != nil {
		return launch{}, fmt.Errorf("vm monitor: %w", err)
	}
	var l launch
	if err := json.Unmarshal(data, &l); err != nil {
		return launch{}, fmt.Errorf("vm monitor: decode %s: %w", launchFile, err)
	}
	return l, nil
}
