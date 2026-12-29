//go:build linux

package localfleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerinventory"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	testMachine = "host-abc"
	testAddress = "server.example:2222"
	gib         = int64(1 << 30)
)

// site is a server with its issuer, its own controller and its placer.
type site struct {
	t      *testing.T
	dir    string
	host   ed25519.PrivateKey
	build  string
	issuer *Issuer
	stop   func()

	mu       sync.Mutex
	now      time.Time // zero reads the real clock
	machines []Machine
	placed   map[string]string
	measured Measure
	here     Load
	listErr  error
	// listed runs once, after the list was read and before it is answered.
	listed  func()
	removed []string

	control *workeradmission.Control[*conn]
	placer  *workerplacement.Placer
}

func (s *site) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now.IsZero() {
		return time.Now()
	}
	return s.now
}

func (s *site) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func newSite(t *testing.T) *site {
	t.Helper()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	build, err := fleetlink.BinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	s := &site{
		t: t, dir: t.TempDir(), host: host, build: build, placed: map[string]string{},
		machines: []Machine{{ID: testMachine, Name: "studio", Mode: modeJoined}},
		measured: Measure{MemoryAvailable: 1 << 40, MemoryFloor: 1 << 30, DiskFree: 1 << 40, DiskFloor: 1 << 30},
		here:     Load{Full: "not in this test"},
	}
	s.open()
	return s
}

// open starts the server's side, as a restart does.
func (s *site) open() {
	s.t.Helper()
	var err error
	if s.issuer, err = Open(Config{Dir: filepath.Join(s.dir, "issuer"), HostKey: s.host, Build: s.build, Now: s.clock, Machines: Machines{
		List: func(context.Context) ([]Machine, error) {
			s.mu.Lock()
			machines, listErr, listed := append([]Machine(nil), s.machines...), s.listErr, s.listed
			s.listed = nil
			s.mu.Unlock()
			if listed != nil {
				listed()
			}
			return machines, listErr
		},
		Remove: func(_ context.Context, machine string) error {
			s.set(func() { s.removed = append(s.removed, machine) })
			return nil
		},
		Placed: func(_ context.Context, session string) (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.placed[session], nil
		},
		Measured: func(string) (Measure, bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.measured, true
		},
		Linked: func(machine string) error {
			_, linkErr := s.control.Assigned(s.issuer.Scope(), machine)
			return linkErr
		},
		Here: func(context.Context) (Load, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.here, nil
		},
	}}); err != nil {
		s.t.Fatal(err)
	}
	scope := s.issuer.Scope()
	if s.control, err = workeradmission.NewControl[*conn](workeradmission.ControlConfig{
		Anchor: s.issuer.Anchor(), Scope: scope, HostKey: s.host.Public().(ed25519.PublicKey), Reader: Reader, Dir: s.admission(),
		Source: s.issuer.Source, Failed: func(readErr error) { s.t.Logf("read the view: %v", readErr) },
		Every: 50 * time.Millisecond, Timeout: 10 * time.Second, Rand: rand.Reader, Now: s.clock,
	}); err != nil {
		s.t.Fatal(err)
	}
	s.issuer.OnRenewed(func(machine, certificate string) { _ = s.control.Renew(machine, certificate) })
	if s.placer, err = workerplacement.Compose(workerplacement.Parts[*conn]{
		On:    true,
		Scope: workerplacement.Scope{Operator: scope.Operator, Cell: scope.Cell, Team: scope.Team, Controller: scope.ControllerKey, Epoch: int64(scope.Epoch)},
		Key:   s.host, Selector: s.issuer, Holder: s.issuer, Reservations: workerplacement.Dir(filepath.Join(s.dir, "reservations")), Links: s.control.Links,
		Limits: func(context.Context, workerplacement.Scope, workerplacement.Request) error { return nil },
		Unused: func(context.Context, workerplacement.Scope, string, int64) error { return nil },
		Called: func(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil },
		Now:    s.clock,
	}); err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { s.control.Run(ctx) })
	running.Go(func() { s.issuer.Run(ctx) })
	s.stop = func() {
		cancel()
		running.Wait()
	}
	s.t.Cleanup(s.stop)
}

func (s *site) admission() string {
	dir := filepath.Join(s.dir, "admission")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.t.Fatal(err)
	}
	return dir
}

func (s *site) mode(mode string) { s.set(func() { s.machines[0].Mode = mode }) }

func eventually(t *testing.T, what string, check func() error) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err = check(); err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

// conn is the machine's end of its worker link: its checks take each
// create, and no VM is made.
type conn struct {
	worker *workercheck.Worker
	link   *workercheck.Link
}

func (c *conn) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	st, err := placementv1.OpenStatement(statement, c.key())
	if err != nil {
		return nil, err
	}
	if _, err = c.worker.CreateUnderOrder(c.link, statement, workercheck.Request{
		Session: req.GetRunId(), Kind: st.Kind, Class: st.Class, Shape: st.Shape, EndsAt: st.EndBy.Time,
	}, time.Now()); err != nil {
		return nil, err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (c *conn) key() ed25519.PublicKey {
	key, _ := base64.RawURLEncoding.DecodeString(c.link.Controller)
	return key
}

func (c *conn) FirstBoot(context.Context, *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return nil, errors.New("this machine starts no VM")
}

// machineEnd is a joined machine: its data directory and its key.
type machineEnd struct {
	s   *site
	dir string
	key ed25519.PrivateKey
}

func (s *site) machine() *machineEnd {
	s.t.Helper()
	m := &machineEnd{s: s, dir: s.t.TempDir()}
	link, err := json.Marshal(hostlink.Link{Primary: testAddress, ServerID: "sid", HostID: testMachine})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, m.key, err = ed25519.GenerateKey(rand.Reader); err != nil {
		s.t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(m.key, "")
	if err != nil {
		s.t.Fatal(err)
	}
	for path, raw := range map[string][]byte{hostlink.LinkPath(m.dir): link, hostlink.KeyPath(m.dir): pem.EncodeToMemory(block)} {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			s.t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0o600); err != nil {
			s.t.Fatal(err)
		}
	}
	return m
}

// DialContext opens one channel of the machine's host connection.
func (m *machineEnd) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	near, far := net.Pipe()
	go m.s.issuer.ServeConn(context.WithoutCancel(ctx), Caller{Machine: testMachine, Key: m.key.Public().(ed25519.PublicKey)}, far)
	return near, nil
}

