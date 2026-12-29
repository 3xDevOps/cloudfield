// Package deliveryv1 records the part of a session's resource reservation
// that a worker delivered. A record cannot authorize execution.
package deliveryv1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
	usagev1 "github.com/cloudfield-ai/cloudfield/wire/usage/v1"
)

const Version = 1

// Interval includes StartNS and excludes EndNS, in Unix nanoseconds.
type Interval struct {
	StartNS int64 `json:"start_ns"`
	EndNS   int64 `json:"end_ns"`
}

func (i Interval) contains(other Interval) bool {
	return i.StartNS <= other.StartNS && other.StartNS < other.EndNS && other.EndNS <= i.EndNS
}

// Scope comes from the verified placement, reservation and budget. Each
// helper has its own Session and Stream even when it shares a VM.
type Scope struct {
	usagev1.Scope
	Authority            string   `json:"authority"`
	Cluster              string   `json:"cluster"`
	Stream               string   `json:"stream"`
	VM                   string   `json:"vm"`
	Parent               string   `json:"parent,omitempty"`
	ControllerGeneration int64    `json:"controller_generation"`
	OwnerEpoch           int64    `json:"owner_epoch"`
	Reservation          string   `json:"reservation"`
	BudgetGrant          string   `json:"budget_grant"`
	BudgetEpoch          int64    `json:"budget_epoch"`
	NotAfterNS           int64    `json:"not_after_ns"`
	Granted              Interval `json:"granted"`
	FirstSequence        int64    `json:"first_sequence"`
	LastSequence         int64    `json:"last_sequence"`
	UsageSHA256          string   `json:"usage_sha256,omitempty"`
}

// Record finalizes all of Covered. An omitted Delivered reports no
// execution. A missing record leaves coverage incomplete.
type Record struct {
	Version int `json:"v"`
	Scope
	Sequence  int64     `json:"sequence"`
	Mode      string    `json:"mode"`
	Covered   Interval  `json:"covered"`
	Delivered *Interval `json:"delivered,omitempty"`
	Previous  string    `json:"previous"`
}

// Head follows one session across worker changes. For a new stream set
// only WatermarkNS, to the expected start of coverage.
type Head struct {
	Scope
	Sequence    int64
	WatermarkNS int64
	Digest      string
}

// ErrReplay means the last accepted envelope was delivered again.
var ErrReplay = errors.New("delivery: already accepted")

var digest = regexp.MustCompile("^[0-9a-f]{64}$")

func (r Record) validate() error {
	if r.Version != Version {
		return fmt.Errorf("delivery: unsupported version %d", r.Version)
	}
	if err := r.ValidatePlacement(); err != nil {
		return err
	}
	switch {
	case r.Authority == "" || r.Cluster == "" || r.Stream == "" || r.VM == "" || r.Parent == r.Session:
		return errors.New("delivery: invalid session identity")
	case r.LimitsSeq == 0 || r.ControllerGeneration < 1 || r.OwnerEpoch < 1 || r.BudgetEpoch < 1 || r.Reservation == "" || r.BudgetGrant == "":
		return errors.New("delivery: incomplete reservation")
	case (r.Delivered == nil && r.Mode != "idle") || (r.Delivered != nil && r.Mode != "standard"):
		return errors.New("delivery: mode does not match execution")
	case r.Granted.StartNS <= 0 || r.Granted.EndNS > r.NotAfterNS || !r.Granted.contains(r.Covered):
		return errors.New("delivery: coverage outside reservation")
	case r.Delivered != nil && !r.Covered.contains(*r.Delivered):
		return errors.New("delivery: execution outside coverage")
	case r.UsageSHA256 != "" && !digest.MatchString(r.UsageSHA256):
		return errors.New("delivery: invalid usage digest")
	case r.FirstSequence < 1 || r.Sequence < r.FirstSequence || r.Sequence > r.LastSequence ||
		(r.Sequence == r.FirstSequence) != (r.Covered.StartNS == r.Granted.StartNS) ||
		(r.Sequence == r.LastSequence) != (r.Covered.EndNS == r.Granted.EndNS):
		return errors.New("delivery: sequence does not match reservation window")
	case (r.Sequence == 1 && r.Previous != "") || (r.Sequence > 1 && !digest.MatchString(r.Previous)):
		return errors.New("delivery: invalid sequence or previous digest")
	}
	return nil
}

