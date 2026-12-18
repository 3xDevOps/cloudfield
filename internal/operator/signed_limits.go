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
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
)

// SignedLimits serializes delivery over multiple links. A stale document
// never falls back to potentially higher local limits.
type SignedLimits struct {
	mu                   sync.RWMutex
	operator, team, path string
	current              limitsv1.Document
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
		s.current, err = limitsv1.Verify(key, operator, team, s.token, now)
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
		if s.current.MinReader > limitsv1.Version {
			return false, true
		}
		return s.current.Hold != nil, false
	}
	return s, nil
}

func (s *SignedLimits) Apply(key ed25519.PublicKey, token string, now time.Time) error {
	doc, err := limitsv1.Verify(key, s.operator, s.team, token, now)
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