type noSlices struct{}

func (noSlices) TeamLimits(context.Context, teamkey.Key, operator.Limits) error { return nil }
func (noSlices) CellSettings(context.Context, workercheck.Settings) error       { return nil }
func (noSlices) TeamRemoved(context.Context, teamkey.Key) error                 { return nil }

// serve enrols the machine and reports it until stop, with the checks its
// documents go to.
func (m *machineEnd) serve() (worker *workercheck.Worker, stop func()) {
	t := m.s.t
	t.Helper()
	joined, err := fleetlink.Enrol(t.Context(), m.dir, testAddress, m.s.host.Public().(ed25519.PublicKey), m, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	keys := &fleetlink.LiveKeys{}
	worker, err = workercheck.New(workercheck.Config{
		Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID, Store: workercheck.FileStore{Path: filepath.Join(m.dir, "checks.json")},
		Enforcer: noSlices{}, StatementCreates: true, Identity: keys.Identity, Placement: keys.Placement, InventoryClock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- fleetlink.Serve(ctx, m.dir, fleetlink.Options{
			Dialer: m, Keys: keys, ApplyPolicy: worker.ApplyPolicy, ApplyAssignment: worker.ApplyAssignment, RemoveTeam: worker.RemoveTeam, ApplyDenyList: worker.ApplyDenyList,
			Machine: fleetlink.Machine{
				DataDir: m.dir, Host: hostprobe.Host{}, KVM: func() error { return nil }, Clock: func() error { return nil }, Build: fleetlink.BinarySHA256,
				Dial: func(context.Context, string) (time.Duration, error) { return 0, errors.New("there is no target") },
			},
			VMs: func(context.Context) (int, error) { return 0, nil }, Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 192, uint64(768 * gib), uint64(4096 * gib) },
		})
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Errorf("the machine stopped reporting: %v", serveErr)
		}
	})
	t.Cleanup(stop)
	return worker, stop
}

// link has the server's controller admit the machine under the order its
// checks hold, and the checks admit the controller.
func (m *machineEnd) link(worker *workercheck.Worker) (*conn, func() bool) {
	t := m.s.t
	t.Helper()
	c, shut := &conn{worker: worker}, make(chan struct{})
	eventually(t, "the machine's link was not admitted", func() error {
		targets := worker.DialTargets()
		if len(targets) != 1 {
			return errors.New("the machine holds no order to serve")
		}
		if targets[0].Address != testAddress {
			t.Fatalf("the machine is to dial %q, not the address it joined with", targets[0].Address)
		}
		_, joined, _, err := fleetlink.Enrolment(m.dir, time.Now())
		if err != nil {
			return err
		}
		if _, err = m.s.control.Open(workeradmission.Presented{
			PeerKey: m.key.Public().(ed25519.PublicKey), MachineCertificate: joined.MachineCertificate,
			OrderAction: workeradmission.Assign, OrderRef: targets[0].Ref, OrderEpoch: uint64(targets[0].Epoch), OrderSeq: uint64(targets[0].Seq),
		}, c, sync.OnceFunc(func() { close(shut) })); err != nil {
			return err
		}
		team, err := m.s.control.TeamCertificate(time.Now())
		if err != nil {
			return err
		}
		c.link, _, err = worker.OpenLinkFor(targets[0], team, m.s.host.Public().(ed25519.PublicKey), time.Now())
		return err
	})
	return c, func() bool {
		select {
		case <-shut:
			return true
		case <-time.After(time.Second):
			return false
		}
	}
}

