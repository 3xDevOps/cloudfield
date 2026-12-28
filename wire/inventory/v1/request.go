package inventoryv1

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// What a request asks for.
const (
	// OpCursor reads what the service has applied and staged. It changes
	// nothing.
	OpCursor = "cursor"
	// OpChallenge asks for a challenge to capture under.
	OpChallenge = "challenge"
)

// What a challenge is for, and the operation of the proofs made under it.
const (
	OpSnapshot = "snapshot"
	OpStage    = "stage"
)

// Request is the payload of a worker-inventory-request, signed with the
// worker's key.
type Request struct {
	Version int `json:"v"`
	// Op is OpCursor or OpChallenge.
	Op string `json:"op"`
	// For is OpSnapshot or OpStage on a challenge and empty on a cursor
	// read: a challenge serves the one operation it was asked for.
	For string `json:"for"`
	Enrolment
	// Nonce is fresh for each request the worker makes. A request sent
	// again byte for byte is the same request: it gets the same answer
	// and starts no new deadline.
	Nonce    string      `json:"nonce"`
	IssuedAt signed.Time `json:"issued_at"`
}

func (r Request) validate() error {
	switch {
	case r.Version != Version:
		return fmt.Errorf("inventory request: version %d, this side reads %d", r.Version, Version)
	case r.Op == OpCursor && r.For != "":
		return errors.New("inventory request: a cursor read is for nothing")
	case r.Op == OpChallenge && r.For != OpSnapshot && r.For != OpStage:
		return fmt.Errorf("inventory request: a challenge is for a %s or a %s", OpSnapshot, OpStage)
	case r.Op != OpCursor && r.Op != OpChallenge:
		return fmt.Errorf("inventory request: the operation is %s or %s", OpCursor, OpChallenge)
	case !isNonce(r.Nonce):
		return fmt.Errorf("inventory request: a nonce is %d bytes in unpadded base64url", NonceBytes)
	case r.IssuedAt.IsZero():
		return errors.New("inventory request: issued_at is set")
	}
	if err := r.Enrolment.validate(); err != nil {
		return fmt.Errorf("inventory request: %w", err)
	}
	return nil
}

// SignRequest returns r in its envelope, signed with the worker's key.
func SignRequest(key ed25519.PrivateKey, r Request) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("inventory request: %w", err)
	}
	return signed.Seal(key, signed.WorkerInventoryRequest, payload)
}

// OpenRequest returns the request in doc when key, the enrolled worker's,
// signed it. It says nothing of whether the request is the worker's own
// or in time: Check does.
func OpenRequest(doc string, key ed25519.PublicKey) (Request, error) {
	payload, err := signed.Open(doc, signed.WorkerInventoryRequest, key)
	if err != nil {
		return Request{}, fmt.Errorf("inventory request: %w", err)
	}
	var r Request
	if err = signed.Decode(payload, &r); err != nil {
		return Request{}, fmt.Errorf("inventory request: %w", err)
	}
	if err = r.validate(); err != nil {
		return Request{}, err
	}
	return r, nil
}

// Check refuses a request that is not op from the worker enrolled as
// want, or whose issued_at is further than the clock tolerance from now.
func (r Request) Check(want Enrolment, op string, now time.Time) error {
	switch {
	case r.Enrolment != want:
		return errors.New("inventory request: it is not from this enrolment")
	case r.Op != op:
		return fmt.Errorf("inventory request: it asks for a %s, not a %s", r.Op, op)
	case now.Before(r.IssuedAt.Add(-signed.ClockTolerance)):
		return errors.New("inventory request: it is not yet valid on this machine's clock")
	case now.After(r.IssuedAt.Add(signed.ClockTolerance)):
		return errors.New("inventory request: it has expired")
	}
	return nil
}

// RequestBody is what a worker posts: the id that names the key to check
// the request with, beside the request.
type RequestBody struct {
	WorkerID string `json:"worker_id"`
	Request  string `json:"request"`
}

// Reply answers a request. It is not signed.
type Reply struct {
	// Nonce is the request's.
	Nonce string `json:"nonce"`
	// Challenge is set on the answer to a challenge and empty on a cursor
	// read. The service made it for this enrolment and the Applied beside
	// it, and counts its deadline from when it first issued it.
	Challenge string  `json:"challenge"`
	Applied   Applied `json:"applied"`
	Staged    Staged  `json:"staged"`
}

// Check refuses a reply that does not answer r.
func (p Reply) Check(r Request) error {
	switch {
	case p.Nonce != r.Nonce:
		return errors.New("inventory reply: it answers another request")
	case r.Op == OpCursor && p.Challenge != "":
		return errors.New("inventory reply: a cursor read gets no challenge")
	case r.Op == OpChallenge && !isNonce(p.Challenge):
		return fmt.Errorf("inventory reply: a challenge is %d bytes in unpadded base64url", NonceBytes)
	}
	if err := p.Applied.validate(); err != nil {
		return err
	}
	return p.Staged.validate(p.Applied)
}
