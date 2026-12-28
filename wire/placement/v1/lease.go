package placementv1

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// LeaseLife is the longest a lease lasts.
const LeaseLife = 12 * time.Hour

// LeaseWorker is one machine a lease names and the most of the team's
// resident sandboxes of the lease's class it may hold.
type LeaseWorker struct {
	Worker    string `json:"worker"`
	Residents int64  `json:"residents"`
}

// Lease is the payload of a placement lease: the signed document under
// which a team's controller creates on the named workers while it cannot
// reach whoever grants placements. A lease creates nothing by itself:
// each create under it carries a Statement.
type Lease struct {
	Version int `json:"v"`
	// KeyID names the signing key: KeyID of its public half.
	KeyID string `json:"key_id"`
	// Cell is empty where there are no cells.
	Cell string `json:"cell"`
	Team string `json:"team"`
	// Epoch is the epoch of the team's controller. A lease is void at any
	// other.
	Epoch int64  `json:"epoch"`
	Class string `json:"class"`
	// Workers are in ascending order of id, each once.
	Workers []LeaseWorker `json:"workers"`
	// Seq grows with each lease a signer issues a team at an epoch. A
	// worker counts against the lease with the highest it has seen.
	Seq      int64       `json:"seq"`
	IssuedAt signed.Time `json:"issued_at"`
	NotAfter signed.Time `json:"not_after"`
}

func (l Lease) validate() error {
	switch {
	case l.Version < MinVersion:
		return fmt.Errorf("placement lease: version %d is older than %d", l.Version, MinVersion)
	case l.Version > Version:
		return fmt.Errorf("placement lease: version %d is newer than %d", l.Version, Version)
	case l.Team == "" || l.Class == "":
		return errors.New("placement lease: team and class are both set")
	case l.Epoch < 1 || l.Seq < 1:
		return errors.New("placement lease: epoch and seq start at 1")
	case len(l.Workers) < 2:
		return errors.New("placement lease: it names at least two machines")
	case l.IssuedAt.IsZero() || !l.NotAfter.After(l.IssuedAt.Time) || l.NotAfter.Sub(l.IssuedAt.Time) > LeaseLife:
		return fmt.Errorf("placement lease: it lasts from issued_at to at most %s later", LeaseLife)
	}
	for i, w := range l.Workers {
		switch {
		case w.Worker == "" || w.Residents < 1:
			return errors.New("placement lease: each machine has an id and a cap of at least 1")
		case i > 0 && l.Workers[i-1].Worker >= w.Worker:
			return errors.New("placement lease: the machines are in ascending order of id, each once")
		}
	}
	return nil
}

// SignLease returns l in its envelope, signed with key. It sets l's key
// id.
func SignLease(key ed25519.PrivateKey, l Lease) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", errors.New("placement lease: the key is not an Ed25519 private key")
	}
	l.KeyID = KeyID(key.Public().(ed25519.PublicKey))
	if err := l.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(l)
	if err != nil {
		return "", fmt.Errorf("placement lease: %w", err)
	}
	return signed.Seal(key, signed.PlacementLease, payload)
}

// OpenLease returns the lease in doc when one of keys signed it. The
// signature is checked before the payload is parsed. OpenLease says
// nothing of whom the lease is for or when: Check does.
func OpenLease(doc string, keys ...ed25519.PublicKey) (Lease, error) {
	for _, key := range keys {
		payload, err := signed.Open(doc, signed.PlacementLease, key)
		if err != nil {
			continue
		}
		var l Lease
		if err = signed.Decode(payload, &l); err != nil {
			return Lease{}, fmt.Errorf("placement lease: %w", err)
		}
		if l.KeyID != KeyID(key) {
			return Lease{}, errors.New("placement lease: the key id is not the signing key's")
		}
		if err = l.validate(); err != nil {
			return Lease{}, err
		}
		return l, nil
	}
	return Lease{}, errors.New("placement lease: no key this machine trusts for placement signed it")
}

// Holder is the worker a lease is presented to, as the worker itself
// knows it, with the team and epoch of the link the create came on and
// the class asked for.
type Holder struct {
	Cell, Worker, Team string
	// Epoch is the epoch of the link's team certificate.
	Epoch int64
	Class string
}

// Check refuses a lease that does not cover h at now, and otherwise
// returns the cap on the team's resident sandboxes of the class on h's
// machine. It does not know which seq the worker has seen, nor how many
// sandboxes the team has there: the worker's journal does.
func (l Lease) Check(h Holder, now time.Time) (residents int64, err error) {
	switch {
	case l.Cell != h.Cell:
		return 0, errors.New("placement lease: it is for another cell")
	case l.Team != h.Team:
		return 0, errors.New("placement lease: it is for another team")
	case l.Epoch != h.Epoch:
		return 0, fmt.Errorf("placement lease: it is at epoch %d and the link at %d", l.Epoch, h.Epoch)
	case l.Class != h.Class:
		return 0, errors.New("placement lease: it is for another class")
	case now.Before(l.IssuedAt.Add(-signed.ClockTolerance)):
		return 0, errors.New("placement lease: it is not yet valid on this machine's clock")
	case now.After(l.NotAfter.Add(signed.ClockTolerance)):
		return 0, errors.New("placement lease: it has expired")
	}
	for _, w := range l.Workers {
		if w.Worker == h.Worker {
			return w.Residents, nil
		}
	}
	return 0, errors.New("placement lease: it does not name this machine")
}
