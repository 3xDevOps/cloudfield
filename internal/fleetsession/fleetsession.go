// Package fleetsession is the session path of a machine that joined a
// fleet: it puts the worker's checks behind the fleet link's hooks, and
// names the team a controller's call acts for from the link the call came
// on. It opens no connection and listens for none: whatever carries a
// controller's calls dials one of Targets, opens a link with Dialed.Open
// and hands it over with WithLink.
package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerinventory"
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
	// Statements has the checks take the create statements a controller
	// signs under its team's serve order. Without it every create is
	// refused.
	Statements bool
	// InventoryClock, when set, has the checks keep the journal this
	// machine's inventory is read from, from before the fleet link hands
	// them their first document.
	InventoryClock func() time.Time
	// Loaded, when set, is called once the checks have loaded what this
	// machine stored and before any of it is put in force, with what reads
	// the VM records they hold. What a team's limits are set from is made
	// ready there. Its error ends the start.
	Loaded func(records func() []workercheck.Resident) error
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
	// clock is Parts.InventoryClock.
	clock func() time.Time
	// guards numbers the links' guards.
	guards atomic.Uint64

	// mu is held while a link is opened, so no deny list becomes owed or
	// pending between the check for it and the link.
	mu sync.Mutex
	// denyOwed is set from when the fleet link hands the checks a deny
	// list until they took it: one they could not take may name any link.
	// denyAgain hands them that list, denyHanded, again, and denyTaking is
	// set while the fleet link's own hand-on has not returned.
	denyOwed   bool
	denyTaking bool
	denyAgain  func(now time.Time) error
	denyHanded denyList
	// denyInForce is the list the checks last took here, and nil until
	// they took one: what they hold from before this start proves nothing.
	denyInForce *denyList
	// denyPending is what DenyListPending last took.
	denyPending bool
	// localReady is what LocalReady last took. Nothing else sets it.
	localReady bool
	closed     bool
	// fence is set by BindFence.
	fence *workercheck.Fence

	// linksMu is taken after mu and is not held while a connection is
	// shut. links holds each open link's connection, and cut those of the
	// links that ended, from then until they are shut.
	linksMu sync.Mutex
	links   map[*workercheck.Link]*conn
	cut     []*conn
}

// denyList is one deny list as the fleet link hands it on.
type denyList struct{ operator, cellID, kind, envelope string }

// conn is what shuts the connection a link came on. started is set, with
// linksMu held, by the one caller that runs shut, and done closes after it.
type conn struct {
	shut    func()
	started bool
	done    chan struct{}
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
	// A call under way, like one that failed, leaves the slice as nobody
	// knows.
	a.mu.Lock()
	a.teams[team] = false
	a.mu.Unlock()
	err := a.Enforcer.TeamLimits(ctx, team, l)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.teams[team] = err == nil
	return err
}

// holds is nil while the cell's settings and team's limits are in force.
func (a *applied) holds(team teamkey.Key) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.unsettled {
		return errors.New("fleet sessions: the cell's settings are not in force on this machine, and it starts no VM until they are")
	}
	if !a.teams[team] {
		return fmt.Errorf("fleet sessions: this machine holds team %s to no limits, and starts no VM for it", team)
	}
	return nil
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
	s := &Sessions{
		limits:      &applied{Enforcer: parts.Enforcer, teams: map[teamkey.Key]bool{}},
		denyPending: true, links: map[*workercheck.Link]*conn{}, clock: parts.InventoryClock,
	}
	var err error
	s.worker, err = workercheck.New(checksOf(dataDir, joined, parts, s.limits, s.cutLink))
	if err != nil {
		return nil, err
	}
	if parts.Loaded != nil {
		if err = parts.Loaded(s.worker.Residents); err != nil {
			return nil, fmt.Errorf("fleet sessions: make ready what this machine's limits are set from: %w", err)
		}
	}
	if err = s.worker.Reconcile(ctx); err != nil {
		if ctx.Err() == nil {
			err = fmt.Errorf("%w: %w", ErrNotInForce, err)
		}
		return nil, fmt.Errorf("fleet sessions: put back in force what this machine holds: %w", err)
	}
	return s, nil
}

