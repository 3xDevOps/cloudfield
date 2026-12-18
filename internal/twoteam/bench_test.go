package twoteam

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	operatorName = "example"
	cell         = "cell-a"
	worker       = "w1"
	gib          = int64(1) << 30
)

var (
	start = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	// limits is the largest shape a team's limits in newBench allow.
	limits = workercheck.Shape{CPUMillis: 8000, MemoryBytes: 16 * gib}
)

// memStore keeps a worker's state as a restart would find it.
type memStore struct {
	mu    sync.Mutex
	state workercheck.State
	// fail makes every Save an error.
	fail bool
}

func (m *memStore) Load() (workercheck.State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, nil
}

func (m *memStore) Save(s workercheck.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("the disk is full")
	}
	m.state = s
	return nil
}

// machine records every act on a team's slice or taps, in order, as
// "<act> <team>". unconfirmed makes that team's freeze fail to confirm.
type machine struct {
	mu          sync.Mutex
	acts        []string
	frozen      map[teamkey.Key]bool
	unconfirmed teamkey.Key
}

func (m *machine) act(what string, key teamkey.Key) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.acts = append(m.acts, what+" "+key.String())
}

func (m *machine) Freeze(_ context.Context, key teamkey.Key) error {
	m.act("freeze", key)
	m.mu.Lock()
	defer m.mu.Unlock()
	if key == m.unconfirmed {
		return errors.New("not frozen in time")
	}
	m.frozen[key] = true
	return nil
}

func (m *machine) Thaw(key teamkey.Key) error {
	m.act("thaw", key)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frozen[key] = false
	return nil
}

func (m *machine) BlockNew(key teamkey.Key) error { m.act("block", key); return nil }
func (m *machine) Cut(key teamkey.Key) error      { m.act("cut", key); return nil }
func (m *machine) Restore(key teamkey.Key) error  { m.act("restore", key); return nil }

// on is every act on key's slice or taps so far.
func (m *machine) on(key teamkey.Key) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var acts []string
	for _, a := range m.acts {
		if len(a) > len(key) && a[len(a)-len(key):] == key.String() {
			acts = append(acts, a[:len(a)-len(key)-1])
		}
	}
	return acts
}

func (m *machine) isFrozen(key teamkey.Key) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.frozen[key]
}

// enforcer records what the worker puts in force on the machine, in
// order. fail, when set, is what every call returns.
type enforcer struct {
	mu       sync.Mutex
	acts     []string
	limits   map[teamkey.Key]operator.Limits
	settings workercheck.Settings
	fail     error
	// during, when set, runs while a team's units are being removed.
	during func()
}

func (e *enforcer) act(what string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fail != nil {
		return e.fail
	}
	e.acts = append(e.acts, what)
	return nil
}

func (e *enforcer) TeamLimits(_ context.Context, team teamkey.Key, l operator.Limits) error {
	err := e.act("limits " + team.String())
	if err == nil {
		e.limits[team] = l
	}
	return err
}

func (e *enforcer) CellSettings(_ context.Context, s workercheck.Settings) error {
	err := e.act("settings")
	if err == nil {
		e.settings = s
	}
	return err
}

func (e *enforcer) TeamRemoved(_ context.Context, team teamkey.Key) error {
	if e.during != nil {
		e.during()
	}
	return e.act("removed " + team.String())
}

// done is every act so far, and forgets them.
func (e *enforcer) done() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	acts := e.acts
	e.acts = nil
	return acts
}

// controller is one team's fake controller. name is its public key as a
// team certificate writes it.
type controller struct {
	team    teamkey.Key
	name    string
	key     ed25519.PrivateKey
	hostKey []byte
	epoch   int64
}

func newController(t *testing.T, team teamkey.Key, epoch int64) controller {
	key := newKey(t)
	public := key.Public().(ed25519.PublicKey)
	return controller{team: team, name: base64.RawURLEncoding.EncodeToString(public), key: key, hostKey: public, epoch: epoch}
}

// bench is one worker and what signs for it.
type bench struct {
	t         *testing.T
	identity  ed25519.PrivateKey
	placement ed25519.PrivateKey
	limits    ed25519.PrivateKey
	store     *memStore
	w         *workercheck.Worker
	m         *machine
	e         *enforcer
	fence     *workercheck.Fence
	a, b      controller
	grants    int
	// statements sets the worker to take creates under a serve order.
	statements bool
	// slices, when set, is the machine the worker puts documents in force
	// on, in place of e.
	slices workercheck.Enforcer
	// local is the limits of a team with no limits document.
	local func(teamkey.Key) operator.Limits
	// closed is every link a fleet document closed.
	closed []*workercheck.Link
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// newBench is a worker that teams A and B are assigned to at epoch 7,
// each with limits of 8 vCPUs and 16 GiB.
func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{
		t: t, identity: newKey(t), placement: newKey(t), limits: newKey(t), store: &memStore{},
		a: newController(t, "taaaaaaaaaaaa", 7), b: newController(t, "tbbbbbbbbbbbb", 7),
	}
	b.restart()
	for _, c := range []controller{b.a, b.b} {
		if err := b.assign(b.serve(c.team, c.epoch, 1)); err != nil {
			t.Fatalf("serve order for %s: %v", c.team, err)
		}
		if err := b.policy(signed.Limits, b.limitsOf(c.team, 1, nil)); err != nil {
			t.Fatalf("limits for %s: %v", c.team, err)
		}
	}
	b.e.done()
	return b
}

