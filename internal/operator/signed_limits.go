package operator

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/signed"
)

type LimitsDocument struct {
	Version   int         `json:"version"`
	MinReader int         `json:"min_reader"`
	Operator  string      `json:"operator"`
	TeamID    string      `json:"team_id"`
	Seq       uint64      `json:"seq"`
	IssuedAt  time.Time   `json:"issued_at"`
	NotAfter  time.Time   `json:"not_after"`
	Limits    Limits      `json:"limits"`
	Hold      *LimitsHold `json:"hold,omitempty"`
}

type LimitsHold struct {
	ReasonCode string `json:"reason_code"`
}

const limitsSkew = 30 * time.Second

// VerifyLimits expects a key already trusted for the operator's limits.
// A stale document remains usable only as the last accepted state.
func VerifyLimits(key ed25519.PublicKey, operator, team, token string, now time.Time) (LimitsDocument, error) {
	var doc LimitsDocument
	if err := signed.Verify(key, "limits", token, &doc); err != nil {
		return LimitsDocument{}, err
	}
	switch {
	case operator == "" || doc.Operator != operator || !teamID.MatchString(team) || doc.TeamID != team:
		return LimitsDocument{}, errors.New("limits document for another operator or team")
	case doc.Version != 1 || doc.MinReader < 1 || doc.Seq == 0:
		return LimitsDocument{}, errors.New("invalid limits document version, minimum reader or sequence")
	case doc.IssuedAt.IsZero() || doc.IssuedAt.Location() != time.UTC || doc.NotAfter.Location() != time.UTC ||
		doc.IssuedAt.Nanosecond() != 0 || doc.NotAfter.Nanosecond() != 0 ||
		!doc.NotAfter.After(doc.IssuedAt) || doc.NotAfter.Sub(doc.IssuedAt) > 24*time.Hour:
		return LimitsDocument{}, errors.New("invalid limits document lifetime")
	case doc.IssuedAt.After(now.Add(limitsSkew)):
		return LimitsDocument{}, errors.New("limits document is not valid yet")
	case doc.Limits.AwakeSessions < 0 || doc.Limits.VCPUs < 0 || doc.Limits.MemoryBytes < 0 || doc.Limits.DiskBytes < 0:
		return LimitsDocument{}, errors.New("negative quantity in limits document")
	case doc.Hold != nil && !reason.MatchString(doc.Hold.ReasonCode):
		return LimitsDocument{}, errors.New("limits hold needs a reason code")
	}
	return doc, nil
}

func (d LimitsDocument) Stale(now time.Time) bool {
	return now.After(d.NotAfter.Add(limitsSkew))
}

// SignedLimits serializes delivery over multiple links. A stale document
// never falls back to potentially higher local limits.
type SignedLimits struct {
	mu                   sync.RWMutex
	operator, team, path string
	current              LimitsDocument
	token                string
}

// BindSignedLimits attaches a team's signed source before the policy is served.
func (p *Policy) BindSignedLimits(operator, team, path string, key ed25519.PublicKey, now time.Time) (*SignedLimits, error) {
	if v := p.Current(); !teamID.MatchString(team) || v.TeamID != "" && team != v.TeamID {
		return nil, errors.New("signed limits team does not match the operator file")
	}
	s := &SignedLimits{operator: operator, team: team, path: path}
	data, err := os.ReadFile(path)
	if err == nil {
		s.token = string(data)
		s.current, err = VerifyLimits(key, operator, team, s.token, now)
		if err != nil {
			return nil, fmt.Errorf("restore signed limits: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read signed limits: %w", err)
	}
	p.signed = s
	p.Verified = func() (Limits, bool) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.current.Limits, s.current.Seq != 0
	}
	p.VerifiedHold = func() (bool, bool) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.current.MinReader > 1 {
			return false, true
		}
		return s.current.Hold != nil, false
	}
	return s, nil
}

func (s *SignedLimits) Apply(key ed25519.PublicKey, token string, now time.Time) error {
	doc, err := VerifyLimits(key, s.operator, s.team, token, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if doc.Seq < s.current.Seq {
		return fmt.Errorf("limits sequence %d is older than %d", doc.Seq, s.current.Seq)
	}
	if doc.Seq == s.current.Seq {
		if !reflect.DeepEqual(doc, s.current) {
			return fmt.Errorf("conflicting limits at sequence %d", doc.Seq)
		}
		// The same document can be signed again when its key rotates.
		if token == s.token {
			return nil
		}
	}
	if doc.Stale(now) {
		return errors.New("cannot apply an expired limits document")
	}
	if err := selfupdate.WriteFileAtomic(s.path, []byte(token)); err != nil {
		return fmt.Errorf("persist signed limits: %w", err)
	}
	s.current, s.token = doc, token
	return nil
}
