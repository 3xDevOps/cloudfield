package inventoryv1

import (
	"errors"
	"fmt"
)

// Why a service does not take an upload. Each is wrapped with detail;
// test with errors.Is.
var (
	// ErrEnrolment is an upload signed under another enrolment, such as
	// a certificate since renewed.
	ErrEnrolment = errors.New("inventory: the upload is not from this enrolment")
	// ErrStale is a snapshot numbered below the one applied.
	ErrStale = errors.New("inventory: a later snapshot is already applied")
	// ErrConflict is another snapshot under the number of the one
	// applied.
	ErrConflict = errors.New("inventory: another snapshot is applied under this number")
	// ErrPredecessor is an upload that does not follow what the service
	// holds: there is a gap or a fork between them.
	ErrPredecessor = errors.New("inventory: the upload does not follow what the service holds")
	// ErrChallenge is an upload captured under a challenge that is not
	// the one in force.
	ErrChallenge = errors.New("inventory: the upload was not captured under the challenge in force")
)

// Settled is what the service has applied once it has settled h.
func (h Header) Settled() Applied {
	return Applied{Seq: h.Seq, Digest: h.Digest(), Cursor: h.Cursor}
}

// Against is the service's check of a snapshot's header before it
// settles it. want is the worker's enrolment now, challenge the one in
// force for a snapshot from it, or empty when there is none, and applied
// and staged what the service holds on disk.
//
// replay is true when h is exactly the snapshot already applied: the
// service answers as it did then, applies nothing and counts nothing as
// fresh. Otherwise a nil error says h follows applied and may be
// settled, once the service has checked its own deadline: Against knows
// no clock.
func (h Header) Against(want Enrolment, challenge string, applied Applied, staged Staged) (replay bool, err error) {
	switch {
	case h.Op != OpSnapshot:
		return false, fmt.Errorf("inventory: the upload is a %s, not a %s", h.Op, OpSnapshot)
	case h.Enrolment != want:
		return false, ErrEnrolment
	case h.Settled() == applied:
		return true, nil
	case h.Seq < applied.Seq:
		return false, fmt.Errorf("%w: %d is below %d", ErrStale, h.Seq, applied.Seq)
	case h.Seq == applied.Seq:
		return false, fmt.Errorf("%w: %d", ErrConflict, h.Seq)
	case h.Applied != applied:
		return false, fmt.Errorf("%w: it follows snapshot %d, the service has applied %d", ErrPredecessor, h.Applied.Seq, applied.Seq)
	case h.Staged != staged && h.Staged != (Staged{}):
		return false, fmt.Errorf("%w: it follows a chain the service does not hold", ErrPredecessor)
	case challenge == "" || h.Challenge != challenge:
		return false, ErrChallenge
	}
	return false, nil
}

// Settlement answers the last part of an upload, once the service has
// written everything the upload changes to disk in one step. It is not
// signed.
type Settlement struct {
	Worker  string  `json:"worker"`
	Applied Applied `json:"applied"`
	Staged  Staged  `json:"staged"`
}

// ErrDiverged is a service that has applied neither the snapshot the
// worker sent nor the one before it.
var ErrDiverged = errors.New("inventory: the service has applied something else")

// Outcome is the worker's reading of what the service has applied, from
// a Settlement or from the answer to a cursor read, after it sent the
// snapshot h. The worker writes h to disk before it posts the first
// part, so that it can ask again after a lost answer or a restart.
//
// settled is true only when applied is exactly h's own tuple: the worker
// may then forget its events through h.Cursor, and no others. False with
// a nil error says the service still holds what h followed: the worker
// forgets nothing and sends again or captures anew. ErrDiverged says
// neither: the worker forgets nothing and starts from a new challenge.
func (h Header) Outcome(applied Applied) (settled bool, err error) {
	if err = applied.validate(); err != nil {
		return false, err
	}
	switch applied {
	case h.Settled():
		return true, nil
	case h.Applied:
		return false, nil
	}
	return false, fmt.Errorf("%w: snapshot %d", ErrDiverged, applied.Seq)
}

// Check is Outcome for the settlement of h, which it refuses when it is
// for another worker.
func (s Settlement) Check(h Header) (settled bool, err error) {
	if s.Worker != h.Worker {
		return false, errors.New("inventory: the settlement is for another worker")
	}
	if err = s.Staged.validate(s.Applied); err != nil {
		return false, err
	}
	return h.Outcome(s.Applied)
}
