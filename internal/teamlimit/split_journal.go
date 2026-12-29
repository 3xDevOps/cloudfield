package teamlimit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// SplitJournal belongs to one serialized writer. Use a dedicated path in
// an existing durable directory and a fixed ordered pair of worker IDs.
type SplitJournal struct {
	Path    string
	Team    teamkey.Key
	Workers [2]string
	Total   Limits
}

type splitRecord struct {
	Version int
	Team    teamkey.Key
	Workers [2]string
	Total   Limits
	Pending Allocation
}

type SplitReading struct {
	Team      teamkey.Key
	Worker    string
	Revision  uint64
	Effective Limits
}

// Start records a newly fenced baseline. Never call it for recovery.
func (j SplitJournal) Start(initial Allocation) error {
	if err := j.validate(); err != nil {
		return err
	}
	if _, err := NewSplitPlan(j.Total, initial); err != nil {
		return err
	}
	if _, err := os.Lstat(j.Path); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("team limit: split already started")
	}
	return j.save(initial)
}

func (j SplitJournal) validate() error {
	if !j.Team.Valid() || j.Workers[0] == "" || j.Workers[1] == "" || j.Workers[0] == j.Workers[1] {
		return errors.New("team limit: invalid split identity")
	}
	return nil
}

func (j SplitJournal) save(a Allocation) error {
	b, err := json.Marshal(splitRecord{1, j.Team, j.Workers, j.Total, a})
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(j.Path, b)
}

// Pending recovers the only allocation eligible for retry. Require the
// exact encoding so missing fields cannot silently become unlimited caps.
func (j SplitJournal) Pending() (Allocation, error) {
	if err := j.validate(); err != nil {
		return Allocation{}, err
	}
	b, err := os.ReadFile(j.Path)
	if err != nil {
		return Allocation{}, err
	}
	var r splitRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return Allocation{}, fmt.Errorf("team limit: read split: %w", err)
	}
	expected, err := json.Marshal(splitRecord{1, j.Team, j.Workers, j.Total, r.Pending})
	if err != nil {
		return Allocation{}, err
	}
	if !bytes.Equal(b, expected) {
		return Allocation{}, errors.New("team limit: split journal mismatch")
	}
	if _, err := NewSplitPlan(j.Total, r.Pending); err != nil {
		return Allocation{}, err
	}
	return r.Pending, nil
}

// Advance accepts one complete readback in worker order. Never accumulate
// partial acknowledgements across retries or restarts.
func (j SplitJournal) Advance(readings [2]SplitReading, demand [2]Demand) (Allocation, error) {
	pending, err := j.Pending()
	if err != nil {
		return Allocation{}, err
	}
	for i, r := range readings {
		if r != (SplitReading{j.Team, j.Workers[i], pending.Revision, pending.Parts[i]}) {
			return Allocation{}, errors.New("team limit: incomplete split readback")
		}
	}
	plan := SplitPlan{total: j.Total, pending: pending}
	next, err := plan.Next(pending, demand)
	if err != nil {
		return Allocation{}, err
	}
	if next != pending {
		if err := j.save(next); err != nil {
			return Allocation{}, err
		}
	}
	return next, nil
}
