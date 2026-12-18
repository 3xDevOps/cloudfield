package hostbare

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The states of an entry. A grant is spent from journaled on: an entry
// never goes back, and a create or an end that did not finish ends.
const (
	stateJournaled = "journaled"
	stateCreated   = "created"
	stateEnding    = "ending"
	stateEnded     = "ended"
)

// entry is what the worker wrote down of one bare VM before it made it.
type entry struct {
	Generation int64  `json:"generation"`
	GrantID    string `json:"grant_id"`
	// Request is the SHA-256 of the create, so that only an exact repeat
	// gets the VM's answer.
	Request    string `json:"request"`
	Controller string `json:"controller"`
	Image      string `json:"image"`
	// EndsAt is when the VM ends: the grant's end until the VM has booted,
	// and from then what the engine made of its lifetime. Nothing moves it
	// after that.
	EndsAt time.Time `json:"ends_at"`
	// GrantUntil is the last moment the entry's grant could still pass its
	// time check: the entry is kept at least that long, so that neither it
	// nor an older grant for the same VM is taken again.
	GrantUntil time.Time `json:"grant_until"`
	State      string    `json:"state"`
}

// journal is the worker's record of bare VMs, by vm_id, and the highest
// controller epoch it has seen.
type journal struct {
	Epoch int64             `json:"epoch"`
	VMs   map[string]*entry `json:"vms"`
	// Generations is the highest generation written down for each vm_id.
	// It outlives the entry, so that no id goes back to a generation it
	// had.
	Generations map[string]int64 `json:"generations"`
}

func readJournal(path string) (*journal, error) {
	j := &journal{VMs: map[string]*entry{}, Generations: map[string]int64{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, fmt.Errorf("hostbare: %w", err)
	}
	if err = json.Unmarshal(b, j); err != nil {
		return nil, fmt.Errorf("hostbare: read %s: %w", path, err)
	}
	if j.VMs == nil {
		j.VMs = map[string]*entry{}
	}
	if j.Generations == nil {
		j.Generations = map[string]int64{}
	}
	for id, e := range j.VMs {
		j.Generations[id] = max(j.Generations[id], e.Generation)
	}
	return j, nil
}

// write replaces the journal on disk and returns once it and its directory
// are synced: a create acts only on what a crash cannot take back.
func (j *journal) write(path string) error {
	b, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("hostbare: %w", err)
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("hostbare: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("hostbare: %w", err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone once renamed
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("hostbare: write %s: %w", path, err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("hostbare: %w", err)
	}
	defer d.Close() //nolint:errcheck // read only
	if err = d.Sync(); err != nil {
		return fmt.Errorf("hostbare: sync %s: %w", dir, err)
	}
	return nil
}
