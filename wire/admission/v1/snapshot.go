// Package admissionv1 is version 1 of what a team's controller reads of
// the workers assigned to it: one signed snapshot of the team's
// assignments and of what is denied to it, and the two requests that read
// the snapshot and wait for it to change. docs/controller-snapshot.md
// describes it.
package admissionv1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Life is the longest a snapshot lasts.
const Life = 24 * time.Hour

// The statuses of a snapshot.
const (
	// StatusCurrent is a snapshot with the team's whole view: Revision,
	// Issuance and Workers.
	StatusCurrent = "current"
	// StatusSuperseded is a snapshot that says only that no view below
	// MinRevision may be used. It assigns nothing.
	StatusSuperseded = "superseded"
)

// The actions of a worker's row.
const (
	ActionAssign   = "assign"
	ActionWithdraw = "withdraw"
)

// Scope is the controller a snapshot is for: the team it speaks for, the
// key it proves on every connection and the epoch of its team certificate.
type Scope struct {
	Operator string `json:"operator"`
	Cell     string `json:"cell"`
	Team     string `json:"team"`
	// ControllerKey is the controller's Ed25519 public key in unpadded
	// base64url.
	ControllerKey string `json:"controller_key"`
	Epoch         int64  `json:"epoch"`
}

// Worker is one worker's latest order for the team. ResidentOnly is set
// only on a withdrawal, and lets the worker keep a link for what it
// already runs.
type Worker struct {
	Worker string `json:"worker"`
	Action string `json:"action"`
	// Epoch and Seq are those of the serve order, and Ref the SHA-256 of
	// its signed envelope in lowercase hex.
	Epoch        int64  `json:"epoch"`
	Seq          int64  `json:"seq"`
	Ref          string `json:"ref"`
	ResidentOnly bool   `json:"resident_only"`
}

// Snapshot is the payload of a controller-snapshot: everything one
// controller may know of its team's workers at one committed state. Its
// restrictions are cumulative. The reference controller rejects a snapshot
// that omits a prior denial and keeps both old and new denials.
type Snapshot struct {
	Scope Scope `json:"scope"`
	// Generation is the generation of whoever issued the snapshot, and
	// Cursor names the committed state it was read at: 32 bytes in
	// lowercase hex, new at every change the scope can see.
	Generation int64  `json:"generation"`
	Cursor     string `json:"cursor"`
	// Seq grows with every snapshot issued to the scope. Two snapshots of
	// one Seq are the same bytes.
	Seq      int64       `json:"seq"`
	IssuedAt signed.Time `json:"issued_at"`
	NotAfter signed.Time `json:"not_after"`
	// The three digests are SHA256 of the key certificate, the floor and
	// the team certificate that travel beside the snapshot.
	KeyCertificateSHA256  string `json:"key_certificate_sha256"`
	FloorSHA256           string `json:"floor_sha256"`
	TeamCertificateSHA256 string `json:"team_certificate_sha256"`
	// TeamDenied and ControllerDenied deny the team, or this controller,
	// every worker. DeniedWorkers are the workers denied to it, in
	// ascending order, each once: an empty list, never none.
	TeamDenied       bool     `json:"team_denied"`
	ControllerDenied bool     `json:"controller_denied"`
	DeniedWorkers    []string `json:"denied_workers"`
	Status           string   `json:"status"`
	// Revision, Issuance and Workers come with StatusCurrent alone.
	// Workers is every worker with an order for the team, in ascending
	// order of name, each once: an empty list when there is none.
	Revision int64    `json:"revision,omitempty"`
	Issuance int64    `json:"issuance,omitempty"`
	Workers  []Worker `json:"workers,omitzero"`
	// MinRevision comes with StatusSuperseded alone.
	MinRevision int64 `json:"min_revision,omitempty"`
}

// SHA256 is the SHA-256 of a signed envelope, exactly as it travelled, in
// lowercase hex.
func SHA256(doc string) string {
	sum := sha256.Sum256([]byte(doc))
	return hex.EncodeToString(sum[:])
}