func Sign(key ed25519.PrivateKey, r Record) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("delivery: %w", err)
	}
	return signed.Seal(key, signed.DeliveryRecord, body)
}

// Verify checks a worker's observation against independently established
// authority for this interval. Commit the envelope and new head together
// only if the stored head still equals prior.
func Verify(doc string, key ed25519.PublicKey, want Scope, prior Head, now time.Time) (Record, Head, error) {
	body, err := signed.Open(doc, signed.DeliveryRecord, key)
	if err != nil {
		return Record{}, Head{}, err
	}
	var r Record
	if err = signed.Decode(body, &r); err != nil {
		return Record{}, Head{}, err
	}
	if err = r.validate(); err != nil {
		return Record{}, Head{}, err
	}
	if r.Scope != want {
		return Record{}, Head{}, errors.New("delivery: unexpected placement or reservation")
	}
	if time.Unix(0, r.Covered.EndNS).After(now.Add(signed.ClockTolerance)) {
		return Record{}, Head{}, errors.New("delivery: coverage ends in the future")
	}
	sum := sha256.Sum256([]byte(doc))
	id := hex.EncodeToString(sum[:])
	if r.Sequence == prior.Sequence && id == prior.Digest {
		return Record{}, Head{}, ErrReplay
	}
	if r.Sequence != prior.Sequence+1 || r.Previous != prior.Digest || r.Covered.StartNS != prior.WatermarkNS {
		return Record{}, Head{}, errors.New("delivery: record does not continue coverage")
	}
	if prior.Sequence > 0 {
		switch {
		case r.Authority != prior.Authority || r.Cluster != prior.Cluster || r.Team != prior.Team ||
			r.Stream != prior.Stream || r.Session != prior.Session:
			return Record{}, Head{}, errors.New("delivery: different session stream")
		case r.ControllerGeneration < prior.ControllerGeneration || r.OwnerEpoch < prior.OwnerEpoch ||
			r.BudgetEpoch < prior.BudgetEpoch || r.LimitsSeq < prior.LimitsSeq:
			return Record{}, Head{}, errors.New("delivery: stale revision")
		case r.OwnerEpoch == prior.OwnerEpoch && (r.Worker != prior.Worker || r.VM != prior.VM || r.Attempt != prior.Attempt):
			return Record{}, Head{}, errors.New("delivery: placement changed without a new owner epoch")
		case r.OwnerEpoch != prior.OwnerEpoch && (r.BudgetGrant == prior.BudgetGrant || r.Reservation == prior.Reservation):
			return Record{}, Head{}, errors.New("delivery: new owner needs its own reservation and allowance")
		}
		// A committed move at the watermark leaves the old worker
		// no interval to report. The new grant must start there.
		if prior.Sequence == prior.LastSequence || r.OwnerEpoch > prior.OwnerEpoch {
			if r.Sequence != r.FirstSequence {
				return Record{}, Head{}, errors.New("delivery: missing start of reservation window")
			}
		} else {
			// The trusted reservation may revise its unreported tail.
			// It cannot extend the grant or change the accepted prefix.
			if r.Granted.EndNS > prior.Granted.EndNS {
				return Record{}, Head{}, errors.New("delivery: reservation extended")
			}
			prior.Granted.EndNS = r.Granted.EndNS
			prior.LastSequence = r.LastSequence
			prior.UsageSHA256 = r.UsageSHA256
			if r.Scope != prior.Scope {
				return Record{}, Head{}, errors.New("delivery: incomplete reservation window")
			}
		}
	}
	return r, Head{Scope: r.Scope, Sequence: r.Sequence, WatermarkNS: r.Covered.EndNS, Digest: id}, nil
}
