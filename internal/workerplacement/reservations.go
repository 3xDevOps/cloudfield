package workerplacement

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// Reservation is what a controller keeps of one create it asks a worker
// for: the request it sends the selection service, and the selection once
// the service made one. There is at most one for a generation of a session
// of a team of an operator's cell, and its request never changes.
type Reservation struct {
	// Operator is the operator of the controller that reserved. The
	// request names the rest of that controller.
	Operator string  `json:"operator"`
	Request  Request `json:"request"`
	// Worker, Seq and OrderRef are the selection: the worker, the seq of
	// the team's serve order on it and that order's reference. They are
	// zero until the service answered.
	Worker   string `json:"worker"`
	Seq      int64  `json:"seq"`
	OrderRef string `json:"order_ref"`
	// Closed is set once the create was asked for past its time to start.
	// Nothing more is asked or sent under a closed reservation.
	Closed bool `json:"closed"`
}

func (r Reservation) selected() bool { return r.Worker != "" }

func (r Reservation) scope() Scope {
	return Scope{Operator: r.Operator, Cell: r.Request.Cell, Team: r.Request.Team, Controller: r.Request.Controller, Epoch: r.Request.Epoch}
}

func (r Reservation) key() Key {
	return r.scope().key(r.Request.Session, r.Request.Generation)
}

// Key names what a reservation is of.
type Key struct {
	Operator, Cell, Team, Session string
	Generation                    int64
}

// Reservations keeps a controller's reservations across its restarts.
type Reservations interface {
	// Load returns the reservation of k, and whether there is one.
	Load(k Key) (Reservation, bool, error)
	// Save keeps r in place of the reservation of the same Key. What it
	// returned nil for survives a power cut.
	Save(r Reservation) error
}

// Dir keeps each reservation in a file of its own in one directory.
type Dir string

func (d Dir) path(k Key) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %d", k.Operator, k.Cell, k.Team, k.Session, k.Generation))
	return filepath.Join(string(d), hex.EncodeToString(sum[:])+".json")
}

func (d Dir) Load(k Key) (Reservation, bool, error) {
	raw, err := os.ReadFile(d.path(k))
	if errors.Is(err, fs.ErrNotExist) {
		return Reservation{}, false, nil
	}
	if err != nil {
		return Reservation{}, false, fmt.Errorf("worker placement: read a reservation: %w", err)
	}
	var r Reservation
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&r); err != nil {
		return Reservation{}, false, fmt.Errorf("worker placement: read a reservation: %w", err)
	}
	if r.key() != k {
		return Reservation{}, false, fmt.Errorf("worker placement: the reservation stored for generation %d of session %q is of another", k.Generation, k.Session)
	}
	return r, true, nil
}

func (d Dir) Save(r Reservation) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("worker placement: %w", err)
	}
	if err = selfupdate.WriteFileAtomic(d.path(r.key()), raw); err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	return nil
}
