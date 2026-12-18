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
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/operator"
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
type Sessions struct {
	worker *workercheck.Worker
	limits *applied
	// keys is set by StartLinked: the keys the fleet link's Serve trusts.
	keys *fleetlink.LiveKeys

	mu sync.Mutex
	// denyOwed is set while the checks have not taken the deny list the
	// fleet link holds: the link writes a list before it hands it on, so
	// what the checks hold may be older.
	denyOwed bool
}

// applied is the Enforcer the checks act through, and which teams it now
// holds to limits. An assignment alone holds a team to nothing: a team
// with no limits document has had no call here.
type applied struct {
	workercheck.Enforcer

	mu    sync.Mutex
	teams map[teamkey.Key]bool
	// unsettled is set while the cell's settings are being put in force
	// and after that failed: they set every team's slice again, so one
	// that stopped part way leaves every slice as nobody knows.
	unsettled bool
}

func (a *applied) CellSettings(ctx context.Context, s workercheck.Settings) error {
	a.mu.Lock()
	a.unsettled = true
	a.mu.Unlock()
	err := a.Enforcer.CellSettings(ctx, s)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.unsettled = err != nil
	return err
}

func (a *applied) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	err := a.Enforcer.TeamLimits(ctx, team, l)
	a.mu.Lock()
	defer a.mu.Unlock()
	// A call that failed leaves the slice as nobody knows.
	a.teams[team] = err == nil
	return err
}

func (a *applied) TeamRemoved(ctx context.Context, team teamkey.Key) error {
	a.mu.Lock()
	delete(a.teams, team)
	a.mu.Unlock()
	return a.Enforcer.TeamRemoved(ctx, team)
}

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
	limits := &applied{Enforcer: parts.Enforcer, teams: map[teamkey.Key]bool{}}
	w, err := workercheck.New(workercheck.Config{
		Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
		Identity: parts.Identity, Placement: parts.Placement, Enforcer: limits,
		Store: workercheck.FileStore{Path: filepath.Join(dataDir, "host", "checks.json")},
	})
	if err != nil {
		return nil, err
	}
	if err = w.Reconcile(ctx); err != nil {
		return nil, fmt.Errorf("fleet sessions: put back in force what this machine holds: %w", err)
	}
	return &Sessions{worker: w, limits: limits, denyOwed: joined.DenyListEnvelope != ""}, nil
}

// StartLinked is Start with the keys the fleet link's Serve trusts, for
// the one Serve at a time that runs with the Options of what it returns.
// While none runs, or the one that does could not keep its keys, no call
// names a team and no VM starts.
func StartLinked(ctx context.Context, dataDir string, joined *fleetlink.Joined, enforcer workercheck.Enforcer) (*Sessions, error) {
	keys := &fleetlink.LiveKeys{}
	s, err := Start(ctx, dataDir, joined, Parts{Identity: keys.Identity, Placement: keys.Placement, Enforcer: enforcer})
	if err != nil {
		return nil, err
	}
	s.keys = keys
	return s, nil
}

// Options is opts with every document of the fleet link handed to the
// worker's checks, and with the keys of StartLinked held by the Serve
// that runs with it.
func (s *Sessions) Options(opts fleetlink.Options) fleetlink.Options {
	opts.ApplyPolicy, opts.ApplyAssignment, opts.RemoveTeam = s.worker.ApplyPolicy, s.worker.ApplyAssignment, s.worker.RemoveTeam
	opts.ApplyDenyList, opts.StaleLimits = s.applyDenyList, s.worker.StaleLimits
	if s.keys != nil {
		opts.Keys = s.keys
	}
	return opts
}

func (s *Sessions) applyDenyList(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	err := s.worker.ApplyDenyList(ctx, operator, cellID, kind, envelope, keys, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyOwed = err != nil
	return err
}

// linked is nil while the fleet link serves this machine with an identity
// key in force, and the checks hold the deny list the link holds.
func (s *Sessions) linked() error {
	if s.keys != nil && len(s.keys.Identity(time.Now())) == 0 {
		return errors.New("fleet sessions: this machine's fleet link is not serving it, or holds no identity key in force")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denyOwed {
		return errors.New("fleet sessions: the deny list this machine's fleet link holds is not in force")
	}
	return nil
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
// the worker's checks hold that link open and the fleet link serves. Nothing a call carries names
// the team.
func (s *Sessions) Team(ctx context.Context) (teamkey.Key, error) {
	l, _ := ctx.Value(linkKey{}).(*workercheck.Link)
	if l == nil {
		return "", errors.New("fleet sessions: the call came on no link of a team's controller")
	}
	if err := s.linked(); err != nil {
		return "", err
	}
	if !s.worker.Current(l) {
		return "", workercheck.ErrLinkClosed
	}
	return l.Team, nil
}

// MayStart is nil once this machine holds team to limits: the last time
// the checks set them, since this start, it took them, and it took the
// cell's settings whole the last time the checks set those. Whatever
// makes a team's VM asks first, for an assigned team as for any other.
func (s *Sessions) MayStart(team teamkey.Key) error {
	if err := s.linked(); err != nil {
		return err
	}
	s.limits.mu.Lock()
	defer s.limits.mu.Unlock()
	if s.limits.unsettled {
		return errors.New("fleet sessions: the cell's settings are not in force on this machine, and it starts no VM until they are")
	}
	if !s.limits.teams[team] {
		return fmt.Errorf("fleet sessions: this machine holds team %s to no limits, and starts no VM for it", team)
	}
	return nil
}
