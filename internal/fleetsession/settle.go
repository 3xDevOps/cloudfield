package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// Settling is a machine whose start answered ErrNotInForce, while it has
// no session path. It takes the operator's limits and settings documents
// from the fleet link, checked, stored and answered as the session path
// does, and after each one tries again to put in force all the machine
// stores. It opens no link, answers no controller, starts no VM and takes
// no order: a serve order and an order to remove a team are left
// unapplied, so the fleet service sends them again.
type Settling struct {
	worker *workercheck.Worker
	keys   *fleetlink.LiveKeys

	mu      sync.Mutex
	done    bool
	settled chan struct{}
}

// StartSettling loads the checks StartServing would, for the one fleet
// link Serve that runs with the Options of what it returns. A machine
// whose checks cannot be loaded settles nothing.
func StartSettling(ctx context.Context, dataDir string, joined *fleetlink.Joined, enforcer workercheck.Enforcer, clock func() time.Time) (*Settling, error) {
	keys := &fleetlink.LiveKeys{}
	g, err := startSettling(ctx, dataDir, joined, Parts{
		Identity: keys.Identity, Placement: keys.Placement, Enforcer: enforcer, Statements: true, InventoryClock: clock,
	})
	if err != nil {
		return nil, err
	}
	g.keys = keys
	return g, nil
}

func startSettling(ctx context.Context, dataDir string, joined *fleetlink.Joined, parts Parts) (*Settling, error) {
	if err := parts.check(); err != nil {
		return nil, err
	}
	if joined.Operator == "" || joined.CellID == "" || joined.WorkerID == "" {
		return nil, errors.New("fleet sessions: no machine certificate has named this worker's operator and cell yet")
	}
	worker, err := workercheck.New(checksOf(dataDir, joined, parts, parts.Enforcer, nil))
	if err != nil {
		return nil, err
	}
	g := &Settling{worker: worker, settled: make(chan struct{})}
	// What could not be put in force a moment ago may be by now.
	_ = g.reconcile(ctx)
	return g, nil
}

// Options is opts with the fleet link's limits, settings and deny-list
// documents handed to the checks, and nothing else of the session path:
// no assignment, no removal, and nobody is told that the machine may take
// a VM or open a link.
func (g *Settling) Options(opts fleetlink.Options) fleetlink.Options {
	opts.ApplyPolicy, opts.ApplyDenyList, opts.StaleLimits = g.applyPolicy, g.worker.ApplyDenyList, g.worker.StaleLimits
	opts.ApplyAssignment, opts.RemoveTeam, opts.LocalReady, opts.DenyListPending = nil, nil, nil, nil
	if g.keys != nil {
		opts.Keys = g.keys
	}
	return opts
}

// applyPolicy takes one limits or settings document and returns nil only
// once it and everything else the machine stores is in force, so no
// document is acknowledged while the machine is not settled.
func (g *Settling) applyPolicy(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := g.worker.ApplyPolicy(ctx, operator, cellID, kind, envelope, keys, now); err != nil {
		return err
	}
	return g.reconcile(ctx)
}

func (g *Settling) reconcile(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.done {
		return nil
	}
	if err := g.worker.Reconcile(ctx); err != nil {
		return err
	}
	g.done = true
	close(g.settled)
	return nil
}

// Settled closes once all the machine stores was put in force here. The
// machine then starts again as any other does: nothing put in force here
// counts for the session path that start makes.
func (g *Settling) Settled() <-chan struct{} { return g.settled }
