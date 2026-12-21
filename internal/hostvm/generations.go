package hostvm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
)

// generations records the generation of the create that made each VM, so
// List names a VM's generation and not that of a later call refused
// beside it. Written whole, temp file then rename, at every change.
type generations struct {
	path string
	mu   sync.Mutex
	of   map[string]int64
}

func openGenerations(path string) (*generations, error) {
	g := &generations{path: path, of: map[string]int64{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return g, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &g.of)
	}
	if err != nil {
		return nil, fmt.Errorf("read the VMs' generations %s: %w", path, err)
	}
	return g, nil
}

func (g *generations) get(run string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.of[run]
}

// all is every recorded generation, by run.
func (g *generations) all() map[string]int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return maps.Clone(g.of)
}

// set records run's VM at generation; 0 forgets it.
func (g *generations) set(run string, generation int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if generation == 0 {
		delete(g.of, run)
	} else {
		g.of[run] = generation
	}
	data, err := json.Marshal(g.of)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(g.path), ".generations.*")
	if err != nil {
		return fmt.Errorf("record the VMs' generations: %w", err)
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err = errors.Join(werr, serr, cerr); err == nil {
		err = os.Rename(tmp.Name(), g.path)
	}
	if err == nil {
		err = syncDir(filepath.Dir(g.path))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("record the VMs' generations: %w", err)
	}
	return nil
}

// syncDir makes a rename in dir survive a power loss.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
