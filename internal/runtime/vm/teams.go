package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// TeamLayout is where a machine that keeps teams apart puts what each team
// has. With one in its Config, the engine takes a creation key that starts
// with a team key and "-" as that team's VM: its folder, its record and
// the temporary files beside them are under the team's folder, and its
// unit runs in the team's slice. Any other key is placed as without one.
type TeamLayout struct {
	// Root holds one folder per team, named by its key. It is under the
	// data directory, which every VM's unit hides. A team's VMs are in
	// <Root>/<team>/vm.
	Root string
	// Slice is the systemd slice of team's units, and Cgroup its control
	// group below cgroupRoot.
	Slice  func(team teamkey.Key) string
	Cgroup func(cgroupRoot string, team teamkey.Key) string
}

// check refuses a layout whose folders a VM's unit would see.
func (l *TeamLayout) check(dataDir string) error {
	if l == nil {
		return nil
	}
	rel, err := filepath.Rel(dataDir, l.Root)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("vm runtime: the teams' folder %s is not under the data directory %s", l.Root, dataDir)
	}
	if l.Slice == nil || l.Cgroup == nil {
		return fmt.Errorf("vm runtime: a team layout names each team's slice and control group")
	}
	return nil
}

// place is where one VM is kept: root holds its folder, name, and the
// records of the VMs beside it. team is empty for a VM of no team.
type place struct {
	root string
	name string
	team teamkey.Key
}

func (e *engine) place(key string) place {
	if e.cfg.Teams != nil {
		if team, name, ok := strings.Cut(key, "-"); ok && teamkey.Key(team).Valid() && name != "" {
			return place{root: filepath.Join(e.cfg.Teams.Root, team, "vm"), name: name, team: teamkey.Key(team)}
		}
	}
	return place{root: e.root, name: key}
}

// vmRoot is one folder of VM folders and what starts the key of each VM
// in it.
type vmRoot struct{ dir, prefix string }

// vmRoots is every folder that holds VM folders: the machine's own, then
// each team's.
func (e *engine) vmRoots() ([]vmRoot, error) {
	roots := []vmRoot{{dir: e.root}}
	if e.cfg.Teams == nil {
		return roots, nil
	}
	entries, err := os.ReadDir(e.cfg.Teams.Root)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("vm runtime: list the teams' folders: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && teamkey.Key(entry.Name()).Valid() {
			roots = append(roots, vmRoot{dir: filepath.Join(e.cfg.Teams.Root, entry.Name(), "vm"), prefix: entry.Name() + "-"})
		}
	}
	return roots, nil
}

// folders is the key of every VM folder on the machine, with a record or
// without. A folder whose key the engine would keep elsewhere is not a
// VM's.
func (e *engine) folders() ([]string, error) {
	roots, err := e.vmRoots()
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, root := range roots {
		entries, err := os.ReadDir(root.dir)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("vm runtime: list VMs: %w", err)
		}
		for _, entry := range entries {
			key := root.prefix + entry.Name()
			if entry.IsDir() && checkKey(key) == nil && e.place(key).root == root.dir {
				keys = append(keys, key)
			}
		}
	}
	return keys, nil
}

// cgroup is the control group of key's unit.
func (e *engine) cgroup(key string) string {
	if team := e.place(key).team; team != "" {
		return filepath.Join(e.cfg.Teams.Cgroup(e.cgroupRoot, team), unitName(key))
	}
	return filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key))
}

// socketRoom is the longest name of a socket in a VM's folder: the vsock
// socket with a port after it.
const socketRoom = len(vsockSocket + "_4294967295")

// sunPathMax is the longest path of a Unix socket, without its end.
const sunPathMax = 107

// fits refuses a team's VM whose sockets would have no usable path,
// before anything of it is made.
func (e *engine) fits(key string) error {
	if e.place(key).team == "" {
		return nil
	}
	if n := len(e.dir(key)) + 1 + socketRoom; n > sunPathMax {
		return fmt.Errorf("vm runtime: VM %s: the path of a socket in %s would be %d bytes, and a socket's path holds %d", key, e.dir(key), n, sunPathMax)
	}
	return nil
}