func (m *machineEnd) publish(worker *workercheck.Worker) {
	t := m.s.t
	t.Helper()
	key, joined, certificate, err := fleetlink.Enrolment(m.dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e := joined.Endpoint
	e.Dialer = m
	shown, err := selfSigned(key)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := e.InventoryAs(tls.Certificate{Certificate: shown.Certificate, PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if err = workerinventory.New(worker, exchange, time.Now).Publish(t.Context(), workerinventory.Enrolment{
		Enrolment: inventoryv1.Enrolment{
			Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID, Certificate: inventoryv1.CertificateDigest(joined.MachineCertificate),
		},
		Key: key, NotAfter: certificate.NotAfter.Time,
	}); err != nil {
		t.Fatalf("publish what the machine holds: %v", err)
	}
	if err = exchange.HeldSnapshot(t.Context(), fleetlink.HeldWorker{
		Operator: joined.Operator, CellID: joined.CellID, WorkerID: joined.WorkerID, MachineCertificate: joined.MachineCertificate,
	}, func(context.Context) ([]fleetlink.HeldRecord, error) { return nil, nil }); err != nil {
		t.Fatalf("send the held status: %v", err)
	}
}

func (s *site) room() Load {
	return s.issuer.loadOf(s.machines[0], "", s.clock())
}

// A machine the server knows only by its host connection enrols, gets no
// order until a person turned it on, and then takes a session: the machine
// stored at its launch, a create the server's own controller sends on the
// admitted link, and room that is held until the machine shows the VM gone.
// Once the machine is withdrawn its link is cut and nothing assigns it
// again, also after a restart of the server.
func TestAJoinedMachineServesThisServersSessions(t *testing.T) {
	s := newSite(t)
	m := s.machine()
	worker, stop := m.serve()
	eventually(t, "the machine did not report", func() error {
		_, err := s.issuer.Report(testMachine)
		return err
	})
	need := Need{Session: "run-1", CPUMillis: 8000, MemoryBytes: 32 * gib, Among: []string{testMachine}}
	if why := s.issuer.TakesNone(t.Context(), testMachine); why != "" {
		t.Fatalf("a machine nobody turned on is said to take nothing: %q", why)
	}
	if targets := worker.DialTargets(); len(targets) != 0 {
		t.Fatalf("a machine nobody turned on is to serve %v", targets)
	}
	if at, err := s.issuer.Pick(t.Context(), need); err != nil || at != "" {
		t.Fatalf("Pick = %q, %v before the machine was turned on", at, err)
	}

	s.mode(modeAny)
	// The next report carries the order; a real machine sends one in 15 s.
	stop()
	worker, stop = m.serve()
	c, cut := m.link(worker)
	// Its first report says that its own checks have not ended.
	eventually(t, "the machine takes no session", func() error {
		if why := s.room().Full; why != "" {
			return errors.New(why)
		}
		return nil
	})
	at, err := s.issuer.Pick(t.Context(), need)
	if err != nil || at != testMachine {
		t.Fatalf("Pick = %q, %v; want the machine, the server being full", at, err)
	}
	if l := s.room(); l.UsedCPUMillis != 8000 || l.UsedMemoryBytes != 33*gib {
		t.Fatalf("a picked session holds %+v on the machine", l)
	}

	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: Class, EndBy: time.Now().Add(10 * 365 * 24 * time.Hour)}
	spec := &hostpb.HostSpec{Image: "standard:1", CpuLimit: 8, MemoryLimitBytes: 32 * gib}
	if _, err = s.placer.Select(t.Context(), want, spec); !errors.Is(err, workerplacement.ErrUnavailable) {
		t.Fatalf("Select of a session stored on this server = %v", err)
	}
	s.set(func() { s.placed["run-1"] = testMachine })
	// Off keeps what was given to the machine, and gives it nothing new.
	s.mode("off")
	r, err := s.placer.Select(t.Context(), want, spec)
	if err != nil || r.Worker != testMachine {
		t.Fatalf("Select = %+v, %v", r, err)
	}
	var refused pinRefused
	if _, err = s.issuer.Pick(t.Context(), Need{CPUMillis: 1000, MemoryBytes: gib, Pin: testMachine}); !errors.Is(err, ErrPinned) || !errors.As(err, &refused) || refused.name != "studio" {
		t.Fatalf("a pin to a machine that is off = %v", err)
	}
	s.mode(modeAny)
	if reply, createErr := s.placer.Create(t.Context(), want, spec); createErr != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("Create = %v, %v", reply, createErr)
	}
	if l := s.room(); l.UsedCPUMillis != 8000 || l.UsedMemoryBytes != 33*gib {
		t.Fatalf("one session, picked and created, holds %+v", l)
	}
	m.publish(worker)
	if l := s.room(); l.UsedCPUMillis != 8000 {
		t.Fatalf("a session the machine holds has %+v there", l)
	}
	if err = worker.Destroy(c.link, "run-1", 1); err != nil {
		t.Fatal(err)
	}
	m.publish(worker)
	if l := s.room(); l.UsedCPUMillis != 0 {
		t.Fatalf("a session that ended still holds %+v", l)
	}

	// A create that left is not taken back, and one that never did gives its
	// room back for good, though its window was never opened.
	if _, err = s.placer.Abandon(t.Context(), "run-1", 1); !errors.Is(err, workerplacement.ErrUnsettled) {
		t.Fatalf("Abandon of a create that left = %v", err)
	}
	s.set(func() { s.placed["run-2"] = testMachine })
	want.Session = "run-2"
	if _, err = s.placer.Select(t.Context(), want, spec); err != nil {
		t.Fatal(err)
	}
	if l := s.room(); l.UsedCPUMillis != 8000 {
		t.Fatalf("a held create has %+v", l)
	}
	s.set(func() { s.machines[0].SessionCap = 1 })
	next := Need{Session: "run-3", Pin: testMachine, CPUMillis: 1000, MemoryBytes: gib}
	s.issuer.mu.Lock()
	path := s.issuer.path
	s.issuer.path = filepath.Dir(path)
	s.issuer.mu.Unlock()
	_, err = s.placer.Abandon(t.Context(), "run-2", 1)
	s.issuer.mu.Lock()
	s.issuer.path = path
	s.issuer.mu.Unlock()
	if err == nil {
		t.Fatal("the issuer released a hold without saving it")
	}
	m.publish(worker)
	if _, err = s.issuer.Pick(t.Context(), next); !errors.Is(err, ErrPinned) {
		t.Fatalf("pin before the release was retried: %v", err)
	}
	for range 2 {
		if _, err = s.placer.Abandon(t.Context(), "run-2", 1); err != nil {
			t.Fatal(err)
		}
	}
	if l := s.room(); l.UsedCPUMillis != 0 {
		t.Fatalf("an abandoned create still holds %+v", l)
	}
	m.publish(worker)
	if at, err = s.issuer.Pick(t.Context(), next); err != nil || at != testMachine {
		t.Fatalf("pin after the release was retried: %q, %v", at, err)
	}
	s.issuer.Unpick(next.Session)
	if _, err = s.placer.Create(t.Context(), want, spec); err == nil {
		t.Fatal("an abandoned create left for its machine")
	}
	if _, err = worker.VM(c.link, "run-2"); !errors.Is(err, workercheck.ErrNoSuchSession) {
		t.Fatalf("the machine has the abandoned session: %v", err)
	}

	if err = s.issuer.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if assigned := s.issuer.Assigned(); len(assigned) != 1 {
		t.Fatalf("a machine the server still lists is no longer assigned: %v", assigned)
	}
	first := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	if err = s.issuer.Withdraw(t.Context(), testMachine, first, true); err != nil {
		t.Fatal(err)
	}
	if !cut() {
		t.Fatal("the link of a withdrawn machine is still open")
	}
	if err = s.issuer.Withdraw(t.Context(), testMachine, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	stop()
	s.open()
	if gone, stopped, ok, readErr := s.issuer.Withdrawn(testMachine); readErr != nil || !ok || !stopped || !gone.Equal(first) {
		t.Fatalf("after a restart the machine is withdrawn at %v, %v, %v; want %v", gone, ok, readErr, first)
	}
	if assigned := s.issuer.Assigned(); len(assigned) != 0 {
		t.Fatalf("a withdrawn machine is assigned: %v", assigned)
	}
	// The server went down before it recorded the removal.
	eventually(t, "the removal was not finished", func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.removed) == 0 || s.removed[0] != testMachine {
			return fmt.Errorf("removed %v", s.removed)
		}
		return nil
	})
	if _, err = s.issuer.enrolled(s.machines[0], call{Caller{testMachine, m.key.Public().(ed25519.PublicKey)}, testAddress}); err == nil {
		t.Fatal("a withdrawn machine was enrolled again")
	}
}

