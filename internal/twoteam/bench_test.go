package twoteam

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
)

const (
	cell   = "cell-1"
	worker = "w1"
	gib    = int64(1) << 30
)

var (
	start  = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	limits = workercheck.Shape{VCPUs: 8, MemoryBytes: 16 * gib, DiskBytes: 32 * gib}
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
	epoch   uint64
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

func (b *bench) serve(team teamkey.Key, epoch, seq uint64) string {
	return checktest.Sign(b.identity, workercheck.KindServeOrder, workercheck.ServeOrder{
		Cell: cell, Worker: worker, Team: team.String(), Address: "ctl.test:22", Epoch: epoch, Seq: seq,
	})
}

// cert is c's team certificate, issued at start for 24 hours, after
// change.
func (b *bench) cert(c controller, change func(*workercheck.TeamCertificate)) string {
	cert := workercheck.TeamCertificate{
		Cell: cell, Team: c.team.String(), Controller: c.name, HostKey: c.hostKey, Epoch: c.epoch,
		IssuedAt: start, NotAfter: start.Add(24 * time.Hour),
	}
	if change != nil {
		change(&cert)
	}
	return checktest.Sign(b.identity, workercheck.KindTeamCertificate, cert)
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

// grant is a fresh grant for generation 1 of session for c on this
// worker, issued at start, after change.
func (b *bench) grant(c controller, session string, change func(*workercheck.PlacementGrant)) string {
	b.grants++
	g := workercheck.PlacementGrant{
		ID: fmt.Sprintf("grant-%d", b.grants), Cell: cell, Worker: worker, Team: c.team.String(), Epoch: c.epoch,
		Session: session, Generation: 1, Kind: "session", Class: "std",
		Shape:    workercheck.Shape{VCPUs: 4, MemoryBytes: 8 * gib, DiskBytes: 16 * gib},
		IssuedAt: start, CreateBy: start.Add(60 * time.Second),
	}
	if change != nil {
		change(&g)
	}
	return checktest.Sign(b.placement, workercheck.KindPlacementGrant, g)
}

// statement is c's own create statement for generation 1 of session
// under serve order seq, issued at start, after change.
func (b *bench) statement(c controller, session string, seq uint64, change func(*workercheck.CreateStatement)) string {
	b.grants++
	s := workercheck.CreateStatement{
		ID: fmt.Sprintf("create-%d", b.grants), Cell: cell, Worker: worker, Team: c.team.String(), Epoch: c.epoch, OrderSeq: seq,
		Session: session, Generation: 1, Kind: "session", Class: "std",
		Shape:    workercheck.Shape{VCPUs: 4, MemoryBytes: 8 * gib, DiskBytes: 16 * gib},
		IssuedAt: start, CreateBy: start.Add(60 * time.Second),
	}
	if change != nil {
		change(&s)
	}
	return checktest.Sign(c.key, workercheck.KindCreateStatement, s)
}

// create makes session for c on l and fails the test when it is refused.
func (b *bench) create(l *workercheck.Link, c controller, session string) {
	b.t.Helper()
	made, err := b.w.Create(l, b.grant(c, session, nil), limits, start)
	if err != nil || made.Repeat {
		b.t.Fatalf("control: a valid create of %s for %s: repeat %v, %v", session, c.team, made.Repeat, err)
	}
}

func refused(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", what, err, want)
	}
}
