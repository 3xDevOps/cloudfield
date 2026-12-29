// Package fleetlink is the worker side of the link between a worker, a
// machine that runs session VMs, and the fleet service that admits workers
// to a pool: the join, the self-test, the reports and the drain.
// engineering/joined-machines.md describes them.
package fleetlink

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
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
	// Unsettled is true from the service's HTTP 403 to a report, and from
	// a reply this machine stopped at before its orders or with a drain
	// order it could not mark, until a reply it reads to the end. It is
	// written true before each report is sent, so a report whose outcome
	// did not reach the disk counts as one of those.
	Unsettled bool `json:"unsettled,omitempty"`
	// OfServer is true for a machine whose fleet service is the Cloudfield
	// server it is a host of (Enrol).
	OfServer bool `json:"of_server,omitempty"`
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
	// Accepted says the fleet service took the report of this state, and
	// AcceptedAt is when it last took one, this or an earlier one.
	Accepted   bool      `json:"accepted"`
	AcceptedAt time.Time `json:"accepted_at,omitzero"`
	// Error is the fleet service's refusal or the network's error for the
	// last report.
	Error string `json:"error,omitempty"`
	// Unapplied is why this machine did not apply the reply to a report
	// the service took.
	Unapplied string    `json:"unapplied,omitempty"`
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

// LockJoin takes the lock under which a join, of a fleet or of a server,
// checks what the machine has joined and writes its registration: two
// joins of one data directory never both go through. It does not wait
// for a join that holds it, which can take minutes.
func LockJoin(dataDir string) (unlock func(), err error) {
	path := filepath.Join(dataDir, "host", "join.lock")
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another join of this machine is running and holds %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil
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

// lockDrain takes the lock under which the drain mark changes and a
// session VM is let start, in this process and every other.
func lockDrain(dataDir string) (unlock func(), err error) {
	path := filepath.Join(dataDir, "host", "drain.lock")
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil
}

// StartDrain marks the machine as draining, and returns the mark already
// there when it was: a drain keeps the start and the deadline it began
// with.
func StartDrain(dataDir string, d Drain) (*Drain, error) {
	unlock, err := lockDrain(dataDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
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
// started on the machine becomes the order's, with the start it had. A
// drain another order started is kept and d is refused: a machine serves
// one order. It says whether the mark changed.
func orderDrain(dataDir string, d Drain) (bool, error) {
	unlock, err := lockDrain(dataDir)
	if err != nil {
		return false, err
	}
	defer unlock()
	have, err := ReadDrain(dataDir)
	switch {
	case err != nil:
		return false, err
	case have == nil:
	case have.OrderID == "":
		d.Since = have.Since
	case have.OrderID == d.OrderID:
		return false, nil
	default:
		return false, fmt.Errorf("this machine serves drain order %q and takes no other: drain order %q is not applied", have.OrderID, d.OrderID)
	}
	return true, writeJSON(drainPath(dataDir), d)
}

// ErrOrderedDrain is StopDrain's refusal of a drain the fleet ordered.
var ErrOrderedDrain = errors.New("the fleet ordered this drain, and only the fleet ends it")

// StopDrain removes the drain mark of a drain started on the machine
// itself, and reports whether there was one.
func StopDrain(dataDir string) (bool, error) {
	unlock, err := lockDrain(dataDir)
	if err != nil {
		return false, err
	}
	defer unlock()
	have, err := ReadDrain(dataDir)
	if err != nil || have == nil {
		return false, err
	}
	if have.OrderID != "" {
		return false, ErrOrderedDrain
	}
	return true, os.Remove(drainPath(dataDir))
}

func startingDir(dataDir string) string { return filepath.Join(dataDir, "host", "starting") }

// Admit lets the session VM of run start on a machine that is not
// draining, and counts it among Starting until leave is called. The check
// and the count are one step for a drain: a drain that began sees every
// start let through before it, and no start gets through after.
func Admit(dataDir, run string) (leave func(), err error) {
	unlock, err := lockDrain(dataDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	mark, err := ReadDrain(dataDir)
	if err != nil {
		return nil, err
	}
	if mark != nil {
		return nil, fmt.Errorf("this machine has been draining since %s and takes no new session VM", mark.Since.UTC().Format(time.RFC3339))
	}
	if err = os.MkdirAll(startingDir(dataDir), 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(startingDir(dataDir), run)
	if err = os.WriteFile(path, nil, 0o600); err != nil {
		return nil, err
	}
	return func() {
		if err := os.Remove(path); err != nil {
			slog.Warn("fleetlink: a session VM whose start ended still counts as starting", "run", run, "error", err)
		}
	}, nil
}

// Starting names the session VMs that were let start and whose start has
// not ended: they may not have a directory yet, and are on the machine.
func Starting(dataDir string) ([]string, error) {
	entries, err := os.ReadDir(startingDir(dataDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	runs := make([]string, 0, len(entries))
	for _, e := range entries {
		runs = append(runs, e.Name())
	}
	return runs, nil
}

// ClearStarting forgets the starts a `host serve` that stopped left
// behind: none of them outlives it.
func ClearStarting(dataDir string) error { return os.RemoveAll(startingDir(dataDir)) }
