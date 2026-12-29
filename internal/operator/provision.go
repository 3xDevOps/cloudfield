package operator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
)

// WithProvisioning restores signed limits before the scheduler can accept
// a start. A file that only provisions an owner needs no limits certificate.
func (p *Policy) WithProvisioning(path, dataDir string, now time.Time) (*Policy, error) {
	if path == "" {
		return p, nil
	}
	f, err := provision.Read(path)
	// Only a missing file can be treated as a retired first-owner file.
	// An unreadable file may contain the first limits document.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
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
	if err != nil {
		return nil, err
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("unsupported provisioning file version %d", f.Version)
	}
	anchor, err := provision.ParseKey(f.Anchor)
	if err != nil {
		return nil, fmt.Errorf("limits anchor: %w", err)
	}
	if p == nil {
		p = &Policy{}
	}
	s, err := p.BindSignedLimits(f.Operator, f.TeamID, cache, anchor, now)
	if err != nil {
		return nil, err
	}
	if f.LimitsDocument != "" {
		if err := s.Apply(f.KeyCertificates, f.LimitsDocument, now); err != nil && s.current.Seq == 0 {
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
		return s.Apply(next.KeyCertificates, next.LimitsDocument, time.Now())
	}
	return p, nil
}
