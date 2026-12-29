package placementv1

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// What a statement is made under: the kind of the standing document that
// lets its team create on the worker at all.
const (
	UnderLease = string(signed.PlacementLease)
	UnderOrder = string(signed.ServeOrder)
)

// Statement is the payload of a create statement: a controller's own
// signed word that it creates one generation of one thing on one worker
// under a standing document. It stands where a grant would, and is used
// once, as a grant is.
type Statement struct {
	Version int `json:"v"`
	// Cell is empty where there are no cells.
	Cell   string `json:"cell"`
	Worker string `json:"worker"`
	Team   string `json:"team"`
	// Controller is the Ed25519 public key that signed the statement, in
	// unpadded base64url: the key of the controller's team certificate.
	Controller string `json:"controller"`
	// Epoch is the epoch of that certificate.
	Epoch int64 `json:"epoch"`
	// Under is UnderLease or UnderOrder, and Seq the seq of that lease or
	// serve order.
	Under      string `json:"under"`
	Seq        int64  `json:"seq"`
	Session    string `json:"session"`
	Kind       string `json:"kind"`
	Class      string `json:"class"`
	Generation int64  `json:"generation"`
	Shape      Shape  `json:"shape"`
	// EndBy is the latest time what is created may still exist on the
	// worker.
	EndBy signed.Time `json:"end_by"`
	// CreateID is unique among a team's grants and statements.
	CreateID string `json:"create_id"`
	// IssuedAt and CreateBy are the window in which the create may start.
	IssuedAt signed.Time `json:"issued_at"`
	CreateBy signed.Time `json:"create_by"`
}

// ControllerName is the name a statement and a grant give the controller
// that holds key on a certified link.
func ControllerName(key ed25519.PublicKey) string {
	return base64.RawURLEncoding.EncodeToString(key)
}

func (s Statement) validate() error {
	switch {
	case s.Version < MinVersion:
		return fmt.Errorf("create statement: version %d is older than %d", s.Version, MinVersion)
	case s.Version > Version:
		return fmt.Errorf("create statement: version %d is newer than %d", s.Version, Version)
	case s.Worker == "" || s.Team == "" || s.Session == "" || s.Kind == "":
		return errors.New("create statement: worker, team, session and kind are all set")
	case s.Under != UnderLease && s.Under != UnderOrder:
		return fmt.Errorf("create statement: it is under a %s or a %s", UnderLease, UnderOrder)
	case s.Epoch < 1 || s.Seq < 1 || s.Generation < 1:
		return errors.New("create statement: epoch, seq and generation start at 1")
	case s.Shape.CPUMillis < 1 || s.Shape.MemoryBytes < 1:
		return errors.New("create statement: the shape has a CPU and a memory ceiling")
	case !s.EndBy.After(s.IssuedAt.Time):
		return errors.New("create statement: end_by is after issued_at")
	case !grantID.MatchString(s.CreateID):
		return errors.New("create statement: a create id is 16 to 64 of 0-9 and a-z")
	case s.IssuedAt.IsZero() || s.CreateBy.Before(s.IssuedAt.Time) || s.CreateBy.Sub(s.IssuedAt.Time) > Life:
		return fmt.Errorf("create statement: the window to start is from issued_at to at most %s later", Life)
	}
	return nil
}

// SignStatement returns s in its envelope, signed with a controller's
// certified key. It sets s's controller to that key's name.
func SignStatement(key ed25519.PrivateKey, s Statement) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", errors.New("create statement: the key is not an Ed25519 private key")
	}
	s.Controller = ControllerName(key.Public().(ed25519.PublicKey))
	if err := s.validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("create statement: %w", err)
	}
	return signed.Seal(key, signed.LeaseCreate, payload)
}

// OpenStatement returns the statement in doc when controller signed it
// and it names that very key. The caller takes controller from the team
// certificate of the link the create came on, never from the request.
// OpenStatement says nothing of what the statement covers or when: Check
// does.
func OpenStatement(doc string, controller ed25519.PublicKey) (Statement, error) {
	payload, err := signed.Open(doc, signed.LeaseCreate, controller)
	if err != nil {
		return Statement{}, fmt.Errorf("create statement: %w", err)
	}
	var s Statement
	if err = signed.Decode(payload, &s); err != nil {
		return Statement{}, fmt.Errorf("create statement: %w", err)
	}
	if s.Controller != ControllerName(controller) {
		return Statement{}, errors.New("create statement: it does not name the key that signed it")
	}
	if err = s.validate(); err != nil {
		return Statement{}, err
	}
	return s, nil
}

// Check refuses a create the statement does not cover at now. under and
// seq are the standing document the worker holds for the team: the lease
// it counts against, or its serve order. Unlike a grant, a statement is
// at exactly c.MinEpoch, the epoch of the link's team certificate. Check
// does not know whether the create id was used before, nor whether the
// lease has room: the worker's journal does.
func (s Statement) Check(c Create, under string, seq int64, now time.Time) error {
	switch {
	case s.Cell != c.Cell:
		return errors.New("create statement: it is for another cell")
	case s.Worker != c.Worker:
		return errors.New("create statement: it is for another machine")
	case s.Team != c.Team:
		return errors.New("create statement: it is for another team")
	case s.Controller != c.Controller:
		return errors.New("create statement: another controller made it")
	case s.Epoch != c.MinEpoch:
		return fmt.Errorf("create statement: it is at epoch %d and the link at %d", s.Epoch, c.MinEpoch)
	case s.Under != under:
		return fmt.Errorf("create statement: it is under a %s, not a %s", s.Under, under)
	case s.Seq != seq:
		return fmt.Errorf("create statement: it is under seq %d, not %d", s.Seq, seq)
	case s.Session != c.Session || s.Kind != c.Kind || s.Class != c.Class:
		return errors.New("create statement: it is for something else")
	case s.Generation < c.MinGeneration:
		return fmt.Errorf("create statement: generation %d is below %d", s.Generation, c.MinGeneration)
	case c.Shape.CPUMillis > s.Shape.CPUMillis || c.Shape.MemoryBytes > s.Shape.MemoryBytes:
		return errors.New("create statement: the shape asked for is over the statement's")
	case c.EndsAt.IsZero() || c.EndsAt.After(s.EndBy.Time):
		return errors.New("create statement: what is asked for would outlive the statement's end time")
	case now.Before(s.IssuedAt.Add(-signed.ClockTolerance)):
		return errors.New("create statement: it is not yet valid on this machine's clock")
	case now.After(s.CreateBy.Add(signed.ClockTolerance)):
		return errors.New("create statement: it has expired")
	}
	return nil
}
