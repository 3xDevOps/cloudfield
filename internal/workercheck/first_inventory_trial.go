//go:build inventorytrial

package workercheck

import (
	"context"
	"errors"
	"fmt"
	"time"

	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

// ErrNotFirst refuses a first inventory from a worker that is not shown
// to be new, with one checked link and nothing else.
var ErrNotFirst = errors.New("this machine is not a new worker with one assignment, one link and no history")

// FirstStart is what whoever started a new worker established itself
// before the worker could take any work. Each member is that caller's own
// statement: FirstInventory makes none of them up, and an empty list here
// stands in for none.
type FirstStart struct {
	// Store is the file the caller gave New as the worker's store, by its
	// exact path.
	Store FileStore
	// NewStorage says the caller saw no file at that path before New, in
	// a directory it created. Load answers a missing file with an empty
	// state, so the worker cannot tell new storage from lost storage.
	NewStorage bool
	// NoVMFiles says the machine had no VM directory, disk, unit or record
	// of any team before New.
	NoVMFiles bool
	// Gated says the caller alone has reached this worker since before
	// New and until FirstInventory returns: no create, lease or link but
	// the ones it made itself.
	Gated bool
}

// FirstInventoryScope is what the caller holds, from its own records, of
// the one link a first inventory is of.
type FirstInventoryScope struct {
	// Enrolment is the worker's, certificate digest included, from the
	// join the caller trusts.
	Enrolment inventoryv1.Enrolment
	// Order is the assignment the caller issued, as assign made it a
	// target: Ref is Reference of the signed order.
	Order DialTarget
	// Controller is the key of the controller's team certificate, as the
	// certificate writes it.
	Controller string
	// Link is the link OpenLink or OpenLinkFor returned for that
	// certificate.
	Link  *Link
	Start FirstStart
}

// FirstInventory is the snapshot of a worker that has done nothing yet:
// the one link in scope, up, and no holding, lease or event, with the time
// of the capture in UTC and the event cursor, 0. It is taken under the
// worker's lock from what the worker holds then, and only while that is
// exactly one assignment and one live link, both those of scope, and
// nothing a create, a lease, a withdrawal, a removal or another team
// leaves behind. e is the enrolment the capture is asked under and must be
// scope's. Anything else is refused and returns no snapshot. A ctx that is
// done before or after the capture is an error too.
func (w *Worker) FirstInventory(ctx context.Context, e inventoryv1.Enrolment, scope FirstInventoryScope) (inventoryv1.Snapshot, time.Time, uint64, error) {
	none := func(err error) (inventoryv1.Snapshot, time.Time, uint64, error) {
		return inventoryv1.Snapshot{}, time.Time{}, 0, fmt.Errorf("first inventory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return none(err)
	}
	start, l, team := scope.Start, scope.Link, scope.Order.Team.String()
	switch {
	case e != scope.Enrolment || e.Certificate == "" || e.Operator != w.cfg.Operator || e.Cell != w.cfg.Cell || e.Worker != w.cfg.Worker:
		return none(fmt.Errorf("%w: enrolment of worker %q in cell %q of operator %q", ErrScope, e.Worker, e.Cell, e.Operator))
	case start.Store.Path == "" || w.cfg.Store != Store(start.Store) || !start.NewStorage || !start.NoVMFiles || !start.Gated:
		return none(fmt.Errorf("%w: the start of this worker is not established", ErrNotFirst))
	case l == nil || team == "" || scope.Controller == "" || scope.Order.Withdrawn:
		return none(fmt.Errorf("%w: the scope names no link, team, controller or assignment", ErrScope))
	}

	w.mu.Lock()
	snapshot, at, err := w.firstLocked(scope, team)
	w.mu.Unlock()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return none(err)
	}
	return snapshot, at, 0, nil
}

// firstLocked checks scope against what the worker holds and captures it.
// w.mu is held: it calls nothing outside the worker.
func (w *Worker) firstLocked(scope FirstInventoryScope, team string) (inventoryv1.Snapshot, time.Time, error) {
	l, s := scope.Link, w.state
	held, served := w.held(team)
	target, dialable := w.target(team)
	switch {
	case w.live(l) != nil:
		return inventoryv1.Snapshot{}, time.Time{}, ErrLinkClosed
	case len(w.links) != 1:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: %d live links", ErrNotFirst, len(w.links))
	case !served:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: %s", ErrNotServed, team)
	case held.Action != ActionAssign || l.withdrawn:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: %s", ErrWithdrawn, team)
	case l.Epoch != s.Epochs[team] || held.Epoch != l.Epoch:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: link at epoch %d, order at %d, team %s is at %d", ErrStaleEpoch, l.Epoch, held.Epoch, team, s.Epochs[team])
	case !dialable || target != scope.Order || l.Team != scope.Order.Team || l.Controller != scope.Controller ||
		held.Operator != w.cfg.Operator || held.CellID != w.cfg.Cell || held.WorkerID != w.cfg.Worker:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: the link of %s is not the assignment and controller in scope", ErrScope, l.Team)
	case !only(s.Serve, team) || !only(s.ServeRefs, team) || !only(s.Epochs, team) || len(s.Limits) != 0 && !only(s.Limits, team):
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: it holds more than the order of %s", ErrNotFirst, team)
	case len(s.Removed) != 0 || len(s.Routes) != 0 || len(s.Orders) != 0:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: a team was withdrawn or removed here", ErrNotFirst)
	case len(s.VMs) != 0 || len(s.Ended) != 0 || len(s.Generations) != 0 || len(s.Grants) != 0 || len(s.Leases) != 0:
		return inventoryv1.Snapshot{}, time.Time{}, fmt.Errorf("%w: it has taken a create or a lease", ErrNotFirst)
	}
	return inventoryv1.Snapshot{
		Version:  inventoryv1.Version,
		Links:    []inventoryv1.Link{{Team: team, Controller: l.Controller, Epoch: l.Epoch, State: inventoryv1.LinkUp}},
		Holdings: []inventoryv1.Holding{},
		Leases:   []inventoryv1.LeaseSeen{},
		Events:   []inventoryv1.Event{},
	}, time.Now().UTC().Truncate(time.Second), nil
}

// only reports whether key is the one entry of m.
func only[V any](m map[string]V, key string) bool {
	_, ok := m[key]
	return ok && len(m) == 1
}
