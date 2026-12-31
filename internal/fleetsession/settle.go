package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// Settling is a machine whose start answered ErrNotInForce, while it has
// no session path. It takes the operator's limits and settings documents
// from the fleet link, checked, stored and answered as the session path
// does, and after each one tries again to put in force all the machine
// stores. It opens no link, answers no controller, starts no VM and takes
// no order: a serve order and an order to remove a team are left
// unapplied, so the fleet service sends them again.
type Settling struct {
	worker   *workercheck.Worker
	keys     *fleetlink.LiveKeys
	clock    func() time.Time
	expected *Basis

	mu      sync.Mutex
	done    bool
	settled chan struct{}
}

// StartSettling loads the checks StartServing would, for the one fleet
// link Serve that runs with the Options of what it returns. A machine
// whose checks cannot be loaded settles nothing.
func StartSettling(ctx context.Context, dataDir string, joined *fleetlink.Joined, enforcer workercheck.Enforcer, clock func() time.Time, loaded func(records func() []workercheck.Resident) error, expected *Basis) (*Settling, error) {
	keys := &fleetlink.LiveKeys{}
	g, err := startSettling(ctx, dataDir, joined, Parts{
		Identity: keys.Identity, Placement: keys.Placement, Enforcer: enforcer, Statements: true, InventoryClock: clock, Loaded: loaded,
	}, expected)
	if err != nil {
		return nil, err
	}
	g.keys = keys
	return g, nil
}

func startSettling(ctx context.Context, dataDir string, joined *fleetlink.Joined, parts Parts, expected *Basis) (*Settling, error) {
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
	if parts.Loaded != nil {
		if err = parts.Loaded(worker.Residents); err != nil {
			return nil, fmt.Errorf("fleet sessions: make ready what this machine's limits are set from: %w", err)
		}
	}
	g := &Settling{worker: worker, clock: parts.InventoryClock, expected: expected, settled: make(chan struct{})}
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
	opts.ApplyAssignment, opts.RemoveTeam, opts.RetireHeldVM = nil, nil, nil
	opts.LocalReady, opts.DenyListPending, opts.ReportHeld = nil, nil, nil
	if g.keys != nil {
		opts.Keys = g.keys
	}
	return opts
}

// applyPolicy takes one limits or settings document and returns nil only
// once it and everything else the machine stores is in force.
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
	// Acknowledge applied limits even if the fleet has yet to send
	// the settings that allow the session path to open.
	if g.expected != nil && checkSettings(g.worker, g.clock, *g.expected) != nil {
		return nil
	}
	g.done = true
	close(g.settled)
	return nil
}

// Settled closes once everything stored and any expected settings are in force. The
// machine then starts again as any other does: nothing put in force here
// counts for the session path that start makes.
func (g *Settling) Settled() <-chan struct{} { return g.settled }

// settleEvery is how often a machine that is settling tries again, by
// itself, to put in force what it stores.
var settleEvery = 15 * time.Second

// errNotSettled is what a machine's self-test finds while it is settling,
// so its fleet is told that it is not ready.
var errNotSettled = errors.New("limits or settings this machine stored are not in force on it")

// CheckSettings checks the allocation against the signed settings still
// in force, including their expiry, just before the worker thaws.
func (s *Sessions) CheckSettings(expected Basis) error {
	return checkSettings(s.worker, s.clock, expected)
}

func checkSettings(worker *workercheck.Worker, clock func() time.Time, expected Basis) error {
	if clock == nil {
		return errSettings
	}
	release, ok := worker.HoldSettings(clock(), expected.SettingsSeq, expected.Settings, expected.Settings)
	if !ok {
		return errSettings
	}
	release()
	return nil
}

// StartSettled is StartServing for the machine with data directory
// dataDir, which first settles a machine whose start answers
// ErrNotInForce. Such a machine serves its fleet link alone, with opts,
// reporting that it is not ready and taking only what Settling takes,
// until a document settles it; then it starts again, as strictly as any
// start. It returns the session path of a start that passed, and an error
// for any other failure and when ctx ends first. No link opens, no VM
// starts and no order is taken before it returns. With expected set,
// the allocation's signed settings must also be in force.
func StartSettled(ctx context.Context, dataDir string, enforcer workercheck.Enforcer, clock func() time.Time, loaded func(records func() []workercheck.Resident) error, opts fleetlink.Options, expected *Basis) (*Sessions, error) {
	for {
		joined, err := fleetlink.ReadJoined(dataDir)
		if err != nil {
			return nil, err
		}
		s, err := StartServing(ctx, dataDir, joined, enforcer, clock, loaded)
		if err == nil && expected != nil {
			if err = s.CheckSettings(*expected); err != nil {
				s.Close()
				err = fmt.Errorf("%w: %w", ErrNotInForce, err)
			}
		}
		if !errors.Is(err, ErrNotInForce) {
			return s, err
		}
		slog.Warn("fleet sessions: this machine serves no session until what it stored is in force", "error", err)
		settling, err := StartSettling(ctx, dataDir, joined, enforcer, clock, loaded, expected)
		if err != nil {
			return nil, err
		}
		if err = settling.serve(ctx, dataDir, opts); err != nil {
			return nil, err
		}
	}
}

// serve runs the fleet link's Serve for a machine that is settling until
// it is settled, which returns nil, or ctx ends.
func (g *Settling) serve(ctx context.Context, dataDir string, opts fleetlink.Options) error {
	opts.Machine.KVM = func() error { return errNotSettled }
	serving, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		// What a team's limits are set from may be put right with no
		// document of the fleet link, so the machine tries again by itself.
		again := time.NewTicker(settleEvery)
		defer again.Stop()
		for {
			select {
			case <-g.settled:
				stop()
				return
			case <-serving.Done():
				return
			case <-again.C:
				_ = g.reconcile(serving)
			}
		}
	}()
	if err := fleetlink.Serve(serving, dataDir, g.Options(opts)); err != nil {
		return err
	}
	select {
	case <-g.settled:
		return nil
	default:
		return context.Cause(serving)
	}
}
