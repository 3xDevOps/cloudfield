// Package placementv1 is the placement grant: the signed document that
// lets one worker create one generation of one thing for one team. A
// worker creates nothing without one, and uses each once.
package placementv1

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
)

// Version is the grant format this module writes and MinVersion the oldest
// it reads.
const (
	Version    = 1
	MinVersion = 1
)

// Life is the longest a grant gives to start its create.
const Life = 60 * time.Second

// KindBare is Grant.Kind for a bare VM.
const KindBare = "bare"

// Shape is the most a create under the grant may ask for.
type Shape struct {
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
}

// Grant is the payload. Every field is enforced: a reader refuses a grant
// that carries a field it does not know.
type Grant struct {
	Version int `json:"v"`
	// KeyID names the signing key: KeyID of its public half.
	KeyID string `json:"key_id"`
	// Cell is empty where there are no cells.
	Cell string `json:"cell"`
	// Worker is the one machine the grant is for, by the id its controller
	// gave it.
	Worker string `json:"worker"`
	Team   string `json:"team"`
	// Controller and Epoch are the controller the grant was issued to and
	// its epoch, which grows when a controller is restored or replaced.
	Controller string `json:"controller"`
	Epoch      int64  `json:"epoch"`
	// Session is the id of what is created: a session's, or a bare VM's.
	Session    string `json:"session"`
	Kind       string `json:"kind"`
	Class      string `json:"class"`
	Generation int64  `json:"generation"`
	// Labels are for display.
	Labels map[string]string `json:"labels,omitempty"`
	Shape  Shape             `json:"shape"`
	// EndBy is the latest time what is created may still exist on the
	// worker.
	EndBy signed.Time `json:"end_by"`
	// LimitsSeq is the seq of the limits the shape was checked against; 0
	// where the team has none.
	LimitsSeq int64 `json:"limits_seq"`
	// GrantID is unique among a signer's grants.
	GrantID string `json:"grant_id"`
	// IssuedAt and CreateBy are the window in which the create may start.
	IssuedAt signed.Time `json:"issued_at"`
	CreateBy signed.Time `json:"create_by"`
}

var grantID = regexp.MustCompile(`^[0-9a-z]{16,64}$`)

// KeyID is the name a grant gives the key with this public half.
func KeyID(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

func (g Grant) validate() error {
	switch {
	case g.Version < MinVersion:
		return fmt.Errorf("placement grant: version %d is older than %d", g.Version, MinVersion)
	case g.Version > Version:
		return fmt.Errorf("placement grant: version %d is newer than %d", g.Version, Version)
	case g.Worker == "" || g.Team == "" || g.Controller == "" || g.Session == "" || g.Kind == "":
		return errors.New("placement grant: worker, team, controller, session and kind are all set")
	case g.Epoch < 1 || g.Generation < 1:
		return errors.New("placement grant: epoch and generation start at 1")
	case g.Shape.CPUMillis < 1 || g.Shape.MemoryBytes < 1:
		return errors.New("placement grant: the shape has a CPU and a memory ceiling")
	case g.LimitsSeq < 0:
		return errors.New("placement grant: limits_seq is not negative")
	case !g.EndBy.After(g.IssuedAt.Time):
		return errors.New("placement grant: end_by is after issued_at")
	case !grantID.MatchString(g.GrantID):
		return errors.New("placement grant: a grant id is 16 to 64 of 0-9 and a-z")
	case g.CreateBy.Before(g.IssuedAt.Time) || g.CreateBy.Sub(g.IssuedAt.Time) > Life:
		return fmt.Errorf("placement grant: the window to start is from issued_at to at most %s later", Life)
	}
	return nil
}

// Sign returns g in its envelope, signed with key. It sets g's key id.
func Sign(key ed25519.PrivateKey, g Grant) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", errors.New("placement grant: the key is not an Ed25519 private key")
	}
	g.KeyID = KeyID(key.Public().(ed25519.PublicKey))
	if err := g.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(g)
	if err != nil {
		return "", fmt.Errorf("placement grant: %w", err)
	}
	return signed.Seal(key, signed.PlacementGrant, payload)
}

// Open returns the grant in doc when one of keys signed it. The signature
// is checked before the payload is parsed. Open says nothing of whom the
// grant is for or when: Check does.
func Open(doc string, keys ...ed25519.PublicKey) (Grant, error) {
	for _, key := range keys {
		payload, err := signed.Open(doc, signed.PlacementGrant, key)
		if err != nil {
			continue
		}
		var g Grant
		if err = signed.Decode(payload, &g); err != nil {
			return Grant{}, fmt.Errorf("placement grant: %w", err)
		}
		if g.KeyID != KeyID(key) {
			return Grant{}, errors.New("placement grant: the key id is not the signing key's")
		}
		if err = g.validate(); err != nil {
			return Grant{}, err
		}
		return g, nil
	}
	return Grant{}, errors.New("placement grant: no key this machine trusts for placement signed it")
}

// Create is what a worker is asked to create, as the worker itself knows
// it: who it is, the team and controller of the link the request came on,
// and the request.
type Create struct {
	Cell, Worker, Team, Controller string
	// MinEpoch is the highest epoch the worker has seen for the team.
	MinEpoch      int64
	Session, Kind string
	Class         string
	MinGeneration int64
	Shape         Shape
	// EndsAt is when what is created ends on the worker.
	EndsAt time.Time
}

// Check refuses a create the grant does not cover at now. It does not know
// whether the grant was used before: the worker's journal does.
func (g Grant) Check(c Create, now time.Time) error {
	switch {
	case g.Cell != c.Cell:
		return errors.New("placement grant: it is for another cell")
	case g.Worker != c.Worker:
		return errors.New("placement grant: it is for another machine")
	case g.Team != c.Team:
		return errors.New("placement grant: it is for another team")
	case g.Controller != c.Controller:
		return errors.New("placement grant: it was issued to another controller")
	case g.Epoch < c.MinEpoch:
		return fmt.Errorf("placement grant: epoch %d is below %d, the highest this machine has seen", g.Epoch, c.MinEpoch)
	case g.Session != c.Session || g.Kind != c.Kind || g.Class != c.Class:
		return errors.New("placement grant: it is for something else")
	case g.Generation < c.MinGeneration:
		return fmt.Errorf("placement grant: generation %d is below %d", g.Generation, c.MinGeneration)
	case c.Shape.CPUMillis > g.Shape.CPUMillis || c.Shape.MemoryBytes > g.Shape.MemoryBytes:
		return errors.New("placement grant: the shape asked for is over the grant's")
	case c.EndsAt.IsZero() || c.EndsAt.After(g.EndBy.Time):
		return errors.New("placement grant: what is asked for would outlive the grant's end time")
	case now.Before(g.IssuedAt.Add(-signed.ClockTolerance)):
		return errors.New("placement grant: it is not yet valid on this machine's clock")
	case now.After(g.CreateBy.Add(signed.ClockTolerance)):
		return errors.New("placement grant: it has expired")
	}
	return nil
}
