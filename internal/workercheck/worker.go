package workercheck

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Enforcer puts on the machine what the operator's documents say. Each
// call may be made again with the same values.
type Enforcer interface {
	// TeamLimits holds team's slice here to l.
	TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error
	// CellSettings puts s in force on this machine.
	CellSettings(ctx context.Context, s Settings) error
	// TeamRemoved removes team's units and slice and returns nil once
	// nothing of them is left.
	TeamRemoved(ctx context.Context, team teamkey.Key) error
}

// Config is what a worker is and whom it trusts.
type Config struct {
	Operator string
	Cell     string
	Worker   string
	// Identity returns the keys in force at now for certificates, serve
	// orders and the deny list; Placement those for grants, leases and
	// machine orders.
	Identity  func(now time.Time) []ed25519.PublicKey
	Placement func(now time.Time) []ed25519.PublicKey
	Store     Store
	Enforcer  Enforcer
	// StatementCreates lets a controller create under its team's serve
	// order with a statement it signs itself, where no placer issues
	// grants.
	StatementCreates bool
	// LocalLimits answers a team's limits where the operator has issued
	// it no limits document. Nil is no limit.
	LocalLimits func(team teamkey.Key) operator.Limits
	// Closed is told each link a document from the fleet link closed, so
	// its connection ends, before that document is acknowledged. Nil
	// leaves them to be refused call by call.
	Closed func(*Link)
	// InventoryClock, when set, has the worker keep the journal its
	// inventory is read from, and is the clock an end is journaled at.
	// Nil stores nothing more than before on a worker that never kept
	// one, and leaves a journal already kept as InventoryJournal says.
	InventoryClock func() time.Time
}

// Worker answers the checks of one machine. Its methods are safe for
// concurrent use.
type Worker struct {
	cfg Config

	// policy is held while a document is put in force on the machine, so
	// two of them never reach the Enforcer out of order, and no team is
	// assigned while what it had here is being removed.
	policy sync.Mutex
	// appliedSettings is protected by policy. A restart, or a partial
	// application of a document already stored, leaves it nil.
	appliedSettings *SettingsDocument

	mu    sync.Mutex
	state State
	links map[*Link]struct{}
	// inForce is the number of the limits document the Enforcer last took
	// for each team. It is not stored: after a restart nothing is in
	// force until Reconcile.
	inForce map[string]uint64
	// retiring is each team an order to retire a held VM is being
	// checked for, before State.Retiring holds it: no link of it opens
	// meanwhile.
	retiring map[teamkey.Key]struct{}
	// rose is what onRise gave.
	rose func(team teamkey.Key, displaced bool, now time.Time)
}

// onRise has rose told of each rise of a team's epoch once it is stored,
// with whether it left a VM record of the team displaced. It is told with
// the checks' lock held, so nothing else is stored or opened before it
// returns, and it must not ask the checks anything.
func (w *Worker) onRise(rose func(team teamkey.Key, displaced bool, now time.Time)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rose = rose
}

// risen tells of the rise of team's epoch that was just stored. mu is
// held.
func (w *Worker) risen(team teamkey.Key, now time.Time) {
	if w.rose == nil {
		return
	}
	id := team.String()
	w.rose(team, slices.ContainsFunc(w.state.VMs, func(r VMRecord) bool { return r.Team == id && displaced(&w.state, r) }), now)
}

// Link is one live, checked connection to a team's controller.
type Link struct {
	Team teamkey.Key
	// Controller is the public key of the controller's team certificate,
	// as the certificate writes it.
	Controller string
	Epoch      int64

	hostKey ed25519.PublicKey
	// withdrawn is set on a link dialed under a withdrawal.
	withdrawn bool
}

// New loads the stored state. A worker that cannot read its state checks
// nothing.
func New(cfg Config) (*Worker, error) {
	if cfg.Operator == "" || cfg.Cell == "" || cfg.Worker == "" || cfg.Store == nil || cfg.Enforcer == nil ||
		cfg.Identity == nil || cfg.Placement == nil {
		return nil, errors.New("workercheck: operator, cell, worker, both key sets, store and enforcer are all needed")
	}
	state, err := cfg.Store.Load()
	if err != nil {
		return nil, err
	}
	return &Worker{cfg: cfg, state: state, links: map[*Link]struct{}{}, inForce: map[string]uint64{}}, nil
}

// Name is the worker ID this machine was configured with.
func (w *Worker) Name() string { return w.cfg.Worker }

