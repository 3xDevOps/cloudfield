// Package fleetlink is the worker side of the link between a worker, a
// machine that runs session VMs, and the fleet service that admits workers
// to a pool: the join, the self-test, the reports and the drain.
// docs/machines.md describes them.
package fleetlink

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
)

func joinedPath(dataDir string) string { return filepath.Join(dataDir, "host", "fleet.json") }
func lockPath(dataDir string) string   { return filepath.Join(dataDir, "host", "fleet.lock") }
func statusPath(dataDir string) string { return filepath.Join(dataDir, "host", "fleet-status.json") }
func drainPath(dataDir string) string  { return filepath.Join(dataDir, "host", "drain.json") }

// Joined is what a worker keeps of the fleet it joined.
type Joined struct {
	Endpoint
	WorkerID string `json:"worker_id"`
	trust
	MachineCertificate string         `json:"machine_certificate"`
	Settings           fleet.Settings `json:"settings"`
	// Seq is the sequence of the last report this worker signed, and
	// AckSeq that of the last one whose reply it applied.
	Seq    uint64 `json:"seq"`
	AckSeq uint64 `json:"ack_seq"`
	// Orders has, for the id of each machine order this worker took, the
	// SHA-256 of the signed order that carried it.
	Orders map[string]string `json:"orders,omitempty"`
}

// ErrNotJoined is ReadJoined's error on a machine that joined no fleet.
var ErrNotJoined = errors.New("this machine has not joined a fleet")

// ReadJoined reads what a fleet join wrote under dataDir.
func ReadJoined(dataDir string) (*Joined, error) {
	b, err := os.ReadFile(joinedPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no %s", ErrNotJoined, joinedPath(dataDir))
	}
	if err != nil {
		return nil, err
	}
	var j Joined
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("read %s: %w", joinedPath(dataDir), err)
	}
	if err := j.checkScopes(); err != nil {
		return nil, fmt.Errorf("%s: %w", joinedPath(dataDir), err)
	}
	return &j, nil
}

func (j *Joined) save(dataDir string) error { return writeJSON(joinedPath(dataDir), j) }

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(path, append(b, '\n'))
}

// Status is the worker as `host serve` last reported it, with what the
// report leaves out: the text of each failed check, and why the fleet
// service refused or could not be reached.
type Status struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Failures are the self-test's failures as this machine read them.
	Failures     []Failure `json:"failures,omitempty"`
	MaxRTTMicros int64     `json:"max_rtt_us,omitempty"`
	VMs          int       `json:"vms"`
	// OrderID is the drain order being served.
	OrderID string `json:"order_id,omitempty"`
	// Accepted says the fleet service took the report of this state.
	Accepted bool `json:"accepted"`
	// Error is the fleet service's refusal or the network's error for the
	// last report.
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ReadStatus reads the status `host serve` last wrote.
func ReadStatus(dataDir string) (Status, error) {
	var s Status
	b, err := os.ReadFile(statusPath(dataDir))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", statusPath(dataDir), err)
	}
	return s, nil
}

// Drain marks a machine that takes no new session VM and is to be emptied.
type Drain struct {
	Since time.Time `json:"since"`
	// OrderID is the machine order that started the drain, and empty for
	// one a person started on the machine.
	OrderID string `json:"order_id,omitempty"`
	// Deadline is the order's: when what remains is stopped.
	Deadline time.Time `json:"deadline,omitzero"`
}

// ReadDrain returns the machine's drain mark, or nil when it is not
// draining.
func ReadDrain(dataDir string) (*Drain, error) {
	b, err := os.ReadFile(drainPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d Drain
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("read %s: %w", drainPath(dataDir), err)
	}
	return &d, nil
}

// StartDrain marks the machine as draining, and returns the mark already
// there when it was: a drain keeps the start and the deadline it began
// with.
func StartDrain(dataDir string, d Drain) (*Drain, error) {
	have, err := ReadDrain(dataDir)
	if err != nil || have != nil {
		return have, err
	}
	if err := writeJSON(drainPath(dataDir), d); err != nil {
		return nil, err
	}
	return &d, nil
}

// orderDrain marks the machine as draining by an order. A drain a person
// started on the machine becomes the order's, with the start it had; a
// drain another order started is kept. It says whether the mark changed.
func orderDrain(dataDir string, have *Drain, d Drain) (bool, error) {
	switch {
	case have != nil && have.OrderID != "":
		return false, nil
	case have != nil:
		d.Since = have.Since
	}
	return true, writeJSON(drainPath(dataDir), d)
}

// ErrOrderedDrain is StopDrain's refusal of a drain the fleet ordered.
var ErrOrderedDrain = errors.New("the fleet ordered this drain, and only the fleet ends it")

// StopDrain removes the drain mark of a drain started on the machine
// itself, and reports whether there was one.
func StopDrain(dataDir string) (bool, error) {
	have, err := ReadDrain(dataDir)
	if err != nil || have == nil {
		return false, err
	}
	if have.OrderID != "" {
		return false, ErrOrderedDrain
	}
	return true, os.Remove(drainPath(dataDir))
}
