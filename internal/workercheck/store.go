package workercheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
)

// State is everything a worker must still know after a restart.
type State struct {
	// Epochs is the highest epoch seen for each team.
	Epochs map[string]int64 `json:"epochs,omitempty"`
	// Serve is the last serve order taken for each team, an assignment
	// or a withdrawal. It stays when the team is removed, so its number
	// and epoch still refuse what is older.
	Serve map[string]ServeOrder `json:"serve,omitempty"`
	// Removed is each team whose removal is complete, with the id of
	// the machine order that removed it, until it is assigned again.
	Removed map[string]string `json:"removed,omitempty"`
	Deny    DenyList          `json:"deny"`
	// Grants is the journal of used grants and create statements, by
	// team and id.
	Grants map[string]UsedGrant `json:"grants,omitempty"`
	// Orders is every machine order carried out here: id to the digest
	// of the signed order.
	Orders map[string][32]byte `json:"orders,omitempty"`
	VMs    []VMRecord          `json:"vms,omitempty"`
	// Leases is the lease with the highest seq seen for each team.
	Leases map[string]PlacementLease `json:"leases,omitempty"`
	// Limits is the limits document with the highest seq taken for each
	// team, and Settings the cell's.
	Limits   map[string]operator.LimitsDocument `json:"limits,omitempty"`
	Settings *SettingsDocument                  `json:"settings,omitempty"`
}

// UsedGrant is a journal entry. Digest is of the whole signed grant.
type UsedGrant struct {
	Digest   [32]byte  `json:"digest"`
	CreateBy time.Time `json:"create_by"`
}

// VMRecord is who a VM belongs to.
type VMRecord struct {
	Team       string `json:"team"`
	Session    string `json:"session"`
	Controller string `json:"controller"`
	Kind       string `json:"kind"`
	Class      string `json:"class"`
	Generation int64  `json:"generation"`
	// Grant is the id of the grant or the create statement it was made
	// under.
	Grant string `json:"grant"`
}

// Store keeps a State. Save returns only once the state would survive a
// power cut.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// FileStore keeps the state in one file, replaced whole.
type FileStore struct{ Path string }

func (f FileStore) Load() (State, error) {
	var s State
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("worker state: %w", err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("worker state %s: %w", f.Path, err)
	}
	return s, nil
}

func (f FileStore) Save(s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	dir := filepath.Dir(f.Path)
	tmp, err := os.CreateTemp(dir, filepath.Base(f.Path)+".*")
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), f.Path)
	}
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("worker state: %w", err)
	}
	return nil
}