// checksOf is the worker's checks of the machine that joined as joined
// says, kept under dataDir, acting through enforcer.
func checksOf(dataDir string, joined *fleetlink.Joined, parts Parts, enforcer workercheck.Enforcer, closed func(*workercheck.Link)) workercheck.Config {
	return workercheck.Config{
		Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
		Identity: parts.Identity, Placement: parts.Placement, Enforcer: enforcer,
		Store:  workercheck.FileStore{Path: filepath.Join(dataDir, "host", "checks.json")},
		Closed: closed, StatementCreates: parts.Statements, InventoryClock: parts.InventoryClock,
	}
}

// ErrNotInForce is a start whose checks loaded what the machine stored
// and could not put it in force again. The machine has no session path:
// StartSettling takes the documents that may let it have one.
var ErrNotInForce = errors.New("what this machine stored is not in force")

// StartLinked is Start with the keys the fleet link's Serve trusts, for
// the one Serve at a time that runs with the Options of what it returns.
// While none runs, or the one that does could not keep its keys, no
// controller opens a link. A link opened earlier goes on.
func StartLinked(ctx context.Context, dataDir string, joined *fleetlink.Joined, enforcer workercheck.Enforcer) (*Sessions, error) {
	return startLinked(ctx, dataDir, joined, Parts{Enforcer: enforcer})
}

// StartServing is StartLinked for a machine that makes session VMs: its
// checks take a controller's create statements, and keep the inventory
// journal at clock. loaded, when not nil, is Parts.Loaded.
func StartServing(ctx context.Context, dataDir string, joined *fleetlink.Joined, enforcer workercheck.Enforcer, clock func() time.Time, loaded func(records func() []workercheck.Resident) error) (*Sessions, error) {
	if clock == nil {
		return nil, errors.New("fleet sessions: a machine that makes session VMs keeps its inventory journal, and has no clock for it")
	}
	return startLinked(ctx, dataDir, joined, Parts{Enforcer: enforcer, Statements: true, InventoryClock: clock, Loaded: loaded})
}

func startLinked(ctx context.Context, dataDir string, joined *fleetlink.Joined, parts Parts) (*Sessions, error) {
	keys := &fleetlink.LiveKeys{}
	parts.Identity, parts.Placement = keys.Identity, keys.Placement
	s, err := Start(ctx, dataDir, joined, parts)
	if err != nil {
		return nil, err
	}
	s.keys = keys
	return s, nil
}

// Inventory is the sender of this machine's inventory over exchange. A
// machine has one sender: its caller makes it once. A machine whose checks
// keep no journal has none.
func (s *Sessions) Inventory(exchange workerinventory.Exchange) (*workerinventory.Sender, error) {
	if s.clock == nil {
		return nil, workercheck.ErrNoInventory
	}
	return workerinventory.New(s.worker, exchange, s.clock), nil
}

// Options is opts with every document of the fleet link handed to the
// worker's checks, with the keys of StartLinked held by the Serve that
// runs with it, and with that Serve saying when the machine may take a
// new VM and when a link may be opened.
func (s *Sessions) Options(opts fleetlink.Options) fleetlink.Options {
	opts.ApplyPolicy, opts.ApplyAssignment, opts.RemoveTeam = s.worker.ApplyPolicy, s.thenShut(s.worker.ApplyAssignment), s.thenShut(s.worker.RemoveTeam)
	opts.ApplyDenyList, opts.StaleLimits = s.applyDenyList, s.worker.StaleLimits
	opts.LocalReady, opts.DenyListPending = s.LocalReady, s.DenyListPending
	if s.keys != nil {
		opts.Keys = s.keys
	}
	return opts
}