func public(keys ...ed25519.PrivateKey) func(time.Time) []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, key := range keys {
		out = append(out, key.Public().(ed25519.PublicKey))
	}
	return func(time.Time) []ed25519.PublicKey { return out }
}

// restart is the worker's agent starting again on what it stored, as far
// as putting it in force again.
func (b *bench) restart() {
	b.t.Helper()
	b.boot()
	if err := b.w.Reconcile(context.Background()); err != nil {
		b.t.Fatal(err)
	}
	b.e.done()
}

// boot is restart before the agent has put anything in force.
func (b *bench) boot() {
	b.t.Helper()
	b.e = &enforcer{limits: map[teamkey.Key]operator.Limits{}}
	on := workercheck.Enforcer(b.e)
	if b.slices != nil {
		on = b.slices
	}
	w, err := workercheck.New(workercheck.Config{
		Operator: operatorName, Cell: cell, Worker: worker,
		Identity: public(b.identity), Placement: public(b.placement),
		Store: b.store, Enforcer: on, StatementCreates: b.statements, LocalLimits: b.local,
		Closed: func(l *workercheck.Link) { b.closed = append(b.closed, l) },
	})
	if err != nil {
		b.t.Fatal(err)
	}
	b.w = w
	b.m = &machine{frozen: map[teamkey.Key]bool{}}
	if b.fence, err = workercheck.NewFence(workercheck.DefaultFenceTimes, b.m, b.m); err != nil {
		b.t.Fatal(err)
	}
}

// order is a serve order for team: action at epoch, numbered seq.
func (b *bench) order(team teamkey.Key, action string, epoch, seq int64) string {
	o := workercheck.ServeOrder{
		Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, TeamID: team.String(), Epoch: epoch,
		Action: action, Seq: seq, IssuedAt: signed.At(start),
	}
	if action == workercheck.ActionAssign {
		o.Address = "ctl.test:22"
	}
	return checktest.Sign(b.identity, signed.ServeOrder, o)
}

func (b *bench) serve(team teamkey.Key, epoch, seq int64) string {
	return b.order(team, workercheck.ActionAssign, epoch, seq)
}

// removal is the machine order id that removes team after its withdrawal
// numbered seq at epoch.
func (b *bench) removal(id string, team teamkey.Key, epoch, seq int64) string {
	return checktest.Sign(b.placement, signed.MachineOrder, workercheck.RemoveTeamOrder{
		Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, OrderID: id, Action: workercheck.ActionRemoveTeam,
		TeamID: team.String(), Epoch: epoch, WithdrawalSeq: seq, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(10 * time.Minute)),
	})
}

// limitsOf is team's limits document numbered seq, issued at start for 24
// hours: 8 vCPUs and 16 GiB, after change.
func (b *bench) limitsOf(team teamkey.Key, seq uint64, change func(*limitsv1.Document)) string {
	d := limitsv1.Document{
		Version: 1, MinReader: 1, Operator: operatorName, TeamID: team.String(), Seq: seq,
		IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(24 * time.Hour)),
		Limits: operator.Limits{AwakeSessions: 5, VCPUs: 8, MemoryBytes: 16 * gib, DiskBytes: 100 * gib},
	}
	if change != nil {
		change(&d)
	}
	return checktest.Sign(b.limits, signed.Limits, d)
}

// assign hands the worker a serve order as its fleet link does, with the
// identity key in force.
func (b *bench) assign(envelope string) error {
	return b.w.ApplyAssignment(context.Background(), operatorName, cell, string(signed.ServeOrder), envelope, public(b.identity)(start), start)
}

// denied hands the worker a deny list as its fleet link does, with the
// identity key in force.
func (b *bench) denied(envelope string) error {
	return b.w.ApplyDenyList(context.Background(), operatorName, cell, string(signed.DenyList), envelope, public(b.identity)(start), start)
}

// remove hands the worker a machine order as its fleet link does at now,
// with the placement key in force.
func (b *bench) remove(order string, now time.Time) error {
	return b.w.RemoveTeam(context.Background(), operatorName, cell, string(signed.MachineOrder), order, public(b.placement)(now), now)
}

// policy hands the worker a document as its fleet link does, with the
// limits key in force.
func (b *bench) policy(kind signed.Kind, envelope string) error {
	return b.w.ApplyPolicy(context.Background(), operatorName, cell, string(kind), envelope, public(b.limits)(start), start)
}

// cert is c's team certificate, issued at start for 24 hours, after
// change.
func (b *bench) cert(c controller, change func(*workercheck.TeamCertificate)) string {
	cert := workercheck.TeamCertificate{
		Version: 1, Operator: operatorName, CellID: cell, TeamID: c.team.String(), Epoch: c.epoch, PublicKey: c.name,
		IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(24 * time.Hour)),
	}
	if change != nil {
		change(&cert)
	}
	return checktest.Sign(b.identity, signed.TeamCertificate, cert)
}

