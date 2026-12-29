package hostfreeze

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

// The reasons a VM is held. A VM runs only with none.
const (
	HoldMemory  = "memory"
	HoldAdmin   = "admin"
	HoldEnded   = "ended"
	HoldUnknown = "unknown"
)

// Hold is what stops one VM: its generation and the reasons.
type Hold struct {
	Generation int64    `json:"generation"`
	Reasons    []string `json:"reasons"`
}

func (f *Freezer) holdsPath() string { return filepath.Join(f.hostDir(), "holds.json") }

// LoadHolds reads holds.json. host serve reads it after its freeze, and
// freeze-group never reads it: a file it cannot read stops no freeze.
func (f *Freezer) LoadHolds() error {
	holds := map[string]Hold{}
	b, err := os.ReadFile(f.holdsPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(b, &holds); err != nil {
			return fmt.Errorf("read %s: %w", f.holdsPath(), err)
		}
	}
	f.mu.Lock()
	f.holds, f.holdsRead = holds, true
	f.mu.Unlock()
	return nil
}

// Hold adds a reason the primary gives: admin, ended or unknown. Memory is
// the host's own brake's (Brake).
func (f *Freezer) Hold(run string, generation int64, reason string) error {
	if err := primaryReason(reason); err != nil {
		return err
	}
	return f.setHold(run, generation, reason, true)
}

// Release removes a reason the primary gave.
func (f *Freezer) Release(run string, generation int64, reason string) error {
	if err := primaryReason(reason); err != nil {
		return err
	}
	return f.setHold(run, generation, reason, false)
}

// Brake adds or clears the memory hold, the only one the host's brake sets.
func (f *Freezer) Brake(run string, generation int64, held bool) error {
	return f.setHold(run, generation, HoldMemory, held)
}

// Of is run's hold: none when its reasons are empty.
func (f *Freezer) Of(run string) Hold {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.holds[run]
	h.Reasons = slices.Clone(h.Reasons)
	return h
}

func primaryReason(reason string) error {
	switch reason {
	case HoldAdmin, HoldEnded, HoldUnknown:
		return nil
	case HoldMemory:
		return errors.New("the memory hold is the host's own; the primary holds a VM for admin, ended or unknown")
	}
	return fmt.Errorf("unknown hold reason %q (want admin, ended or unknown)", reason)
}

// setHold changes run's reasons at generation. A newer generation replaces
// an older one's hold, which was about a VM that no longer exists; an
// older generation is refused.
func (f *Freezer) setHold(run string, generation int64, reason string, held bool) error {
	if run == "" || generation <= 0 {
		return fmt.Errorf("a hold needs a run and a generation above 0, not %q at %d", run, generation)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.holdsRead {
		return errors.New("the holds are not read yet")
	}
	h, ok := f.holds[run]
	switch {
	case ok && generation < h.Generation:
		return fmt.Errorf("run %s generation %d is older than its hold at generation %d", run, generation, h.Generation)
	case !ok || generation > h.Generation:
		h = Hold{Generation: generation}
	}
	h.Reasons = slices.DeleteFunc(slices.Clone(h.Reasons), func(r string) bool { return r == reason })
	if held {
		h.Reasons = append(h.Reasons, reason)
		slices.Sort(h.Reasons)
	}
	next := make(map[string]Hold, len(f.holds)+1)
	for k, v := range f.holds {
		next[k] = v
	}
	// A run with no reason left keeps its generation, so a late hold from
	// an older one is still refused.
	next[run] = h
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := selfupdate.WriteFileAtomic(f.holdsPath(), append(b, '\n')); err != nil {
		return err
	}
	f.holds = next
	return nil
}
