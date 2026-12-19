package operator

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/provision"
)

// WithProvisioning restores signed limits before the scheduler can accept
// a start. A file that only provisions an owner needs no limits certificate.
func (p *Policy) WithProvisioning(path, dataDir string, now time.Time) (*Policy, error) {
	if path == "" {
		return p, nil
	}
	f, err := provision.Read(path)
	if err != nil {
		return nil, err
	}
	cache := filepath.Join(dataDir, "limits.last")
	if f.LimitsDocument == "" {
		if _, statErr := os.Stat(cache); errors.Is(statErr, os.ErrNotExist) {
			return p, nil
		} else if statErr != nil {
			return nil, statErr
		}
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("unsupported provisioning file version %d", f.Version)
	}
	anchor, err := provision.ParseKey(f.Anchor)
	if err != nil {
		return nil, fmt.Errorf("limits anchor: %w", err)
	}
	key, err := limitsKey(f, anchor, now)
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = &Policy{}
	}
	s, err := p.BindSignedLimits(f.Operator, f.TeamID, cache, key, now)
	if err != nil {
		return nil, err
	}
	if f.LimitsDocument != "" {
		if err := s.Apply(key, f.LimitsDocument, now); err != nil && s.current.Seq == 0 {
			return nil, err
		}
	}
	p.reloadSigned = func() error {
		next, err := provision.Read(path)
		if err != nil {
			return err
		}
		if next.Version != f.Version || next.Anchor != f.Anchor || next.Operator != f.Operator || next.TeamID != f.TeamID {
			return errors.New("signed limits provisioning scope changed")
		}
		if next.LimitsDocument == "" {
			return errors.New("signed limits document missing")
		}
		now := time.Now()
		key, err := limitsKey(next, anchor, now)
		if err != nil {
			return err
		}
		return s.Apply(key, next.LimitsDocument, now)
	}
	return p, nil
}

// The limits key is global. A certificate for just this cell cannot
// authorize a team-wide limit.
func limitsKey(f provision.File, anchor ed25519.PublicKey, now time.Time) (ed25519.PublicKey, error) {
	f.CellID = ""
	return f.Key(anchor, provision.PurposeLimits, now)
}