// link opens c's link at start and fails the test when it is refused: the
// control every refusal in this suite stands beside.
func (b *bench) link(c controller) *workercheck.Link {
	b.t.Helper()
	l, _, err := b.w.OpenLink(b.cert(c, nil), c.hostKey, start)
	if err != nil {
		b.t.Fatalf("control: a valid certificate of %s was refused: %v", c.team, err)
	}
	return l
}

// req is the create of session that grant and statement cover.
func req(session string) workercheck.Request {
	return workercheck.Request{
		Session: session, Kind: "session", Class: "std",
		Shape:  workercheck.Shape{CPUMillis: 2000, MemoryBytes: 4 * gib},
		EndsAt: start.Add(time.Hour),
	}
}

func (b *bench) id() string {
	b.grants++
	return fmt.Sprintf("id%014d", b.grants)
}

// grant is a fresh grant for generation 1 of session for c on this
// worker, issued at start, after change.
func (b *bench) grant(c controller, session string, change func(*placementv1.Grant)) string {
	return b.grantBy(b.placement, c, session, change)
}

// grantBy is grant signed with key. It signs what change leaves, valid or
// not: the worker is what refuses.
func (b *bench) grantBy(key ed25519.PrivateKey, c controller, session string, change func(*placementv1.Grant)) string {
	g := placementv1.Grant{
		Version: 1, KeyID: placementv1.KeyID(key.Public().(ed25519.PublicKey)),
		Cell: cell, Worker: worker, Team: c.team.String(), Controller: c.name, Epoch: c.epoch,
		Session: session, Kind: "session", Class: "std", Generation: 1,
		Shape: workercheck.Shape{CPUMillis: 4000, MemoryBytes: 8 * gib}, EndBy: signed.At(start.Add(2 * time.Hour)),
		GrantID: b.id(), IssuedAt: signed.At(start), CreateBy: signed.At(start.Add(60 * time.Second)),
	}
	if change != nil {
		change(&g)
	}
	return checktest.Sign(key, signed.PlacementGrant, g)
}

// statement is c's own create statement for generation 1 of session
// under the serve order or lease numbered seq, issued at start, after
// change.
func (b *bench) statement(c controller, session, under string, seq int64, change func(*placementv1.Statement)) string {
	s := placementv1.Statement{
		Version: 1, Cell: cell, Worker: worker, Team: c.team.String(), Controller: c.name, Epoch: c.epoch, Under: under, Seq: seq,
		Session: session, Kind: "session", Class: "std", Generation: 1,
		Shape: workercheck.Shape{CPUMillis: 4000, MemoryBytes: 8 * gib}, EndBy: signed.At(start.Add(2 * time.Hour)),
		CreateID: b.id(), IssuedAt: signed.At(start), CreateBy: signed.At(start.Add(60 * time.Second)),
	}
	if change != nil {
		change(&s)
	}
	return checktest.Sign(c.key, signed.LeaseCreate, s)
}

// lease is a 12-hour lease numbered seq for c: one resident of class std
// on each of this worker and w2, after change.
func (b *bench) lease(c controller, seq int64, change func(*placementv1.Lease)) string {
	p := placementv1.Lease{
		Version: 1, Cell: cell, Team: c.team.String(), Epoch: c.epoch, Class: "std", Seq: seq,
		KeyID: placementv1.KeyID(b.placement.Public().(ed25519.PublicKey)), Workers: []placementv1.LeaseWorker{{Worker: worker, Residents: 1}, {Worker: "w2", Residents: 1}},
		IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(12 * time.Hour)),
	}
	if change != nil {
		change(&p)
	}
	return checktest.Sign(b.placement, signed.PlacementLease, p)
}

// create makes session for c on l and fails the test when it is refused.
func (b *bench) create(l *workercheck.Link, c controller, session string) {
	b.t.Helper()
	made, err := b.w.Create(l, b.grant(c, session, nil), req(session), start)
	if err != nil || made.Repeat {
		b.t.Fatalf("control: a valid create of %s for %s: repeat %v, %v", session, c.team, made.Repeat, err)
	}
}

// leased makes session for c on l under lease, numbered seq, and fails
// the test when it is refused.
func (b *bench) leased(l *workercheck.Link, c controller, session, lease string, seq int64) {
	b.t.Helper()
	made, err := b.w.CreateUnderLease(l, lease, b.statement(c, session, workercheck.UnderLease, seq, nil), req(session), start)
	if err != nil || made.Repeat {
		b.t.Fatalf("control: a valid create of %s under lease %d: repeat %v, %v", session, seq, made.Repeat, err)
	}
}

func refused(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", what, err, want)
	}
}

// refusedFor is refused for the checks the grant itself makes, which share
// one error: why names the one that must have fired.
func refusedFor(t *testing.T, what string, err error, why string) {
	t.Helper()
	if !errors.Is(err, workercheck.ErrGrant) || !strings.Contains(err.Error(), why) {
		t.Errorf("%s: got %v, want a refusal that says %q", what, err, why)
	}
}
