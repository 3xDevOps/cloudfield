package workercheck

import (
	"crypto/ed25519"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// Source is the link a document or a call arrived on.
type Source int

const (
	// SourceController is a link to one team's controller.
	SourceController Source = iota
	// SourceFleet is the worker's own link to the fleet layer.
	SourceFleet
)

// Config is what a worker is and whom it trusts.
type Config struct {
	Cell   string
	Worker string
	// Identity signs certificates, serve orders and the deny list.
	// Placement signs grants and machine orders.
	Identity  ed25519.PublicKey
	Placement ed25519.PublicKey
	Store     Store
	// StatementCreates lets a controller create under its team's serve
	// order with a statement it signs itself, where no placer issues
	// grants.
	StatementCreates bool
}

// Worker answers the checks of one machine. Its methods are safe for
// concurrent use.
type Worker struct {
	cfg Config

	mu    sync.Mutex
	state State
	links map[*Link]struct{}
}

// Link is one live, checked connection to a team's controller.
type Link struct {
	Team       teamkey.Key
	Controller string
	Epoch      int64

	hostKey []byte
}

// New loads the stored state. A worker that cannot read its state checks
// nothing.
func New(cfg Config) (*Worker, error) {
	if cfg.Cell == "" || cfg.Worker == "" || cfg.Store == nil ||
		len(cfg.Identity) != ed25519.PublicKeySize || len(cfg.Placement) != ed25519.PublicKeySize {
		return nil, errors.New("workercheck: cell, worker, both keys and store are all needed")
	}
	if cfg.Identity.Equal(cfg.Placement) {
		return nil, errors.New("workercheck: the identity key and the placement key are one key")
	}
	state, err := cfg.Store.Load()
	if err != nil {
		return nil, err
	}
	return &Worker{cfg: cfg, state: state, links: map[*Link]struct{}{}}, nil
}

// update applies change to a copy of the state and keeps it only once it
// is stored.
func (w *Worker) update(change func(*State)) error {
	next := State{
		Epochs: maps.Clone(w.state.Epochs),
		Serve:  maps.Clone(w.state.Serve),
		Deny:   w.state.Deny,
		Grants: maps.Clone(w.state.Grants),
		Orders: maps.Clone(w.state.Orders),
		VMs:    slices.Clone(w.state.VMs),
		Leases: maps.Clone(w.state.Leases),
	}
	change(&next)
	if err := w.cfg.Store.Save(next); err != nil {
		return err
	}
	w.state = next
	return nil
}

func put[V any](m *map[string]V, key string, v V) {
	if *m == nil {
		*m = map[string]V{}
	}
	(*m)[key] = v
}

// cut closes every live link that drop selects and returns them. The
// caller ends their connections.
func (w *Worker) cut(drop func(*Link) bool) []*Link {
	var cut []*Link
	for l := range w.links {
		if drop(l) {
			delete(w.links, l)
			cut = append(cut, l)
		}
	}
	return cut
}

func (w *Worker) denied(l *Link) bool {
	d := w.state.Deny
	return slices.Contains(d.Machines, w.cfg.Worker) ||
		slices.Contains(d.Controllers, l.Controller) ||
		slices.Contains(d.Teams, l.Team.String())
}

// OpenLink checks the team certificate a controller presents with the host
// key hostKey, and opens a link for its team. A certificate at a higher
// epoch than the team's live links closes them: cut holds those.
func (w *Worker) OpenLink(certificate string, hostKey []byte, now time.Time) (link *Link, cut []*Link, err error) {
	var c TeamCertificate
	if err = open(certificate, signed.TeamCertificate, w.cfg.Identity, &c, func(c *TeamCertificate) int { return c.Version }); err != nil {
		return nil, nil, err
	}
	team, err := teamkey.Parse(c.Team)
	switch {
	case err != nil:
		return nil, nil, fmt.Errorf("%w: %w", ErrDocument, err)
	case c.Controller == "" || len(c.HostKey) == 0 || c.Epoch < 1 || c.IssuedAt.IsZero() ||
		!c.NotAfter.After(c.IssuedAt.Time) || c.NotAfter.Sub(c.IssuedAt.Time) > CertificateLife:
		return nil, nil, fmt.Errorf("%w: a team certificate names a controller and a host key and lives at most %s", ErrDocument, CertificateLife)
	case c.Cell != w.cfg.Cell:
		return nil, nil, fmt.Errorf("%w: certificate for cell %q, this machine is in %q", ErrScope, c.Cell, w.cfg.Cell)
	case subtle.ConstantTimeCompare(c.HostKey, hostKey) != 1:
		return nil, nil, ErrHostKey
	case now.Before(c.IssuedAt.Add(-signed.ClockTolerance)):
		return nil, nil, fmt.Errorf("%w: team certificate issued at %s", ErrNotYetValid, c.IssuedAt.Format(time.RFC3339))
	case now.After(c.NotAfter.Add(signed.ClockTolerance)):
		return nil, nil, fmt.Errorf("%w: team certificate at %s", ErrExpired, c.NotAfter.Format(time.RFC3339))
	}
	l := &Link{Team: team, Controller: c.Controller, Epoch: c.Epoch, hostKey: c.HostKey}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.denied(l) {
		return nil, nil, fmt.Errorf("%w: team %s, controller %s", ErrDenied, team, c.Controller)
	}
	if _, served := w.state.Serve[c.Team]; !served {
		return nil, nil, fmt.Errorf("%w: %s", ErrNotServed, team)
	}
	highest := w.state.Epochs[c.Team]
	if c.Epoch < highest {
		return nil, nil, fmt.Errorf("%w: certificate at epoch %d, team %s is at %d", ErrStaleEpoch, c.Epoch, team, highest)
	}
	if c.Epoch > highest {
		if err := w.update(func(s *State) { put(&s.Epochs, c.Team, c.Epoch) }); err != nil {
			return nil, nil, err
		}
		cut = w.cut(func(o *Link) bool { return o.Team == team })
	}
	w.links[l] = struct{}{}
	return l, cut, nil
}

// CloseLink ends l. Every later call on it is refused.
func (w *Worker) CloseLink(l *Link) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.links, l)
}

