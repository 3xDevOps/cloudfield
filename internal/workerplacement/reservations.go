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
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

// Reservation is what a controller keeps of one create it asks a worker
// for: the request it sends the selection service, and the selection once
// the service made one. There is at most one for a generation of a session
// of a team of an operator's cell, and its request never changes.
type Reservation struct {
	// Revision counts the times the reservation was stored, from 1.
	Revision int64 `json:"revision"`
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
	// Held is set for a create whose worker is held before its window to
	// start is opened, so that what it starts from is staged outside that
	// window: the request's IssuedAt and CreateBy are zero until the
	// create is first asked for, and are stored then, once. HoldID is the
	// service's name for the hold, once it answered.
	Held   bool   `json:"held,omitempty"`
	HoldID string `json:"hold_id,omitempty"`
	// Closed is set once the create was asked for past its time to start.
	// No worker is selected and no create sent under a closed reservation.
	// A first boot leaves under one only for a create stored as made.
	Closed bool `json:"closed"`
	// Spec is the SHA-256 of the spec of the VM the create asks for.
	Spec string `json:"spec"`
	// First boot carries no spec. Keep its image binding across restarts.
	ImageDigest string `json:"image_digest,omitempty"`
	// Admit is the number left free for the admit the worker makes itself
	// just before the create. The controller never sends it and records
	// no answer to it.
	Admit int64 `json:"admit"`
	// Create and Boot are the two calls the controller sends, numbered
	// after Admit. They are stored with the create ID, before anything is
	// asked. Create never changes but in its State. Boot is the first
	// boot to send now: one the worker refused gives way to a new call
	// under the next number.
	Create Call `json:"create"`
	Boot   Call `json:"boot"`
}

// Sent is the State of a call that was stored as about to leave and has
// no answer stored: the worker may have carried it out.
const Sent = "sent"

// Call is one call a controller sends for a reservation.
type Call struct {
	// ID is the call's op_id, the same at every attempt.
	ID string `json:"id"`
	// Seq is the call's number among the calls of the generation.
	Seq int64 `json:"seq"`
	// State is empty until the call first leaves, then Sent, then the
	// status of the worker's last answer that settled it.
	State string `json:"state"`
}

// The statuses of a worker's answer that a Placer reads, as internal/hostcall
// names them: a call that was carried out, one the worker refused, and one
// still being carried out when its answer was given.
const (
	statusDone    = "done"
	statusRefused = "refused"
	statusRunning = "running"
)

// The numbers of the calls of a generation that nothing else calls.
const (
	admitSeq  = 1
	createSeq = 2
	bootSeq   = 3
)

func (r Reservation) selected() bool { return r.Worker != "" }

// Expired reports whether r's create can no longer start at now: r is
// closed, or its window to start has passed. A held create whose window
// was not opened yet has no time to start, and is not expired by any
// clock.
func (r Reservation) Expired(now time.Time) bool {
	return r.Closed || !r.Request.CreateBy.IsZero() && now.After(r.Request.CreateBy.Time)
}

// Unopened reports whether this reservation still holds one worker for
// staging before any create or boot has been sent.
func (r Reservation) Unopened(now time.Time) bool {
	return r.Held && !r.Closed && r.Revision > 0 && r.selected() && r.Seq > 0 &&
		isReference(r.OrderRef) && isReference(r.HoldID) && isReference(r.Spec) &&
		r.Request.CreateID != "" && r.Request.IssuedAt.IsZero() && r.Request.CreateBy.IsZero() &&
		r.Request.EndBy.After(now) && r.numbered() && r.Boot.Seq == bootSeq &&
		r.Create.State == "" && r.Boot.State == ""
}

// numbered reports whether r holds the calls of a generation that was
// this controller's placement's to number from its first call. Its first
// boot is numbered from bootSeq, and past it after each refusal.
func (r Reservation) numbered() bool {
	return r.Admit == admitSeq && r.Create.Seq == createSeq && r.Boot.Seq >= bootSeq &&
		r.Create.ID != "" && r.Boot.ID != "" && r.Create.ID != r.Boot.ID
}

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
	// Save keeps r in place of the reservation of the same Key when
	// r.Revision is one more than that reservation's, or 1 where there is
	// none. Any other is ErrStale and keeps nothing. What it returned nil
	// for survives a power cut.
	Save(r Reservation) error
}

// ErrStale is a Save of a reservation that another Save took the place of
// since it was read: the reservation is read again before anything more
// is done under it.
var ErrStale = errors.New("worker placement: the reservation was stored anew since it was read")

// Dir keeps each reservation in a file of its own in one directory. Every
// Save of the directory, by this process or another, waits its turn on
// one lock file.
type Dir string

func (d Dir) path(k Key) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %d", k.Operator, k.Cell, k.Team, k.Session, k.Generation))
	return filepath.Join(string(d), hex.EncodeToString(sum[:])+".json")
}

// RecordName identifies the reservation in an immutable controller snapshot.
func (k Key) RecordName() string { return Dir("").path(k) }

// InspectReservation verifies a record read without a known operator or cell.
// Its name and exact encoding must be the ones Save would have written.
func InspectReservation(name string, raw []byte) (Reservation, error) {
	var r Reservation
	if err := json.Unmarshal(raw, &r); err != nil {
		return Reservation{}, err
	}
	b, err := json.Marshal(r)
	if err != nil || !bytes.Equal(raw, b) || r.key().RecordName() != name || r.Revision < 1 || !r.numbered() {
		return Reservation{}, errors.New("worker placement: invalid stored reservation")
	}
	return r, nil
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
	if err = os.MkdirAll(string(d), 0o700); err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(string(d), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	defer lock.Close() //nolint:errcheck // closing gives the lock up
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	stored, _, err := d.Load(r.key())
	if err != nil {
		return err
	}
	if r.Revision != stored.Revision+1 {
		return fmt.Errorf("%w: revision %d is stored, not %d", ErrStale, stored.Revision, r.Revision-1)
	}
	if err = selfupdate.WriteFileAtomic(d.path(r.key()), raw); err != nil {
		return fmt.Errorf("worker placement: keep a reservation: %w", err)
	}
	return nil
}
