// Package teamslice names what a shared machine keeps for each team: its
// systemd slice, that slice's cgroup directory and its folder.
package teamslice

import (
	"fmt"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

const (
	// Parent holds every team's slice. systemd nests "a-b.slice" inside
	// "a.slice", so it sits in runtime.SessionSlice and each team's slice
	// sits in it with no unit file.
	Parent = "aether-t.slice"
	// System is the slice of the machine's own short VMs, beside Parent, so
	// no team's weight or freeze reaches them.
	System = "aether-sys.slice"

	teamsDir = "teams"
)

// Name is the systemd slice of team key.
func Name(key teamkey.Key) (string, error) {
	if !key.Valid() {
		return "", fmt.Errorf("team slice: team key %q is not valid", key)
	}
	return "aether-t-" + key.String() + ".slice", nil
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