// Current reports whether l is live. A live link is at its team's current
// epoch: whatever raises the epoch closes the links below it.
func (w *Worker) Current(l *Link) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.live(l) == nil
}

// live is the check every call on a controller link passes first.
func (w *Worker) live(l *Link) error {
	if _, ok := w.links[l]; !ok || l == nil {
		return ErrLinkClosed
	}
	return nil
}

// ServeOrder takes a serve order, on the fleet link only. An order that
// raises a team's epoch closes that team's links at a lower one.
func (w *Worker) ServeOrder(src Source, token string) (cut []*Link, err error) {
	if src != SourceFleet {
		return nil, fmt.Errorf("%w: serve order", ErrNotFleetLink)
	}
	var o ServeOrder
	if err = open(token, signed.ServeOrder, w.cfg.Identity, &o, func(o *ServeOrder) int { return o.Version }); err != nil {
		return nil, err
	}
	team, err := teamkey.Parse(o.Team)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrDocument, err)
	case o.Cell != w.cfg.Cell || o.Worker != w.cfg.Worker:
		return nil, fmt.Errorf("%w: serve order for %q in %q", ErrScope, o.Worker, o.Cell)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if held, ok := w.state.Serve[o.Team]; ok && o.Seq <= held.Seq {
		if o == held {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: serve order %d for %s, holding %d", ErrStale, o.Seq, team, held.Seq)
	}
	raised := o.Epoch > w.state.Epochs[o.Team]
	if err := w.update(func(s *State) {
		put(&s.Serve, o.Team, o)
		if raised {
			put(&s.Epochs, o.Team, o.Epoch)
		}
	}); err != nil {
		return nil, err
	}
	if raised {
		cut = w.cut(func(l *Link) bool { return l.Team == team })
	}
	return cut, nil
}

// DenyList takes a deny list, on the fleet link only, and closes the live
// links it names.
func (w *Worker) DenyList(src Source, token string) (cut []*Link, err error) {
	if src != SourceFleet {
		return nil, fmt.Errorf("%w: deny list", ErrNotFleetLink)
	}
	var d DenyList
	if err := open(token, signed.DenyList, w.cfg.Identity, &d, func(d *DenyList) int { return d.Version }); err != nil {
		return nil, err
	}
	if d.Cell != w.cfg.Cell {
		return nil, fmt.Errorf("%w: deny list for cell %q", ErrScope, d.Cell)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if d.Serial < w.state.Deny.Serial {
		return nil, fmt.Errorf("%w: deny list %d, holding %d", ErrStale, d.Serial, w.state.Deny.Serial)
	}
	if err := w.update(func(s *State) { s.Deny = d }); err != nil {
		return nil, err
	}
	return w.cut(w.denied), nil
}

// Order takes a machine order, on the fleet link only, once. The caller
// carries it out. An order to remove a team ends that team's serve order
// and links here: cut holds those.
func (w *Worker) Order(src Source, token string, now time.Time) (order MachineOrder, cut []*Link, err error) {
	if src != SourceFleet {
		return MachineOrder{}, nil, fmt.Errorf("%w: machine order", ErrNotFleetLink)
	}
	var o MachineOrder
	if err = open(token, signed.MachineOrder, w.cfg.Placement, &o, func(o *MachineOrder) int { return o.Version }); err != nil {
		return MachineOrder{}, nil, err
	}
	var team teamkey.Key
	switch o.Order {
	case OrderDrain, OrderPatch:
	case OrderRemoveTeam:
		if team, err = teamkey.Parse(o.Team); err != nil {
			return MachineOrder{}, nil, fmt.Errorf("%w: %w", ErrDocument, err)
		}
	default:
		return MachineOrder{}, nil, fmt.Errorf("%w: unknown machine order %q", ErrDocument, o.Order)
	}
	switch {
	case o.ID == "" || o.IssuedAt.IsZero() || !o.NotAfter.After(o.IssuedAt.Time):
		return MachineOrder{}, nil, fmt.Errorf("%w: a machine order has an id and an end", ErrDocument)
	case o.Cell != w.cfg.Cell || o.Worker != w.cfg.Worker:
		return MachineOrder{}, nil, fmt.Errorf("%w: machine order for %q in %q", ErrScope, o.Worker, o.Cell)
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		return MachineOrder{}, nil, fmt.Errorf("%w: machine order", ErrNotYetValid)
	case now.After(o.NotAfter.Add(signed.ClockTolerance)):
		return MachineOrder{}, nil, fmt.Errorf("%w: machine order", ErrExpired)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, used := w.state.Orders[o.ID]; used {
		return MachineOrder{}, nil, fmt.Errorf("%w: machine order %s", ErrGrantUsed, o.ID)
	}
	if err := w.update(func(s *State) {
		maps.DeleteFunc(s.Orders, func(_ string, end time.Time) bool { return now.After(end.Add(signed.ClockTolerance)) })
		put(&s.Orders, o.ID, o.NotAfter.Time)
		if o.Order == OrderRemoveTeam {
			delete(s.Serve, o.Team)
		}
	}); err != nil {
		return MachineOrder{}, nil, err
	}
	if o.Order == OrderRemoveTeam {
		cut = w.cut(func(l *Link) bool { return l.Team == team })
	}
	return o, cut, nil
}