// applyDenyList hands the checks a deny list of the fleet link. The fleet
// link hands on the list it holds each time it serves, with the keys in
// force then, which need not be those that signed it. The very list the
// checks last took here is in force already, so it is not checked again,
// and it changes nothing of a list that is owed. Like any other, it
// returns only once the connections that are being shut are shut: a call
// that put it in force may still be shutting those it names.
func (s *Sessions) applyDenyList(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	ctx = context.WithoutCancel(ctx)
	list := denyList{operator, cellID, kind, envelope}
	again := func(now time.Time) error {
		return s.worker.ApplyDenyList(ctx, operator, cellID, kind, envelope, keys, now)
	}
	s.mu.Lock()
	inForce := s.denyInForce != nil && *s.denyInForce == list
	s.denyTaking = true
	if !inForce {
		s.denyOwed, s.denyAgain, s.denyHanded = true, again, list
	}
	s.mu.Unlock()
	var err error
	if !inForce {
		err = again(now)
	}
	s.shutCut(true)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyTaking = false
	if inForce {
		return nil
	}
	s.denyOwed = err != nil
	if err == nil {
		s.denyInForce = &list
	}
	return err
}

// thenShut is apply, returning once the connection of every link it
// closed is shut: the fleet link acknowledges the document after that.
func (s *Sessions) thenShut(apply fleetlink.Check) fleetlink.Check {
	return func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
		err := apply(ctx, operator, cellID, kind, envelope, keys, now)
		s.shutCut(true)
		return err
	}
}

// cutLink takes a link the checks closed. They may say so with mu held,
// so its connection is shut later, by shutCut.
func (s *Sessions) cutLink(l *workercheck.Link) {
	s.linksMu.Lock()
	defer s.linksMu.Unlock()
	s.cutLocked(l)
}

// cutLocked moves the connection of l, if it is open, to those to shut.
// linksMu is held.
func (s *Sessions) cutLocked(l *workercheck.Link) *conn {
	c, ok := s.links[l]
	if ok {
		delete(s.links, l)
		s.cut = append(s.cut, c)
	}
	return c
}

// shutCut shuts the connection of each link that ended, with no lock
// held. With wait it returns only once each is shut, whoever shuts
// it; without, a connection's own shut may call back into the session
// path.
func (s *Sessions) shutCut(wait bool) {
	s.linksMu.Lock()
	cut := slices.Clone(s.cut)
	s.linksMu.Unlock()
	for _, c := range cut {
		s.shut(c, wait)
	}
}

func (s *Sessions) shut(c *conn, wait bool) {
	s.linksMu.Lock()
	first := !c.started
	c.started = true
	s.linksMu.Unlock()
	switch {
	case first:
		c.shut()
		s.linksMu.Lock()
		s.cut = slices.DeleteFunc(s.cut, func(o *conn) bool { return o == c })
		s.linksMu.Unlock()
		close(c.done)
	case wait:
		<-c.done
	}
}

// DenyListPending takes whether the fleet link may hold a deny list the
// checks have yet to take: true from the start, and whenever the link
// cannot say. While it is, no link opens; a link that is open goes on. It
// waits for a link that is being opened, so none opens across it.
func (s *Sessions) DenyListPending(pending bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denyPending = pending
}

// LocalReady takes whether this machine's own self-test, as the fleet
// link that serves it now ran it, lets the machine take a new VM. Until
// it took true, and after it took false, no VM starts. It bears on
// nothing else: documents, links and the calls of a VM that is here go on.
func (s *Sessions) LocalReady(ready bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localReady = ready
}

// open is nil until Close, while the checks took every deny list they
// were handed. One they could not take they are handed again here, so the
// links it does not name go on as soon as it is in force. s.mu is held.
func (s *Sessions) open(now time.Time) error {
	if s.closed {
		return errors.New("fleet sessions: this machine's session service is shut down")
	}
	// A call does not wait behind a hand-on that is still under way.
	if s.denyOwed && !s.denyTaking && s.denyAgain(now) == nil {
		list := s.denyHanded
		s.denyOwed, s.denyInForce = false, &list
	}
	if s.denyOwed {
		return errors.New("fleet sessions: a deny list this machine was handed is not in force")
	}
	return nil
}