// update applies change to a copy of the state and keeps it only once it
// is stored.
func (w *Worker) update(change func(*State)) error {
	next := w.state
	next.Epochs, next.Serve, next.ServeRefs = maps.Clone(next.Epochs), maps.Clone(next.Serve), maps.Clone(next.ServeRefs)
	next.Removed, next.Grants, next.Orders = maps.Clone(next.Removed), maps.Clone(next.Grants), maps.Clone(next.Orders)
	next.Routes, next.Retiring = maps.Clone(next.Routes), maps.Clone(next.Retiring)
	next.VMs, next.Ended = slices.Clone(next.VMs), slices.Clone(next.Ended)
	next.Leases, next.Limits, next.Generations = maps.Clone(next.Leases), maps.Clone(next.Limits), maps.Clone(next.Generations)
	next.SpentSignIns = maps.Clone(next.SpentSignIns)
	next.Inventory = next.Inventory.clone()
	// Before change: a VM that change admits is one the journal watched.
	if w.cfg.InventoryClock != nil && next.Inventory == nil {
		next.Inventory = begun(&next)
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

// cut closes every live link that drop selects and returns them. Every
// later call on one is refused.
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
	return slices.Contains(d.Workers, w.cfg.Worker) ||
		slices.Contains(d.Controllers, l.Controller) ||
		slices.Contains(d.Teams, l.Team.String())
}

// here refuses a document of another operator or cell.
func (w *Worker) here(what, operator, cell string) error {
	if operator != w.cfg.Operator || cell != w.cfg.Cell {
		return fmt.Errorf("%w: %s of operator %q for cell %q", ErrScope, what, operator, cell)
	}
	return nil
}

// mine refuses a document that does not name this machine.
func (w *Worker) mine(what, operator, cell, worker string) error {
	if worker != w.cfg.Worker {
		return fmt.Errorf("%w: %s for machine %q", ErrScope, what, worker)
	}
	return w.here(what, operator, cell)
}

// held is the serve order this machine holds for team, unless the team
// was removed since.
func (w *Worker) held(team string) (ServeOrder, bool) {
	o, ok := w.state.Serve[team]
	_, removed := w.state.Removed[team]
	return o, ok && !removed
}

// certified checks the team certificate a controller presents with the
// host key hostKey and returns the link it would open. It reads nothing
// this machine stores.
func (w *Worker) certified(certificate string, hostKey []byte, now time.Time) (*Link, error) {
	var c TeamCertificate
	if err := open(certificate, signed.TeamCertificate, w.cfg.Identity(now), &c, func(c *TeamCertificate) int { return c.Version }); err != nil {
		return nil, err
	}
	team, err := teamkey.Parse(c.TeamID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDocument, err)
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(c.PublicKey)
	switch {
	// The decoder skips line ends, so one key has many spellings: only the
	// one the encoder writes names a controller.
	case err != nil || len(key) != ed25519.PublicKeySize || base64.RawURLEncoding.EncodeToString(key) != c.PublicKey || c.Epoch < 1 || c.IssuedAt.IsZero() ||
		!c.NotAfter.After(c.IssuedAt.Time) || c.NotAfter.Sub(c.IssuedAt.Time) > CertificateLife:
		return nil, fmt.Errorf("%w: a team certificate carries an Ed25519 key and an epoch and lives at most %s", ErrDocument, CertificateLife)
	case subtle.ConstantTimeCompare(key, hostKey) != 1:
		return nil, ErrHostKey
	case now.Before(c.IssuedAt.Add(-signed.ClockTolerance)):
		return nil, fmt.Errorf("%w: team certificate issued at %s", ErrNotYetValid, c.IssuedAt.Format(time.RFC3339))
	case now.After(c.NotAfter.Add(signed.ClockTolerance)):
		return nil, fmt.Errorf("%w: team certificate at %s", ErrExpired, c.NotAfter.Format(time.RFC3339))
	}
	if err = w.here("team certificate", c.Operator, c.CellID); err != nil {
		return nil, err
	}
	return &Link{Team: team, Controller: c.PublicKey, Epoch: c.Epoch, hostKey: key}, nil
}

// OpenLink checks the team certificate a controller presents with the host
// key hostKey, and opens a link for its team. A certificate at a higher
// epoch than the team's live links closes them: cut holds those. A
// withdrawn team's controller still gets a link, to what it has here.
func (w *Worker) OpenLink(certificate string, hostKey []byte, now time.Time) (link *Link, cut []*Link, err error) {
	l, err := w.certified(certificate, hostKey, now)
	if err != nil {
		return nil, nil, err
	}
	id := l.Team.String()

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.denied(l) {
		return nil, nil, fmt.Errorf("%w: team %s, controller %s", ErrDenied, l.Team, l.Controller)
	}
	if w.gated(l.Team) {
		return nil, nil, fmt.Errorf("%w: %s", ErrRetiring, l.Team)
	}
	if _, served := w.held(id); !served {
		return nil, nil, fmt.Errorf("%w: %s", ErrNotServed, l.Team)
	}
	highest := w.state.Epochs[id]
	if l.Epoch < highest {
		return nil, nil, fmt.Errorf("%w: certificate at epoch %d, team %s is at %d", ErrStaleEpoch, l.Epoch, l.Team, highest)
	}
	raised, unseen := l.Epoch > highest, w.unseen(l)
	// Only a controller that finds a VM of its own below the team's epoch
	// has that written: every other link stores nothing more.
	arrived := owes(&w.state, id, l.Controller, l.Epoch)
	if raised || unseen || arrived {
		if err := w.update(func(s *State) {
			if raised {
				put(&s.Epochs, id, l.Epoch)
				delete(s.Routes, id)
				outrun(s, id, highest, now)
			}
			if unseen {
				saw(s, l)
			}
			if arrived {
				own(s, id, l.Controller, l.Epoch)
			}
		}); err != nil {
			return nil, nil, err
		}
	}
	if raised {
		w.risen(l.Team, now)
		cut = w.cut(func(o *Link) bool { return o.Team == l.Team })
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

// ApplyAssignment takes a serve order from the fleet link. keys are the
// identity keys in force for operator at now; cellID is the cell the link
// is for. It returns nil only once the order is stored. The order held for
// a team, its number and its epoch outlast a restart and the team's
// removal, so no older order is taken after either. An order that raises
// a team's epoch closes that team's links at a lower one: every later call
// on them is refused. An assignment puts the team's stored limits in force
// before it returns nil, so a team that comes back after its removal gets
// its slice before its first create. The same order again changes nothing
// that is stored.
func (w *Worker) ApplyAssignment(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := w.here(kind, operator, cellID); err != nil {
		return err
	}
	if signed.Kind(kind) != signed.ServeOrder {
		return fmt.Errorf("%w: a document of kind %q is no serve order", ErrDocument, kind)
	}
	var o ServeOrder
	if err := open(envelope, signed.ServeOrder, keys, &o, func(o *ServeOrder) int { return o.Version }); err != nil {
		return err
	}
	team, err := teamkey.Parse(o.TeamID)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrDocument, err)
	case o.Epoch < 1 || o.Seq < 1 || o.IssuedAt.IsZero() ||
		o.Action != ActionAssign && o.Action != ActionWithdraw || (o.Action == ActionAssign) != (o.Address != ""):
		return fmt.Errorf("%w: a serve order assigns with an address or withdraws with none, at an epoch and a number from 1", ErrDocument)
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		return fmt.Errorf("%w: serve order issued at %s", ErrNotYetValid, o.IssuedAt.Format(time.RFC3339))
	}
	if err = w.mine("serve order", o.Operator, o.CellID, o.WorkerID); err != nil {
		return err
	}
	w.policy.Lock()
	defer w.policy.Unlock()
	cut, err := w.assign(o, team, Reference(envelope), now)
	for _, l := range cut {
		w.closed(l)
	}
	if err != nil || o.Action != ActionAssign {
		return err
	}
	return w.enforce(ctx, o.TeamID)
}

func (w *Worker) assign(o ServeOrder, team teamkey.Key, ref string, now time.Time) (cut []*Link, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	highest := w.state.Epochs[o.TeamID]
	if held, ok := w.state.Serve[o.TeamID]; ok {
		switch {
		case same(o, held):
			// A withdrawal is the same only as the envelope that was
			// verified and stored.
			switch stored := w.state.ServeRefs[o.TeamID]; {
			case o.Action != ActionWithdraw || stored == ref:
				return nil, nil
			case stored == "":
				return nil, fmt.Errorf("%w: serve order %d for %s", ErrNoReference, o.Seq, team)
			}
			return nil, fmt.Errorf("%w: serve order %d for %s", ErrConflict, o.Seq, team)
		case o.Seq == held.Seq:
			return nil, fmt.Errorf("%w: serve order %d for %s", ErrConflict, o.Seq, team)
		case o.Seq < held.Seq:
			return nil, fmt.Errorf("%w: serve order %d for %s, holding %d", ErrStale, o.Seq, team, held.Seq)
		}
	}
	// The withdrawal an order to retire a held VM began under stands
	// until that order has ended.
	if _, retiring := w.state.Retiring[o.TeamID]; retiring {
		return nil, fmt.Errorf("%w: %s takes no other serve order until then", ErrRetiring, team)
	}
	if o.Epoch < highest {
		return nil, fmt.Errorf("%w: serve order at epoch %d, team %s is at %d", ErrStaleEpoch, o.Epoch, team, highest)
	}
	route := w.route(o, ref)
	if err := w.update(func(s *State) {
		delete(s.Routes, o.TeamID)
		if route.Address != "" {
			put(&s.Routes, o.TeamID, route)
		}
		put(&s.Serve, o.TeamID, o)
		put(&s.ServeRefs, o.TeamID, ref)
		put(&s.Epochs, o.TeamID, o.Epoch)
		if o.Epoch > highest {
			outrun(s, o.TeamID, highest, now)
		}
		if o.Action == ActionAssign {
			delete(s.Removed, o.TeamID)
		}
	}); err != nil {
		return nil, err
	}
	if o.Epoch > highest {
		w.risen(team, now)
	}
	// A link dialed under a withdrawal is to what the team had here then,
	// so an assignment ends it at any epoch.
	return w.cut(func(l *Link) bool {
		return l.Team == team && (o.Epoch > highest || l.withdrawn && o.Action == ActionAssign)
	}), nil
}

// route is what a withdrawal o, verified as ref, keeps of where its team's
// controller is: the address of the assignment it withdraws at the same
// epoch, or the one the withdrawal it replaces kept. Any other order
// keeps none.
func (w *Worker) route(o ServeOrder, ref string) WithdrawnRoute {
	held, ok := w.held(o.TeamID)
	heldRef := w.state.ServeRefs[o.TeamID]
	if o.Action != ActionWithdraw || !ok || held.Epoch != o.Epoch || heldRef == "" {
		return WithdrawnRoute{}
	}
	address := held.Address
	if kept := w.state.Routes[o.TeamID]; held.Action == ActionWithdraw && kept.Seq == held.Seq && kept.Ref == heldRef {
		address = kept.Address
	}
	return WithdrawnRoute{Address: address, Seq: o.Seq, Ref: ref}
}

func (w *Worker) closed(l *Link) {
	if w.cfg.Closed != nil {
		w.cfg.Closed(l)
	}
}

// ApplyDenyList takes a deny list from the fleet link. keys are the
// identity keys in force for operator at now; cellID is the cell the link
// is for. It returns nil only once the list is stored and every live link
// it names is closed. The same list again closes them again.
func (w *Worker) ApplyDenyList(_ context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := w.here(kind, operator, cellID); err != nil {
		return err
	}
	if signed.Kind(kind) != signed.DenyList {
		return fmt.Errorf("%w: a document of kind %q is no deny list", ErrDocument, kind)
	}
	var d DenyList
	if err := open(envelope, signed.DenyList, keys, &d, func(d *DenyList) int { return d.Version }); err != nil {
		return err
	}
	switch {
	case d.Seq < 1 || d.IssuedAt.IsZero():
		return fmt.Errorf("%w: a deny list has a number from 1 and a date", ErrDocument)
	case now.Before(d.IssuedAt.Add(-signed.ClockTolerance)):
		return fmt.Errorf("%w: deny list issued at %s", ErrNotYetValid, d.IssuedAt.Format(time.RFC3339))
	}
	if err := w.here("deny list", d.Operator, d.CellID); err != nil {
		return err
	}
	cut, err := w.deny(d)
	for _, l := range cut {
		w.closed(l)
	}
	return err
}

func (w *Worker) deny(d DenyList) ([]*Link, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch held := w.state.Deny; {
	case d.Seq < held.Seq:
		return nil, fmt.Errorf("%w: deny list %d, holding %d", ErrStale, d.Seq, held.Seq)
	case d.Seq == held.Seq && !same(d, held):
		return nil, fmt.Errorf("%w: deny list %d", ErrConflict, d.Seq)
	case d.Seq > held.Seq:
		if err := w.update(func(s *State) { s.Deny = d }); err != nil {
			return nil, err
		}
	}
	return w.cut(w.denied), nil
}
