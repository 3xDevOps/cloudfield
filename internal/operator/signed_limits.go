package operator

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// SignedLimits serializes delivery over multiple links. A stale document
// never falls back to potentially higher local limits.
type SignedLimits struct {
	mu                   sync.RWMutex
	operator, team, path string
	anchor               ed25519.PublicKey
	current              limitsv1.Document
	token                string
}

// A restart can be the first time we see a new limits key. Check the
// previous document with its original certificates under the configured
// anchor, even if those certificates have since expired.
type savedLimits struct {
	Certificates []string
	Token        string
	AcceptedAt   time.Time
}

func (s *SignedLimits) verify(saved savedLimits) (limitsv1.Document, error) {
	f := provision.File{Operator: s.operator, KeyCertificates: saved.Certificates}
	key, err := f.Key(s.anchor, provision.PurposeLimits, saved.AcceptedAt)
	if err != nil {
		return limitsv1.Document{}, err
	}
	return limitsv1.Verify(key, s.operator, s.team, saved.Token, saved.AcceptedAt)
}

// BindSignedLimits attaches a team's signed source before the policy is served.
func (p *Policy) BindSignedLimits(operator, team, path string, anchor ed25519.PublicKey, now time.Time) (*SignedLimits, error) {
	if v := p.Current(); !teamID.MatchString(team) || v.TeamID != "" && team != v.TeamID {
		return nil, errors.New("signed limits team does not match the operator file")
	}
	s := &SignedLimits{operator: operator, team: team, path: path, anchor: anchor}
	data, err := os.ReadFile(path)
	if err == nil {
		var saved savedLimits
		if err = json.Unmarshal(data, &saved); err != nil {
			return nil, fmt.Errorf("read signed limits cache: %w", err)
		}
		s.current, err = s.verify(saved)
		if err != nil {
			return nil, fmt.Errorf("restore signed limits: %w", err)
		}
		if saved.AcceptedAt.After(now.Add(signed.ClockTolerance)) || s.current.Stale(saved.AcceptedAt) {
			return nil, errors.New("invalid signed limits acceptance time")
		}
		s.token = saved.Token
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

func (s *SignedLimits) Apply(certificates []string, token string, now time.Time) error {
	saved := savedLimits{Certificates: certificates, Token: token, AcceptedAt: now}
	doc, err := s.verify(saved)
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
	data, err := json.Marshal(saved)
	if err != nil {
		return fmt.Errorf("encode signed limits: %w", err)
	}
	if err := selfupdate.WriteFileAtomic(s.path, data); err != nil {
		return fmt.Errorf("persist signed limits: %w", err)
	}
	s.current, s.token = doc, token
	return nil
}
