package twoteam

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	cell   = "cell-1"
	worker = "w1"
	gib    = int64(1) << 30
)

var (
	start  = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	limits = workercheck.Shape{CPUMillis: 8000, MemoryBytes: 16 * gib}
)

// memStore keeps a worker's state as a restart would find it.
type memStore struct {
	mu    sync.Mutex
	state workercheck.State
}

func (m *memStore) Load() (workercheck.State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, nil
}

func (m *memStore) Save(s workercheck.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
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

// controller is one team's fake controller.
type controller struct {
	team    teamkey.Key
	name    string
	key     ed25519.PrivateKey
	hostKey []byte
	epoch   int64
}

// bench is one worker and what signs for it.
type bench struct {
	t         *testing.T
	identity  ed25519.PrivateKey
	placement ed25519.PrivateKey
	store     *memStore
	w         *workercheck.Worker
	m         *machine
	fence     *workercheck.Fence
	a, b      controller
	grants    int
	// statements sets the worker to take creates under a serve order.
	statements bool
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// newBench is a worker with serve orders for teams A and B at epoch 7.
func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{
		t: t, identity: newKey(t), placement: newKey(t), store: &memStore{},
		a: controller{team: "taaaaaaaaaaaa", name: "ctl-a", key: newKey(t), epoch: 7},
		b: controller{team: "tbbbbbbbbbbbb", name: "ctl-b", key: newKey(t), epoch: 7},
	}
	b.a.hostKey, b.b.hostKey = b.a.key.Public().(ed25519.PublicKey), b.b.key.Public().(ed25519.PublicKey)
	b.restart()
	for _, c := range []controller{b.a, b.b} {
		if _, err := b.w.ServeOrder(workercheck.SourceFleet, b.serve(c.team, c.epoch, 1)); err != nil {
			t.Fatalf("serve order for %s: %v", c.team, err)
		}
	}
	return b
}

// restart is the worker's agent starting again on what it stored.
func (b *bench) restart() {
	b.t.Helper()
	w, err := workercheck.New(workercheck.Config{
		Cell: cell, Worker: worker,
		Identity:  b.identity.Public().(ed25519.PublicKey),
		Placement: b.placement.Public().(ed25519.PublicKey),
		Store:     b.store, StatementCreates: b.statements,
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

func (b *bench) serve(team teamkey.Key, epoch, seq int64) string {
	return checktest.Sign(b.identity, signed.ServeOrder, workercheck.ServeOrder{
		Version: 1, Cell: cell, Worker: worker, Team: team.String(), Address: "ctl.test:22", Epoch: epoch, Seq: seq,
	})
}

// cert is c's team certificate, issued at start for 24 hours, after
// change.
func (b *bench) cert(c controller, change func(*workercheck.TeamCertificate)) string {
	cert := workercheck.TeamCertificate{
		Version: 1, Cell: cell, Team: c.team.String(), Controller: c.name, HostKey: c.hostKey, Epoch: c.epoch,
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
func (b *bench) statement(c controller, session, under string, seq int64, change func(*workercheck.CreateStatement)) string {
	s := workercheck.CreateStatement{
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
func (b *bench) lease(c controller, seq int64, change func(*workercheck.PlacementLease)) string {
	p := workercheck.PlacementLease{
		Version: 1, Cell: cell, Team: c.team.String(), Epoch: c.epoch, Class: "std", Workers: []string{worker, "w2"}, Residents: 1, Seq: seq,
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
	made, err := b.w.Create(l, b.grant(c, session, nil), req(session), limits, start)
	if err != nil || made.Repeat {
		b.t.Fatalf("control: a valid create of %s for %s: repeat %v, %v", session, c.team, made.Repeat, err)
	}
}

// leased makes session for c on l under lease, numbered seq, and fails
// the test when it is refused.
func (b *bench) leased(l *workercheck.Link, c controller, session, lease string, seq int64) {
	b.t.Helper()
	made, err := b.w.CreateUnderLease(l, lease, b.statement(c, session, workercheck.UnderLease, seq, nil), req(session), limits, start)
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