// byHand is a machine whose clock is the test's: it signs its calls itself.
type byHand struct {
	s           *site
	key         ed25519.PrivateKey
	certificate string
	seq         uint64
}

func (b *byHand) call() call {
	return call{Caller{testMachine, b.key.Public().(ed25519.PublicKey)}, testAddress}
}

func sealed(t *testing.T, key ed25519.PrivateKey, kind signed.Kind, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := signed.Seal(key, kind, raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func (b *byHand) report() error {
	b.seq++
	reply, err := b.s.issuer.report(b.s.t.Context(), b.call(), fleetv1.ReportRequest{WorkerID: testMachine, Report: sealed(b.s.t, b.key, signed.WorkerReport, fleetv1.Report{
		Version: 1, WorkerID: testMachine, MachineCertificate: b.certificate, Seq: b.seq, IssuedAt: signed.At(b.s.clock()), State: fleetv1.StateReady,
		Cores: 8, MemoryBytes: uint64(64 * gib), BuildSHA256: b.s.build,
	})})
	if err == nil {
		b.certificate = reply.MachineCertificate
	}
	return err
}

// A link outlives the machine certificate it opened with: the renewed one
// is put on it, and creates go on. A machine that was away until its
// certificate ran out still reports and is given another, and one that
// shows a certificate of nobody's is refused.
func TestCertificatesAreRenewedUnderAnOpenLinkAndAfterAnAbsence(t *testing.T) {
	s := newSite(t)
	start := time.Now()
	s.set(func() { s.now, s.machines[0].Mode = start, modeAny })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := &byHand{s: s, key: key}
	st, err := s.issuer.enrolled(s.machines[0], b.call())
	if err != nil {
		t.Fatal(err)
	}
	b.certificate = st.Machines[testMachine].Certificate.Envelope
	brought, order := b.certificate, st.Machines[testMachine]
	cut := make(chan struct{})
	eventually(t, "the link was not admitted", func() error {
		_, openErr := s.control.Open(workeradmission.Presented{
			PeerKey: key.Public().(ed25519.PublicKey), MachineCertificate: brought,
			OrderAction: workeradmission.Assign, OrderRef: order.OrderRef, OrderEpoch: epoch, OrderSeq: uint64(order.OrderSeq),
		}, &conn{}, func() { close(cut) })
		return openErr
	})
	for hours := 13; hours <= 26; hours += 13 {
		s.set(func() { s.now = start.Add(time.Duration(hours) * time.Hour) })
		if err = b.report(); err != nil {
			t.Fatalf("report after %d hours: %v", hours, err)
		}
		eventually(t, fmt.Sprintf("a create after %d hours", hours), func() error {
			_, assignErr := s.control.Assigned(s.issuer.Scope(), testMachine)
			return assignErr
		})
	}
	if b.certificate == brought {
		t.Fatal("the certificate was never renewed")
	}

	s.set(func() { s.now = start.Add(30 * 24 * time.Hour) })
	away := b.certificate
	if err = b.report(); err != nil || b.certificate == away {
		t.Fatalf("a machine that was away for a month is answered %v", err)
	}
	b.certificate = strings.Replace(brought, ".", "A.", 1)
	var refused *refusal
	if err = b.report(); !errors.As(err, &refused) || refused.code != "denied" {
		t.Fatalf("a report with a certificate nobody issued = %v", err)
	}

	select {
	case <-cut:
		t.Fatal("the link was cut while its machine was assigned")
	default:
	}
	// Removed by another process: the server's list has it no longer.
	s.set(func() { s.machines = nil })
	if err = s.issuer.Settle(t.Context()); err != nil || len(s.issuer.Assigned()) != 0 {
		t.Fatalf("a machine the server lists no longer is assigned still: %v, %v", s.issuer.Assigned(), err)
	}
	<-cut
}

// Launches at once spread over the places with room, by the share each
// place would give the session, the server among them.
func TestPicksSpreadOverThePlacesWithRoom(t *testing.T) {
	s := newSite(t)
	s.set(func() {
		s.machines = []Machine{{ID: testMachine, Name: "studio", Mode: modeAny}, {ID: "host-off", Name: "attic", Mode: "off"}}
		s.here = Load{CPUMillis: 32000, MemoryBytes: 256 * gib}
	})
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := &byHand{s: s, key: key}
	st, err := s.issuer.enrolled(s.machines[0], b.call())
	if err != nil {
		t.Fatal(err)
	}
	b.certificate = st.Machines[testMachine].Certificate.Envelope
	if err = b.report(); err != nil {
		t.Fatal(err)
	}
	s.issuer.cfg.Machines.Linked = func(string) error { return nil }
	s.issuer.mu.Lock()
	l := s.issuer.live[testMachine]
	l.report.Cores, l.report.MemoryBytes = 192, uint64(768*gib)
	s.issuer.live[testMachine] = l
	s.issuer.mu.Unlock()
	need := Need{CPUMillis: 8000, MemoryBytes: 16 * gib, Among: []string{testMachine, "host-off"}}
	count := func(n int) map[string]int {
		got := map[string]int{}
		for range n {
			at, pickErr := s.issuer.Pick(t.Context(), need)
			if pickErr != nil {
				t.Fatal(pickErr)
			}
			got[at]++
		}
		return got
	}
	// 192 CPUs beside 32: the sixth of the CPUs gets about a sixth.
	if got := count(14); got[testMachine] != 12 || got[""] != 2 {
		t.Fatalf("14 launches went to %v", got)
	}
	s.set(func() { s.machines[0].SessionCap = 12 })
	if got := count(1); got[""] != 1 {
		t.Fatalf("a launch past the machine's limit went to %v", got)
	}
	_, err = s.issuer.Pick(t.Context(), Need{CPUMillis: 1000, MemoryBytes: gib, Pin: testMachine})
	if err == nil || err.Error() != "studio cannot take this session: it holds 12 sessions, its limit" {
		t.Fatalf("a pin past the limit = %v", err)
	}
	if at, serverErr := s.issuer.Pick(t.Context(), Need{Pin: "server", Among: []string{testMachine}}); serverErr != nil || at != "" {
		t.Fatalf("a pin to the server = %q, %v", at, serverErr)
	}
	// A session that asks for more CPUs than there are gets those there are.
	s.set(func() { s.machines[0].SessionCap = 0 })
	big := Need{CPUMillis: 400000, MemoryBytes: gib, Pin: testMachine}
	if at, bigErr := s.issuer.Pick(t.Context(), big); bigErr != nil || at != testMachine {
		t.Fatalf("a session of 400 CPUs = %q, %v; want the machine of 192", at, bigErr)
	}
	if used := s.room().UsedCPUMillis; used != 12*8000+192000 {
		t.Fatalf("it counts for %d thousandths of a CPU beside 12 sessions of 8 CPUs", used)
	}
	if why := s.issuer.TakesNone(t.Context(), testMachine); why != "" {
		t.Fatalf("a machine with room is said to take nothing: %q", why)
	}
	report := func(state, reason string) {
		s.issuer.mu.Lock()
		defer s.issuer.mu.Unlock()
		l := s.issuer.live[testMachine]
		l.report.State, l.report.Reason = state, reason
		s.issuer.live[testMachine] = l
	}
	report(fleetv1.StateTesting, fleetv1.ReasonSessionImage)
	if _, err = s.issuer.Pick(t.Context(), big); err == nil || err.Error() != "studio cannot take this session: it is still copying the image its sessions start from" {
		t.Fatalf("a pin to a machine without the session image = %v", err)
	}
	report(fleetv1.StateReady, "")
	s.set(func() { s.measured.DiskFree = 0 })
	if why := s.issuer.TakesNone(t.Context(), testMachine); why != "Takes no new session: its disk is full." {
		t.Fatalf("a machine with a full disk is said to take nothing because %q", why)
	}
	if got := count(1); got[""] != 1 {
		t.Fatalf("a launch went to a machine with a full disk: %v", got)
	}
}

// A server whose host key was replaced starts while no machine was ever
// enrolled, and does not where its machines know it by the old one. Its
// private keys are for its own user only.
func TestTheKeysStayWithTheServerThatMadeThem(t *testing.T) {
	s := newSite(t)
	dir := filepath.Join(s.dir, "issuer")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 || len(entries) != 5 {
		t.Fatalf("the issuer's directory is %v with %d files, %v", info.Mode(), len(entries), err)
	}
	for _, e := range entries {
		if info, err = e.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, %v", e.Name(), info.Mode(), err)
		}
	}
	cfg := s.issuer.cfg
	if _, cfg.HostKey, err = ed25519.GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	again, err := Open(cfg)
	if err != nil {
		t.Fatalf("a server with no machine and a new host key: %v", err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = again.enrolled(s.machines[0], (&byHand{s: s, key: key}).call()); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(s.issuer.cfg); err == nil {
		t.Fatal("a server opened the machines of another host key")
	}
	if err = os.Remove(filepath.Join(dir, "identity.key")); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(cfg); err == nil {
		t.Fatal("a missing key was made anew under documents the old one signed")
	}
}

// enrol is a machine of the site with its clock and calls in the test's
// hands, enrolled and turned on.
func (s *site) enrol() *byHand {
	s.t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mode(modeAny)
	b := &byHand{s: s, key: key}
	st, err := s.issuer.enrolled(s.machines[0], b.call())
	if err != nil {
		s.t.Fatal(err)
	}
	b.certificate = st.Machines[testMachine].Certificate.Envelope
	return b
}

// What a machine stages ahead of a snapshot is kept up to a size. Past it a
// batch is refused, nothing of it is stored, and the machine may start its
// chain again.
func TestAMachineStagesEventsUpToASize(t *testing.T) {
	s := newSite(t)
	b := s.enrol()
	who := inventoryv1.Enrolment{Operator: operatorName, Cell: cellName, Worker: testMachine, Certificate: inventoryv1.CertificateDigest(b.certificate)}
	stage := func(chain inventoryv1.Staged) (inventoryv1.Staged, error) {
		t.Helper()
		nonce := make([]byte, inventoryv1.NonceBytes)
		if _, err := rand.Read(nonce); err != nil {
			t.Fatal(err)
		}
		now := signed.At(time.Now())
		ask, err := inventoryv1.SignRequest(b.key, inventoryv1.Request{
			Version: 1, Op: inventoryv1.OpChallenge, For: inventoryv1.OpStage, Enrolment: who, Nonce: base64.RawURLEncoding.EncodeToString(nonce), IssuedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := s.issuer.inventoryRequest(t.Context(), b.call(), inventoryv1.RequestBody{WorkerID: testMachine, Request: ask})
		if err != nil {
			t.Fatal(err)
		}
		var events []inventoryv1.Event
		for n := range uint64(10) {
			events = append(events, inventoryv1.Event{N: chain.Through + n + 1, Type: inventoryv1.EventRefuse, At: now, Identity: inventoryv1.Identity{
				Team: "t", Session: strings.Repeat("s", 100<<10), Generation: 1, Kind: "session", Epoch: 1, Source: inventoryv1.Source{GrantID: strings.Repeat("a", 16)},
			}})
		}
		h, bodies, err := inventoryv1.SignBatch(b.key, inventoryv1.Header{
			Version: 1, Op: inventoryv1.OpStage, Enrolment: who, Challenge: reply.Challenge, Staged: chain, Cursor: chain.Through + 10, CapturedAt: now,
		}, inventoryv1.Batch{Version: 1, Events: events})
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range bodies {
			if _, err = s.issuer.inventoryPart(t.Context(), b.call(), body); err != nil {
				return chain, err
			}
		}
		return h.Chained(), nil
	}
	var (
		chain  inventoryv1.Staged
		err    error
		before []byte
	)
	for n := 0; err == nil; n++ {
		if n > maxStaged>>20+1 {
			t.Fatalf("%d batches of about 1 MiB were kept", n)
		}
		if before, err = os.ReadFile(s.issuer.path); err != nil {
			t.Fatal(err)
		}
		chain, err = stage(chain)
	}
	var refused *refusal
	if !errors.As(err, &refused) || refused.code != "conflict" {
		t.Fatalf("a batch past the limit = %v", err)
	}
	if after, readErr := os.ReadFile(s.issuer.path); readErr != nil || !bytes.Equal(before, after) {
		t.Fatalf("a refused batch changed the stored state from %d to %d bytes, %v", len(before), len(after), readErr)
	}
	if _, err = stage(inventoryv1.Staged{}); err != nil {
		t.Fatalf("a chain started again = %v", err)
	}
}

// A machine whose address changes gets one order for it, and one that
// names another at every call does not have an order signed each time.
func TestAChangingAddressIsOrderedOnceInAWhile(t *testing.T) {
	s := newSite(t)
	start := time.Now()
	s.set(func() { s.now = start })
	b := s.enrol()
	at := func(address string) string {
		t.Helper()
		c := b.call()
		c.host = address
		st, err := s.issuer.enrolled(s.machines[0], c)
		if err != nil {
			t.Fatal(err)
		}
		return st.Machines[testMachine].OrderRef
	}
	first := at(testAddress)
	for n := range 20 {
		if at(fmt.Sprintf("other-%d.example:2222", n)) != first {
			t.Fatal("an order was signed for an address within a minute of the last")
		}
	}
	s.set(func() { s.now = start.Add(addressEvery) })
	moved := at("moved.example:2222")
	if moved == first || s.issuer.st.Machines[testMachine].Ordered != "moved.example:2222" {
		t.Fatal("a machine that moved is still ordered to the old address")
	}
}

// Every session that was picked for a machine gets its room there when its
// create is asked for, the last that fits included, whatever the machine
// measures by then. One more is not picked. A session that was not just
// picked is held to the room there is.
func TestAPickedSessionGetsItsRoom(t *testing.T) {
	s := newSite(t)
	b := s.enrol()
	if err := b.report(); err != nil {
		t.Fatal(err)
	}
	s.issuer.cfg.Machines.Linked = func(string) error { return nil }
	// The machine has 64 GiB, 1 of them kept free: three of 20 fit.
	need := Need{CPUMillis: 2000, MemoryBytes: 20 * gib, Among: []string{testMachine}}
	for n := range 4 {
		need.Session = fmt.Sprintf("run-%d", n)
		at, err := s.issuer.Pick(t.Context(), need)
		if want := map[bool]string{true: testMachine}[n < 3]; err != nil || at != want {
			t.Fatalf("pick %d = %q, %v; want %q", n+1, at, err, want)
		}
	}
	// The first VMs are up by the time the last is asked for.
	s.set(func() { s.measured.MemoryAvailable = uint64(10 * gib) })
	scope := s.issuer.Scope()
	hold := func(n int) error {
		session := fmt.Sprintf("run-%d", n)
		s.set(func() { s.placed[session] = testMachine })
		_, err := s.issuer.Hold(t.Context(), workerplacement.HoldRequest{
			Version: 1, Cell: scope.Cell, Team: scope.Team, Controller: scope.ControllerKey, Epoch: epoch, Session: session, Generation: 1, Kind: "session",
			Class: Class, Shape: placementv1.Shape{CPUMillis: need.CPUMillis, MemoryBytes: need.MemoryBytes}, CreateID: fmt.Sprintf("%032d", n), EndBy: signed.At(time.Now().Add(time.Hour)),
		})
		return err
	}
	need.MemoryBytes = 30 * gib
	if err := hold(0); !errors.Is(err, workerplacement.ErrUnavailable) {
		t.Fatalf("a create larger than the room picked for it = %v; want unavailable", err)
	}
	need.MemoryBytes = 20 * gib
	for n := range 3 {
		if err := hold(n); err != nil {
			t.Fatalf("the create of picked session %d is refused: %v", n+1, err)
		}
	}
	if err := hold(3); !errors.Is(err, workerplacement.ErrUnavailable) {
		t.Fatalf("a create past the machine's room = %v", err)
	}
}

// Launches at once are given places one after the other: a machine with
// room for one session is given to one. A launch that ends before its choice
// was stored gives the place back.
func TestLaunchesAtOnceTakeOnePlaceEach(t *testing.T) {
	s := newSite(t)
	b := s.enrol()
	if err := b.report(); err != nil {
		t.Fatal(err)
	}
	s.issuer.cfg.Machines.Linked = func(string) error { return nil }
	// Each has read the machine's load by the time it looks at the second
	// one, and goes on only once the other has too, or a while has passed.
	both := make(chan struct{}, 2)
	s.set(func() {
		s.machines[0].SessionCap = 1
		s.machines = append(s.machines, Machine{ID: "host-later", Name: "attic", Mode: modeAny})
	})
	s.issuer.cfg.Machines.Measured = func(machine string) (Measure, bool) {
		if machine == "host-later" {
			both <- struct{}{}
			for deadline := time.Now().Add(300 * time.Millisecond); len(both) < 2 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
		}
		return s.measured, true
	}
	var (
		picking sync.WaitGroup
		given   [2]string
	)
	for n := range given {
		picking.Go(func() {
			at, err := s.issuer.Pick(t.Context(), Need{Session: fmt.Sprintf("run-%d", n), CPUMillis: 1000, MemoryBytes: gib, Among: []string{testMachine, "host-later"}})
			if err != nil {
				t.Error(err)
			}
			given[n] = at
		})
	}
	picking.Wait()
	if (given[0] == testMachine) == (given[1] == testMachine) {
		t.Fatalf("two launches at once were given %q and %q; want the machine once", given[0], given[1])
	}
	pin := Need{Session: "run-3", CPUMillis: 1000, MemoryBytes: gib, Pin: testMachine}
	if _, err := s.issuer.Pick(t.Context(), pin); !errors.Is(err, ErrPinned) {
		t.Fatalf("a pin to a machine that is given away = %v", err)
	}
	s.issuer.Unpick("run-9")
	if _, err := s.issuer.Pick(t.Context(), pin); !errors.Is(err, ErrPinned) {
		t.Fatalf("a pin after another session gave up = %v", err)
	}
	s.issuer.Unpick("run-0")
	s.issuer.Unpick("run-1")
	if at, err := s.issuer.Pick(t.Context(), pin); err != nil || at != testMachine {
		t.Fatalf("a pin once the launch gave up = %q, %v", at, err)
	}
}

// After a start nothing this server assigned before is in force until it
// read which machines are still joined.
func TestNothingIsAssignedBeforeTheMachinesAreRead(t *testing.T) {
	s := newSite(t)
	b := s.enrol()
	s.set(func() { s.listErr = errors.New("the database is locked") })
	s.open()
	opened := func() error {
		s.issuer.mu.Lock()
		m := *s.issuer.st.Machines[testMachine]
		s.issuer.mu.Unlock()
		_, err := s.control.Open(workeradmission.Presented{
			PeerKey: b.key.Public().(ed25519.PublicKey), MachineCertificate: b.certificate,
			OrderAction: workeradmission.Assign, OrderRef: m.OrderRef, OrderEpoch: epoch, OrderSeq: uint64(m.OrderSeq),
		}, &conn{}, func() {})
		return err
	}
	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if opened() == nil {
			t.Fatal("a machine's link was admitted before the joined machines were read")
		}
	}
	s.set(func() { s.listErr = nil })
	eventually(t, "the machine's link was not admitted once they were", opened)
}

// A machine that joins while the server compares its machines with its
// record is not taken for one that was removed.
func TestAMachineThatJoinsMeanwhileIsKept(t *testing.T) {
	s := newSite(t)
	<-s.issuer.settled
	joining := s.machines[0]
	s.set(func() {
		s.machines = nil
		s.listed = func() {
			s.set(func() { s.machines = []Machine{joining} })
			s.enrol()
		}
	})
	if err := s.issuer.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, gone, _ := s.issuer.Withdrawn(testMachine); gone {
		t.Fatal("a machine that joined during the comparison was withdrawn")
	}
}

// What was signed while the server's clock was ahead is signed again once
// it is set back: a machine refuses a document dated after its own clock.
func TestDocumentsDatedAheadAreSignedAgain(t *testing.T) {
	s := newSite(t)
	now := time.Now()
	s.set(func() { s.now = now.Add(time.Hour) })
	b := s.enrol()
	read := func() (deny fleetv1.DenyList, order workercheck.ServeOrder) {
		t.Helper()
		st, err := s.issuer.enrolled(s.machines[0], b.call())
		if err != nil {
			t.Fatal(err)
		}
		for doc, v := range map[string]any{st.DenyList: &deny, st.Machines[testMachine].Order: &order} {
			body, _, _ := strings.Cut(doc, ".")
			raw, decodeErr := base64.RawURLEncoding.DecodeString(body)
			if decodeErr != nil || json.Unmarshal(raw, v) != nil {
				t.Fatalf("read %q", doc)
			}
		}
		return deny, order
	}
	if err := s.issuer.Withdraw(t.Context(), "host-gone", now, false); err != nil {
		t.Fatal(err)
	}
	aheadDeny, aheadOrder := read()
	s.set(func() { s.now = now })
	deny, order := read()
	if deny.IssuedAt.After(now) || deny.Seq <= aheadDeny.Seq || len(deny.Workers) != 1 {
		t.Errorf("the deny list is number %d of %s naming %v, after number %d", deny.Seq, deny.IssuedAt, deny.Workers, aheadDeny.Seq)
	}
	if order.IssuedAt.After(now) || order.Seq <= aheadOrder.Seq {
		t.Errorf("the order is number %d of %s, after number %d", order.Seq, order.IssuedAt, aheadOrder.Seq)
	}
}

func TestConcurrentResumesShareTheMachinesRoom(t *testing.T) {
	s := newSite(t)
	b := s.enrol()
	if err := b.report(); err != nil {
		t.Fatal(err)
	}
	s.issuer.cfg.Machines.Linked = func(string) error { return nil }
	scope := s.issuer.Scope()
	const sessions = 64
	start := make(chan struct{})
	results := make(chan error, sessions)
	for n := range sessions {
		session := fmt.Sprintf("run-%d", n)
		s.set(func() { s.placed[session] = testMachine })
		go func() {
			<-start
			_, err := s.issuer.Hold(t.Context(), workerplacement.HoldRequest{
				Version: 1, Cell: scope.Cell, Team: scope.Team, Controller: scope.ControllerKey, Epoch: epoch, Session: session, Generation: 2, Kind: "session",
				Class: Class, Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 40 * gib}, CreateID: fmt.Sprintf("%032d", n), EndBy: signed.At(time.Now().Add(time.Hour)),
			})
			results <- err
		}()
	}
	close(start)
	held := 0
	for range sessions {
		if err := <-results; err == nil {
			held++
		} else if !errors.Is(err, workerplacement.ErrUnavailable) {
			t.Errorf("resume: %v", err)
		}
	}
	if held != 1 {
		t.Fatalf("held %d sessions of 40 GiB on a machine with 64 GiB; want one", held)
	}
}

func TestPlacementAcrossRestarts(t *testing.T) {
	for origin := range 2 {
		t.Run(fmt.Sprint(origin), func(t *testing.T) {
			sites := [2]*site{newSite(t), newSite(t)}
			var workers [2]*byHand
			connect := func(n int) {
				if err := workers[n].report(); err != nil {
					t.Fatal(err)
				}
				sites[n].issuer.cfg.Machines.Linked = func(string) error { return nil }
			}
			for n, s := range sites {
				workers[n] = s.enrol()
				connect(n)
				s.set(func() { s.placed["run-1"] = testMachine })
			}
			s, idle := sites[origin], sites[1-origin]
			scope := s.issuer.Scope()
			ask := workerplacement.HoldRequest{
				Version: 1, Cell: scope.Cell, Team: scope.Team, Controller: scope.ControllerKey, Epoch: epoch, Session: "run-1", Generation: 1, Kind: "session",
				Class: Class, Shape: placementv1.Shape{CPUMillis: 2000, MemoryBytes: 20 * gib}, CreateID: fmt.Sprintf("%032d", 1), EndBy: signed.At(s.clock().Add(time.Hour)),
			}
			s.set(func() { s.measured.MemoryAvailable = s.measured.MemoryFloor })
			for attempt := range 3 {
				if attempt == 2 {
					s.stop()
					s.open()
					connect(origin)
				}
				if _, err := s.issuer.Hold(t.Context(), ask); !errors.Is(err, workerplacement.ErrUnavailable) {
					t.Fatalf("attempt %d: %v, want unavailable", attempt, err)
				}
				if _, err := idle.issuer.Hold(t.Context(), ask); !errors.Is(err, workerplacement.ErrDenied) {
					t.Fatalf("idle issuer: %v, want denied", err)
				}
			}
			other := idle.issuer.Scope()
			local := ask
			local.Team, local.Controller, local.Cell = other.Team, other.ControllerKey, other.Cell
			if _, err := idle.issuer.Hold(t.Context(), local); err != nil {
				t.Fatal(err)
			}
			s.set(func() { s.measured.MemoryAvailable = uint64(64 * gib) })
			held, err := s.issuer.Hold(t.Context(), ask)
			if err != nil || held.Worker != testMachine || held.ID == "" {
				t.Fatalf("hold = %+v, %v", held, err)
			}
			if again, err := s.issuer.Hold(t.Context(), ask); err != nil || again != held {
				t.Fatalf("retry = %+v, %v, want %+v", again, err, held)
			}
		})
	}
}
