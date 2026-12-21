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
	// changes counts the records made and forgotten since the file was
	// opened, and at is that count at each recorded run's last change.
	changes uint64
	at      map[string]uint64
}

// mark tells the VM a run has from any it had before or has later, at the
// same generation or with none recorded: change is the count at the last
// change of the run's record, and of any run's where it has none.
type mark struct {
	generation int64
	change     uint64
}

func openGenerations(path string) (*generations, error) {
	g := &generations{path: path, of: map[string]int64{}, at: map[string]uint64{}}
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

func (g *generations) mark(run string) mark {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.markLocked(run)
}

func (g *generations) markLocked(run string) mark {
	generation, recorded := g.of[run]
	if !recorded {
		return mark{change: g.changes}
	}
	return mark{generation, g.at[run]}
}

// marks is mark for every run at one moment.
func (g *generations) marks() func(run string) mark {
	g.mu.Lock()
	defer g.mu.Unlock()
	then := generations{of: maps.Clone(g.of), at: maps.Clone(g.at), changes: g.changes}
	return then.markLocked
}

// set records run's VM at generation; 0 forgets it.
func (g *generations) set(run string, generation int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.changes++
	if generation == 0 {
		delete(g.of, run)
		delete(g.at, run)
	} else {
		g.of[run] = generation
		g.at[run] = g.changes
	}
	return g.write(g.of)
}

// forget is set(run, 0) that keeps run's record when the file cannot be
// written, so that asking again forgets it.
func (g *generations) forget(run string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	left := maps.Clone(g.of)
	delete(left, run)
	if err := g.write(left); err != nil {
		return err
	}
	g.changes++
	g.of = left
	delete(g.at, run)
	return nil
}

func (g *generations) write(of map[string]int64) error {
	if err := writeWhole(g.path, of); err != nil {
		return fmt.Errorf("record the VMs' generations: %w", err)
	}
	return nil
}

// writeWhole replaces the file at path with v as JSON, temp file then
// rename, and has it survive a power loss.
func writeWhole(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err = errors.Join(werr, serr, cerr); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err == nil {
		err = syncDir(filepath.Dir(path))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// syncDir makes a rename in dir survive a power loss.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
