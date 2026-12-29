// Package teamslice keeps each team's session VMs on a shared machine in a
// systemd slice of their own, and holds the arithmetic that decides what a
// team is owed there: its CPU weight, the admission lines for CPU, memory
// and disk, and the order in which a short machine takes memory and disk
// back.
//
// Nothing here knows a session. The caller counts a team's VMs and applies
// what these functions return.
package teamslice

import (
	"fmt"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	// Parent holds every team's slice. systemd nests "a-b.slice" inside
	// "a.slice", so it sits in runtime.SessionSlice and each team's slice
	// sits in it with no unit file.
	Parent = "cloudfield-t.slice"
	// System is the slice of the machine's own short VMs, beside Parent, so
	// no team's weight or freeze reaches them.
	System = "cloudfield-sys.slice"

	teamsDir      = "teams"
	quarantineDir = "quarantine"
)

// Name is the systemd slice of team key.
func Name(key teamkey.Key) (string, error) {
	if !key.Valid() {
		return "", fmt.Errorf("team slice: team key %q is not valid", key)
	}
	return "cloudfield-t-" + key.String() + ".slice", nil
}

// Path is the cgroup directory of team key's slice below cgroupRoot.
func Path(cgroupRoot string, key teamkey.Key) (string, error) {
	name, err := Name(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(cgroupRoot, runtime.SessionSlice, Parent, name), nil
}

// Dir is the folder that holds everything of team key under dataDir.
func Dir(dataDir string, key teamkey.Key) (string, error) {
	if !key.Valid() {
		return "", fmt.Errorf("team slice: team key %q is not valid", key)
	}
	return filepath.Join(dataDir, teamsDir, key.String()), nil
}