func digest(s string) bool {
	if len(s) != hex.EncodedLen(sha256.Size) {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (s Snapshot) validate() error {
	switch {
	case s.Scope.Operator == "" || s.Scope.Cell == "" || s.Scope.Team == "" || s.Scope.ControllerKey == "" || s.Scope.Epoch < 1:
		return errors.New("controller snapshot: the scope names an operator, a cell, a team, a controller key and an epoch from 1")
	case s.Generation < 1 || s.Seq < 1:
		return errors.New("controller snapshot: generation and seq start at 1")
	case !digest(s.Cursor) || !digest(s.KeyCertificateSHA256) || !digest(s.FloorSHA256) || !digest(s.TeamCertificateSHA256):
		return errors.New("controller snapshot: the cursor and the three digests are each 32 bytes in lowercase hex")
	case s.IssuedAt.IsZero() || !s.NotAfter.After(s.IssuedAt.Time) || s.NotAfter.Sub(s.IssuedAt.Time) > Life:
		return fmt.Errorf("controller snapshot: it lasts from issued_at to at most %s later", Life)
	case s.DeniedWorkers == nil:
		return errors.New("controller snapshot: denied_workers is a list")
	}
	for i, w := range s.DeniedWorkers {
		if w == "" || i > 0 && s.DeniedWorkers[i-1] >= w {
			return errors.New("controller snapshot: the denied workers are in ascending order, each once")
		}
	}
	switch s.Status {
	case StatusSuperseded:
		if s.MinRevision < 1 || s.Revision != 0 || s.Issuance != 0 || s.Workers != nil {
			return errors.New("controller snapshot: a superseded snapshot holds a min_revision from 1 and no view")
		}
		return nil
	case StatusCurrent:
		if s.Revision < 1 || s.Issuance < 1 || s.Workers == nil || s.MinRevision != 0 {
			return errors.New("controller snapshot: a current snapshot holds a revision and an issuance from 1, a list of workers and no min_revision")
		}
	default:
		return fmt.Errorf("controller snapshot: status %q", s.Status)
	}
	for i, w := range s.Workers {
		switch {
		case w.Worker == "" || i > 0 && s.Workers[i-1].Worker >= w.Worker:
			return errors.New("controller snapshot: the workers are in ascending order of name, each once")
		case w.Action != ActionAssign && w.Action != ActionWithdraw:
			return fmt.Errorf("controller snapshot: worker %s has action %q", w.Worker, w.Action)
		case w.Epoch < 1 || w.Seq < 1 || !digest(w.Ref):
			return fmt.Errorf("controller snapshot: worker %s's order has an epoch and a seq from 1 and a reference of 32 bytes in lowercase hex", w.Worker)
		case w.ResidentOnly && w.Action != ActionWithdraw:
			return fmt.Errorf("controller snapshot: worker %s is assigned and kept for residents only", w.Worker)
		}
	}
	return nil
}

// Open returns the snapshot in doc when key signed it. The signature is
// checked before the payload is parsed. Open says nothing of whom the
// snapshot is for, of when, or of the documents beside it: the reader
// checks the scope it pinned, its own clock and Bound.
func Open(doc string, key ed25519.PublicKey) (Snapshot, error) {
	payload, err := signed.Open(doc, signed.ControllerSnapshot, key)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err = signed.Decode(payload, &s); err != nil {
		return Snapshot{}, fmt.Errorf("controller snapshot: %w", err)
	}
	if err = s.validate(); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Bound reports whether the three envelopes are the ones s was issued
// beside.
func (s Snapshot) Bound(keyCertificate, floor, teamCertificate string) bool {
	return s.KeyCertificateSHA256 == SHA256(keyCertificate) && s.FloorSHA256 == SHA256(floor) && s.TeamCertificateSHA256 == SHA256(teamCertificate)
}
