// Package usagev1 signs and verifies one worker's state intervals for a
// session attempt. Each interval links to the previous signed envelope.
package usagev1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	Version    = 1
	MinVersion = 1
)

// Scope comes from the worker's verified placement and the limits in force.
type Scope struct {
	Worker    string `json:"worker"`
	Team      string `json:"team"`
	Session   string `json:"session"`
	Attempt   int64  `json:"attempt"`
	Class     string `json:"class"`
	GrantID   string `json:"grant_id,omitempty"`
	LeaseID   string `json:"lease_id,omitempty"`
	LimitsSeq int64  `json:"limits_seq"`
}

// Record covers [Start, End). DiskBytes, when measured, is the session's
// disk footprint at End. A missing reading differs from a measured zero.
type Record struct {
	Version int `json:"v"`
	Scope
	State     string      `json:"state"`
	Start     signed.Time `json:"start"`
	End       signed.Time `json:"end"`
	DiskBytes *uint64     `json:"disk_bytes,omitempty"`
	Previous  string      `json:"previous"`
}

// Head is the last accepted envelope's SHA-256 and interval end. The zero
// value starts one chain per worker, team, session and attempt.
type Head struct {
	Digest string
	End    time.Time
}

// ValidatePlacement checks the placement fields shared by usage and delivery records.
func (s Scope) ValidatePlacement() error {
	switch {
	case s.Worker == "" || s.Team == "" || s.Session == "" || s.Attempt < 1 || s.Class == "":
		return errors.New("usage: incomplete placement")
	case (s.GrantID == "") == (s.LeaseID == ""):
		return errors.New("usage: expected exactly one grant or lease id")
	case s.LimitsSeq < 0:
		return errors.New("usage: negative limits sequence")
	}
	return nil
}

func (r Record) validate() error {
	if r.Version < MinVersion || r.Version > Version {
		return fmt.Errorf("usage: unsupported version %d", r.Version)
	}
	if err := r.Scope.ValidatePlacement(); err != nil {
		return err
	}
	switch {
	case r.State != "awake" && r.State != "paused" && r.State != "stopped":
		return errors.New("usage: unknown state")
	case r.Start.IsZero() || !r.Start.Before(r.End.Time) || r.Start.Nanosecond() != 0 || r.End.Nanosecond() != 0 ||
		r.Start.UTC().Year() < 1 || r.End.UTC().Year() > 9999:
		return errors.New("usage: expected a positive interval in whole UTC seconds")
	}
	if r.Previous != "" {
		digest, err := hex.DecodeString(r.Previous)
		if err != nil || len(digest) != sha256.Size || r.Previous != strings.ToLower(r.Previous) {
			return errors.New("usage: previous must be a lowercase SHA-256 digest")
		}
	}
	return nil
}

// Sign signs r with the worker's certified key.
func Sign(key ed25519.PrivateKey, r Record) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("usage: %w", err)
	}
	return signed.Seal(key, signed.UsageRecord, body)
}

// Verify checks doc against the certified key and scope the reader trusts.
// Persist the returned head together with the record before accepting the next.
func Verify(doc string, key ed25519.PublicKey, want Scope, head Head) (Record, Head, error) {
	body, err := signed.Open(doc, signed.UsageRecord, key)
	if err != nil {
		return Record{}, Head{}, fmt.Errorf("usage: %w", err)
	}
	var r Record
	if err := signed.Decode(body, &r); err != nil {
		return Record{}, Head{}, fmt.Errorf("usage: %w", err)
	}
	if err := r.validate(); err != nil {
		return Record{}, Head{}, err
	}
	if r.Scope != want {
		return Record{}, Head{}, errors.New("usage: record does not match placement and limits")
	}
	if r.Previous != head.Digest || (head.Digest == "") != head.End.IsZero() || r.Start.Before(head.End) {
		return Record{}, Head{}, errors.New("usage: record does not extend the chain")
	}
	sum := sha256.Sum256([]byte(doc))
	return r, Head{Digest: hex.EncodeToString(sum[:]), End: r.End.Time}, nil
}
