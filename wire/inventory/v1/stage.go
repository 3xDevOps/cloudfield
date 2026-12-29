package inventoryv1

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Batch is a run of the worker's events, sent ahead of a snapshot when
// the events since the last one settled do not fit beside what the
// worker holds. The service keeps a batch and applies nothing of it: only
// a snapshot that follows the chain of batches settles their events.
type Batch struct {
	Version int `json:"v"`
	// Events are in ascending order of N.
	Events []Event `json:"events"`
}

func (b Batch) validate(h Header) error {
	if b.Version != Version {
		return fmt.Errorf("inventory: version %d, this side reads %d", b.Version, Version)
	}
	return checkEvents(b.Events, h.after(), h.Cursor, h.CapturedAt)
}

// Pack returns the longest run from the start of events that one batch
// holds. It never cuts an event, and refuses a first event that no batch
// can hold.
func Pack(events []Event) (Batch, error) {
	// The bytes around the events, then each event with the comma before
	// it.
	size := len(`{"v":1,"events":[]}`) - 1
	n := 0
	for ; n < len(events); n++ {
		event, err := json.Marshal(events[n])
		if err != nil {
			return Batch{}, fmt.Errorf("inventory: %w", err)
		}
		if size+1+len(event) > MaxBytes {
			break
		}
		size += 1 + len(event)
	}
	if n == 0 {
		return Batch{}, errors.New("inventory: there is no event that a batch can hold")
	}
	return Batch{Version: Version, Events: events[:n]}, nil
}

// SignBatch returns the bodies to post for b, one per part, and h with
// its count, length and hash filled in. h.Staged is the chain the batch
// follows, zero for the first batch after h.Applied.
func SignBatch(key ed25519.PrivateKey, h Header, b Batch) (Header, []PartBody, error) {
	if h.Op != OpStage {
		return Header{}, nil, fmt.Errorf("inventory: the operation is %s", OpStage)
	}
	if err := b.validate(h); err != nil {
		return Header{}, nil, err
	}
	content, err := json.Marshal(b)
	if err != nil {
		return Header{}, nil, fmt.Errorf("inventory: %w", err)
	}
	return seal(key, h, content)
}

// DecodeBatch reads the content Assemble returned with h. It refuses a
// batch that is not in its signer's encoding or does not carry exactly
// the events h names.
func DecodeBatch(h Header, content []byte) (Batch, error) {
	var b Batch
	if h.Op != OpStage {
		return b, fmt.Errorf("inventory: the upload is a %s, not a %s", h.Op, OpStage)
	}
	if err := signed.Decode(content, &b); err != nil {
		return Batch{}, fmt.Errorf("inventory: %w", err)
	}
	if err := b.validate(h); err != nil {
		return Batch{}, err
	}
	return b, nil
}

// Chained is the chain the service holds once it has staged the batch h:
// it ends at h's last event and is named by h's digest, which covers the
// digest of the chain before it.
func (h Header) Chained() Staged {
	return Staged{Through: h.Cursor, Digest: h.Digest()}
}

// AgainstChain is the service's check of a batch's header before it
// stages it, as Against is for a snapshot. replay is true when h is
// exactly the batch the chain already ends with: the service answers as
// it did then and stages nothing.
//
// A batch follows the chain the service holds, or follows none: the
// worker then starts again from the first event after applied, and the
// service drops the chain it held.
func (h Header) AgainstChain(want Enrolment, challenge string, applied Applied, staged Staged) (replay bool, err error) {
	switch {
	case h.Op != OpStage:
		return false, fmt.Errorf("inventory: the upload is a %s, not a %s", h.Op, OpStage)
	case h.Enrolment != want:
		return false, ErrEnrolment
	case h.Applied != applied:
		return false, fmt.Errorf("%w: it follows snapshot %d, the service has applied %d", ErrPredecessor, h.Applied.Seq, applied.Seq)
	case h.Chained() == staged:
		return true, nil
	case h.Staged != staged && h.Staged != (Staged{}):
		return false, fmt.Errorf("%w: it follows a chain the service does not hold", ErrPredecessor)
	case challenge == "" || h.Challenge != challenge:
		return false, ErrChallenge
	}
	return false, nil
}

// StageOutcome is the worker's reading of what the service holds, from
// a Settlement or from the answer to a cursor read, after it sent the
// batch h. staged is true only when the service's chain ends with
// exactly h: the worker sends the next batch, or a snapshot, after it.
// False with a nil error says the chain is still the one h followed: the
// worker sends h again. ErrDiverged says neither: the worker starts
// again from the first event after applied, following no chain.
//
// Whatever it returns, the worker forgets no event: only Outcome says
// when it may.
func (h Header) StageOutcome(applied Applied, staged Staged) (ok bool, err error) {
	if err = applied.validate(); err != nil {
		return false, err
	}
	if err = staged.validate(applied); err != nil {
		return false, err
	}
	switch {
	case applied != h.Applied:
		return false, fmt.Errorf("%w: snapshot %d", ErrDiverged, applied.Seq)
	case staged == h.Chained():
		return true, nil
	case staged == h.Staged:
		return false, nil
	}
	return false, fmt.Errorf("%w: a chain through event %d", ErrDiverged, staged.Through)
}
