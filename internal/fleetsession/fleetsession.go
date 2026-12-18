// Package fleetsession is the session path of a machine that joined a
// fleet: it puts the worker's checks behind the fleet link's hooks, and
// names the team a controller's call acts for from the link the call came
// on. It opens no connection and listens for none: whatever carries a
// controller's calls opens a link with the worker's checks and hands it
// over with WithLink.
package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// Parts is what the session path needs from the parts of a worker that
// own them. Every one is required: a machine that lacks one takes no
// team's documents and runs no team's session.
type Parts struct {
	// Identity returns the fleet's keys in force at now for certificates,
	// serve orders and the deny list; Placement those for grants, leases
	// and machine orders.
	Identity  func(now time.Time) []ed25519.PublicKey
	Placement func(now time.Time) []ed25519.PublicKey
	// Enforcer holds each team on this machine to what the operator's
	// documents say.
	Enforcer workercheck.Enforcer
}

func (p Parts) check() error {
	var missing []string
	if p.Identity == nil {
		missing = append(missing, "the identity keys in force")
	}
	if p.Placement == nil {
		missing = append(missing, "the placement keys in force")
	}
	if p.Enforcer == nil {
		missing = append(missing, "what holds a team to its limits")
	}
	if len(missing) != 0 {
		return fmt.Errorf("fleet sessions: this machine lacks %s", strings.Join(missing, ", "))
	}
	return nil
}

// Sessions is the session path of one machine.
type Sessions struct{ worker *workercheck.Worker }

// Start loads the worker's checks of the machine that joined as joined
// says, from dataDir, and puts back in force what they hold. A machine
// whose checks cannot be loaded or put in force has no session path.
func Start(ctx context.Context, dataDir string, joined *fleetlink.Joined, parts Parts) (*Sessions, error) {
	if err := parts.check(); err != nil {
		return nil, err
	}
	if joined.Operator == "" || joined.CellID == "" || joined.WorkerID == "" {
		return nil, errors.New("fleet sessions: no machine certificate has named this worker's operator and cell yet")
	}
	w, err := workercheck.New(workercheck.Config{
		Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
		Identity: parts.Identity, Placement: parts.Placement, Enforcer: parts.Enforcer,
		Store: workercheck.FileStore{Path: filepath.Join(dataDir, "host", "checks.json")},
	})
	if err != nil {
		return nil, err
	}
	if err = w.Reconcile(ctx); err != nil {
		return nil, fmt.Errorf("fleet sessions: put back in force what this machine holds: %w", err)
	}
	return &Sessions{worker: w}, nil
}

// Options is opts with every document of the fleet link handed to the
// worker's checks.
func (s *Sessions) Options(opts fleetlink.Options) fleetlink.Options {
	opts.ApplyPolicy, opts.ApplyAssignment, opts.RemoveTeam = s.worker.ApplyPolicy, s.worker.ApplyAssignment, s.worker.RemoveTeam
	opts.ApplyDenyList, opts.StaleLimits = s.worker.ApplyDenyList, s.worker.StaleLimits
	return opts
}

// Worker is the checks a controller's connection opens its link with.
func (s *Sessions) Worker() *workercheck.Worker { return s.worker }

type linkKey struct{}

// WithLink is ctx for a call that came on l, a link the worker's checks
// opened for the connection the call came on.
func WithLink(ctx context.Context, l *workercheck.Link) context.Context {
	return context.WithValue(ctx, linkKey{}, l)
}

// Team is the team a call acts for: that of the link it came on, while
// the worker's checks hold that link open. Nothing a call carries names
// the team.
func (s *Sessions) Team(ctx context.Context) (teamkey.Key, error) {
	l, _ := ctx.Value(linkKey{}).(*workercheck.Link)
	if l == nil {
		return "", errors.New("fleet sessions: the call came on no link of a team's controller")
	}
	if !s.worker.Current(l) {
		return "", workercheck.ErrLinkClosed
	}
	return l.Team, nil
}