// Close shuts the session path down: every later call, link and start is
// refused. It ends every link at the checks before it shuts a connection,
// and returns once the connection of every link is shut, whoever began to
// shut it.
func (s *Sessions) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.linksMu.Lock()
	links := slices.Collect(maps.Keys(s.links))
	s.linksMu.Unlock()
	for _, l := range links {
		s.worker.CloseLink(l)
	}
	s.linksMu.Lock()
	for _, l := range links {
		s.cutLocked(l)
	}
	s.linksMu.Unlock()
	s.shutCut(true)
}

// Targets is every order this machine may dial a team's controller under
// now, as the worker's checks hold them, and none while no link would
// open: a deny list is owed or pending, or the session path is shut down.
// Like a call, it hands the checks a deny list they could not take again.
func (s *Sessions) Targets() []workercheck.DialTarget {
	targets, _ := s.dialable()
	return targets
}

// dialable is Targets, and whether a link would open now: with none
// returned, false says the orders held are not known to be gone.
func (s *Sessions) dialable() ([]workercheck.DialTarget, bool) {
	s.mu.Lock()
	dial := s.open(time.Now()) == nil && !s.denyPending
	s.mu.Unlock()
	s.shutCut(false)
	if !dial {
		return nil, false
	}
	return s.worker.DialTargets(), true
}

// HeldTargets is Targets whether or not a link would open now.
func (s *Sessions) HeldTargets() []workercheck.DialTarget { return s.worker.DialTargets() }

// Dialed is one connection this machine makes to the controller of a
// target. The connection's own handshake names the controller's key, and
// nothing else does. It opens one link, at the first Open and never
// after, whatever that Open answered.
type Dialed struct {
	sessions *Sessions
	target   workercheck.DialTarget

	mu sync.Mutex
	// seen is set by the first HostKey or Open, and opened by the first
	// Open. key is the key the first HostKey took, until the connection
	// shows another.
	seen   bool
	opened bool
	key    ed25519.PublicKey
}

// Dial is a connection to make to target, one of Targets.
func (s *Sessions) Dial(target workercheck.DialTarget) *Dialed {
	return &Dialed{sessions: s, target: target}
}

