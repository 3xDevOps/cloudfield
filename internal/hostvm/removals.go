package hostvm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
)

// removal is the removal of a run's VM that a Release's caller last let go
// on: of which generation, under which mark, of which VM.
type removal struct {
	Generation int64  `json:"generation"`
	Mark       string `json:"mark"`
	// Instance is Held.Instance of the VM the caller decided on.
	Instance string `json:"instance"`
	// Marked says the mark was written into the VM's folder, to stay: from
	// then the VM never ran again, and a VM that is gone is this removal's.
	Marked bool `json:"marked,omitempty"`
	// Done says all that the removal removes is gone.
	Done bool `json:"done,omitempty"`
}

// removals keeps the last removal of each run in removals.json beside the
// team's journal, written whole at every change. It is what tells a VM a
// removal took from one this machine never had: nothing is forgotten or
// dropped for a mark it does not hold.
type removals struct {
	path string
	mu   sync.Mutex
}

func (r *removals) read() (map[string]removal, error) {
	of := map[string]removal{}
	data, err := os.ReadFile(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return of, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &of)
	}
	if err != nil {
		return nil, fmt.Errorf("read the VMs' removals: %w", err)
	}
	return of, nil
}

// of is the last removal of run, and false where it has none.
func (r *removals) of(run string) (removal, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return removal{}, false, err
	}
	last, ok := all[run]
	return last, ok, nil
}

// begin records that the removal v of run may go on, in place of the
// removal last recorded of it. One that began on another instance of the
// same generation and is not done is kept, and is an error: the VM is not
// the one its caller decided on then.
func (r *removals) begin(run string, v removal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return err
	}
	if last, ok := all[run]; ok && last.Generation == v.Generation && !last.Done && (last.Marked || last.Instance != v.Instance) {
		return fmt.Errorf("session %s's VM of generation %d is not the one whose removal began", run, v.Generation)
	}
	all[run] = v
	if err = writeWhole(r.path, all); err != nil {
		return fmt.Errorf("record the VMs' removals: %w", err)
	}
	return nil
}

// set changes the recorded removal of run at generation under mark, and
// no other removal.
func (r *removals) set(run string, generation int64, mark string, change func(*removal)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.read()
	if err != nil {
		return err
	}
	last, ok := all[run]
	if !ok || last.Generation != generation || last.Mark != mark {
		return fmt.Errorf("session %s generation %d has no removal of that mark on this machine", run, generation)
	}
	change(&last)
	all[run] = last
	if err = writeWhole(r.path, all); err != nil {
		return fmt.Errorf("record the VMs' removals: %w", err)
	}
	return nil
}
