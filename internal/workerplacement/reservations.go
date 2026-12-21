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
// of a team, and its request never changes.
type Reservation struct {
	Request Request `json:"request"`
	// Worker, Seq and OrderRef are the selection: the worker, the seq of
	// the team's serve order on it and that order's reference. They are
	// zero until the service answered.
	Worker   string `json:"worker"`
	Seq      int64  `json:"seq"`
	OrderRef string `json:"order_ref"`
}

func (r Reservation) selected() bool { return r.Worker != "" }

// Reservations keeps a controller's reservations across its restarts.
type Reservations interface {
	// Load returns the reservation of generation of session of team, and
	// whether there is one.
	Load(team, session string, generation int64) (Reservation, bool, error)
	// Save keeps r in place of the reservation of the same team, session
	// and generation. What it returned nil for survives a power cut.
	Save(r Reservation) error
}

// Dir keeps each reservation in a file of its own in one directory.
type Dir string

func (d Dir) path(team, session string, generation int64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %d", team, session, generation))
	return filepath.Join(string(d), hex.EncodeToString(sum[:])+".json")
}

func (d Dir) Load(team, session string, generation int64) (Reservation, bool, error) {
	raw, err := os.ReadFile(d.path(team, session, generation))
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
	if r.Request.Team != team || r.Request.Session != session || r.Request.Generation != generation {
		return Reservation{}, false, fmt.Errorf("worker placement: the reservation stored for generation %d of session %q is of another", generation, session)
	}
	return r, true, nil
}

func (d Dir) Save(r Reservation) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("worker placement: %w", err)
	}
	if err = selfupdate.WriteFileAtomic(d.path(r.Request.Team, r.Request.Session, r.Request.Generation), raw); err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	return nil
}