// HostKey is the ssh.HostKeyCallback of the one connection d is: it keeps
// the key the controller proved it holds in the first handshake. It
// accepts any Ed25519 key then, so the connection says nothing of a team
// and carries no call until Open returned a link. SSH shows the host key
// at every later key exchange too, before and after Open: the same key
// again changes nothing. A connection that shows another key, or one of
// another kind, has proved none from then on, and every key it shows
// after is refused.
func (d *Dialed) HostKey(_ string, _ net.Addr, key ssh.PublicKey) error {
	var shown ed25519.PublicKey
	if held, ok := key.(ssh.CryptoPublicKey); ok {
		shown, _ = held.CryptoPublicKey().(ed25519.PublicKey)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	first := !d.seen
	d.seen = true
	switch {
	case shown == nil:
		d.key = nil
		return fmt.Errorf("fleet sessions: a controller's host key is an Ed25519 key, not %s", key.Type())
	case first:
		d.key = shown
	case !d.key.Equal(shown):
		d.key = nil
		return errors.New("fleet sessions: this connection showed another host key than its first, or proved none before")
	}
	return nil
}

// Open opens the link of d's connection for the controller that presents
// certificate there, as the worker's checks do for a link dialed to d's
// target: only while the target is still what they hold for its team, for
// a certificate of that team at that epoch that names the key HostKey
// kept. It asks them only while no deny list is owed or pending, which one
// is until the fleet link's Serve holds its keys and after it returned. A
// link that is refused changes nothing: no epoch, and no other link.
//
// shut shuts the connection, and a link with none is refused. It runs
// once, with no lock of the session path held, when the link Open returns
// ends: the checks closed it, for a deny list, a higher epoch of its team,
// its team's removal or, for a link dialed under a withdrawal, the team's
// next assignment, or CloseLink or Close did. It does not run for a link
// that was refused. It may call CloseLink, Team and MayStart; it does not
// call Close, and hands the session path no document of the fleet link:
// those wait for it to return.
func (d *Dialed) Open(certificate string, now time.Time, shut func()) (*workercheck.Link, error) {
	d.mu.Lock()
	key := d.key
	if d.opened {
		key = nil
	}
	d.seen, d.opened = true, true
	d.mu.Unlock()
	switch {
	case shut == nil:
		return nil, errors.New("fleet sessions: a link needs what shuts its connection")
	case key == nil:
		return nil, errors.New("fleet sessions: the connection proved no host key, or opened its link before")
	}
	l, err := d.sessions.openLink(d.target, certificate, key, now, shut)
	d.sessions.shutCut(false)
	return l, err
}

func (s *Sessions) openLink(target workercheck.DialTarget, certificate string, hostKey []byte, now time.Time, shut func()) (*workercheck.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch err := s.open(now); {
	case err != nil:
		return nil, err
	case s.denyPending:
		return nil, errors.New("fleet sessions: this machine's fleet link has not said that its deny list is in force")
	}
	// Held from before the checks know the link until its connection is
	// kept, so cutLink waits and finds it. The checks call cutLink with
	// none of the locks their OpenLinkFor takes.
	s.linksMu.Lock()
	defer s.linksMu.Unlock()
	l, _, err := s.worker.OpenLinkFor(target, certificate, hostKey, now)
	if err != nil {
		return nil, err
	}
	s.links[l] = &conn{shut: shut, done: make(chan struct{})}
	if s.fence != nil {
		s.fence.Watch(l.Team, now)
	}
	return l, nil
}

// CloseLink ends l, for a connection that ended or is to end. Every later
// call on it is refused.
func (s *Sessions) CloseLink(l *workercheck.Link) {
	s.worker.CloseLink(l)
	s.linksMu.Lock()
	c := s.cutLocked(l)
	s.linksMu.Unlock()
	if c != nil {
		s.shut(c, false)
	}
}

type linkKey struct{}

// WithLink attaches the link that Dialed.Open returned for the call's
// connection to ctx.
func WithLink(ctx context.Context, l *workercheck.Link) context.Context {
	return context.WithValue(ctx, linkKey{}, l)
}

// Team is the team a call acts for: that of the link it came on, while
// the worker's checks hold that link open. Nothing a call carries names
// the team. A link outlasts the fleet link's Serve and its keys: a
// controller goes on with what it has here until it is denied, its
// team's epoch rises or the session path is closed. Only a deny list the
// checks were handed and could not take holds it meanwhile.
func (s *Sessions) Team(ctx context.Context) (teamkey.Key, error) {
	l, err := s.link(ctx)
	if err != nil {
		return "", err
	}
	if !s.worker.Current(l) {
		return "", workercheck.ErrLinkClosed
	}
	return l.Team, nil
}

// link is the link ctx's call came on, while the session path takes
// calls. The checks say whether it is open.
func (s *Sessions) link(ctx context.Context) (*workercheck.Link, error) {
	l, _ := ctx.Value(linkKey{}).(*workercheck.Link)
	if l == nil {
		return nil, errors.New("fleet sessions: the call came on no link of a team's controller")
	}
	s.mu.Lock()
	err := s.open(time.Now())
	s.mu.Unlock()
	s.shutCut(false)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// MayStart is nil once this machine holds team to limits: the last time
// the checks set them, since this start, it took them, and it took the
// cell's settings whole the last time the checks set those, and its
// self-test says it may take a new VM. Whatever makes a team's VM asks
// first, for an assigned team as for any other; what answers a create
// again from its record does not.
func (s *Sessions) MayStart(team teamkey.Key) error {
	// The limits are read with mu held, so the self-test said yes while
	// they were in force, not before.
	s.mu.Lock()
	err := s.open(time.Now())
	if err == nil && !s.localReady {
		err = errors.New("fleet sessions: this machine's self-test has not said it may take a new VM")
	}
	if err == nil {
		err = s.limits.holds(team)
	}
	s.mu.Unlock()
	s.shutCut(false)
	return err
}
