//go:build linux

package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	workersOperator = "example-operator"
	workersCell     = "cell-1"
	workersTeam     = "tabcdefghijkl"
	workersReader   = "reader-1"
	workersRef      = "1111111111111111111111111111111111111111111111111111111111111111"
)

// workerEnd stands in for a worker's connection: it keeps each statement
// a create came with and answers every call as done.
type workerEnd struct {
	mu         sync.Mutex
	statements []string
	boots      int
	thaws      int
	aborts     int
	// admission and refuses are what Admitted answers.
	admission workercheck.Admission
	refuses   error
	// unmade is what Made answers beside them.
	unmade error
}

func (e *workerEnd) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.statements = append(e.statements, statement)
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (e *workerEnd) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.boots++
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (e *workerEnd) Admitted(context.Context, string, int64) (workercheck.Admission, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.admission, e.refuses
}

func (e *workerEnd) Made(context.Context, string, int64) (workercheck.Admission, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.admission, errors.Join(e.refuses, e.unmade)
}

func (e *workerEnd) Linked(context.Context) error { return nil }

func (e *workerEnd) Thaw(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.thaws++
	return nil
}

func (e *workerEnd) thawed() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.thaws
}

func (e *workerEnd) Abort() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.aborts++
}

// viewSource stands in for the current-state reader's client: it hands
// over its evidence with each read and answers with the one view it holds.
// Nothing here signs or verifies a view.
type viewSource struct {
	reports  workeradmission.Reports
	evidence workeradmission.Evidence
	view     workeradmission.View
}

type viewExchange struct{ s *viewSource }

func (viewExchange) Channel() string { return "channel-1" }
func (viewExchange) Peer() string    { return workersReader }
func (viewExchange) Close() error    { return nil }

func (x viewExchange) Current(_ context.Context, q workeradmission.Query) (workeradmission.Answer, error) {
	if err := x.s.reports.Evidence(x.s.evidence); err != nil {
		return workeradmission.Answer{}, err
	}
	head := x.s.view.Head
	head.Digest = sha256.Sum256([]byte("view"))
	return workeradmission.Answer{Query: q, Kind: workeradmission.Current, Head: head, Envelope: "view"}, nil
}

func (s *viewSource) Dial(context.Context) (workeradmission.Exchange, error) {
	return viewExchange{s}, nil
}

func (s *viewSource) Open(string, time.Time) (*workeradmission.View, error) {
	v := s.view
	return &v, nil
}

func (*viewSource) Confirm(context.Context, workeradmission.Answer) error { return nil }
func (*viewSource) Watch(ctx context.Context)                             { <-ctx.Done() }

// workerSite is a controller of one team with its signed limits applied, a
// selection service that gives worker w1 under order 5, and a reader's
// client whose view assigns w0 and w1 under that order.
type workerSite struct {
	t        *testing.T
	now      time.Time
	host     ed25519.PrivateKey
	identity ed25519.PrivateKey
	records  workerplacement.Dir
	source   *viewSource
	policy   *operator.Policy
	limits   *operator.SignedLimits
	issuer   *provisiontest.Issuer
	// selected counts the requests the selection service took, and used is
	// what the record of calls answers.
	selected atomic.Int32
	used     error
	peer     atomic.Pointer[x509.Certificate]
	// cfg is what the site's workers were made from.
	cfg WorkerSessions
	// selects is the worker the selection service gives: w1 unless set.
	selects atomic.Pointer[string]
	*workers[*workerEnd]
}

func newWorkerSite(t *testing.T) *workerSite {
	t.Helper()
	s := &workerSite{t: t, now: time.Now(), issuer: provisiontest.New(t)}
	s.issuer.Operator = workersOperator
	_, s.host, _ = ed25519.GenerateKey(nil)
	s.identity = s.issuer.Identity
	name := placementv1.ControllerName(s.host.Public().(ed25519.PublicKey))
	scope := workeradmission.Scope{Operator: workersOperator, Cell: workersCell, Team: workersTeam, ControllerKey: name, Epoch: 3}
	issued, until := signed.At(s.now.Add(-time.Hour)), signed.At(s.now.Add(23*time.Hour))
	s.source = &viewSource{
		evidence: workeradmission.Evidence{
			KeyCertificate: checktest.Sign(s.issuer.Root, signed.KeyCertificate, fleetv1.KeyCertificate{
				Version: fleetv1.Version, Operator: workersOperator, Purpose: fleetv1.PurposeIdentity, CellID: workersCell, Seq: 1,
				PublicKey: placementv1.ControllerName(s.identity.Public().(ed25519.PublicKey)), IssuedAt: issued, NotAfter: until,
			}),
			Floor: checktest.Sign(s.issuer.Root, signed.Floor, fleetv1.Floor{
				Version: fleetv1.Version, Operator: workersOperator, Purpose: fleetv1.PurposeIdentity, CellID: workersCell, MinSeq: 1,
			}),
			TeamCertificate: checktest.Sign(s.identity, signed.TeamCertificate, workercheck.TeamCertificate{
				Version: workercheck.Version, Operator: workersOperator, CellID: workersCell, TeamID: workersTeam, Epoch: 3,
				PublicKey: name, IssuedAt: issued, NotAfter: until,
			}),
			DenyList: checktest.Sign(s.identity, signed.DenyList, fleetv1.DenyList{
				Version: fleetv1.Version, Operator: workersOperator, CellID: workersCell, Seq: 1, IssuedAt: issued,
				Controllers: []string{}, Workers: []string{}, Teams: []string{},
			}),
		},
		view: workeradmission.View{
			Scope: scope, Head: workeradmission.Head{Revision: 1, Issuance: 1}, IssuedAt: s.now.Add(-time.Minute), ExpiresAt: s.now.Add(time.Hour),
			Complete: true, Workers: []workeradmission.Entry{
				{Worker: "w0", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 5, OrderRef: workersRef},
				{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 5, OrderRef: workersRef},
			},
		},
	}

	var err error
	if s.policy, err = operator.Open(filepath.Join(t.TempDir(), "operator.json"), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if s.limits, err = s.policy.BindSignedLimits(workersOperator, workersTeam, filepath.Join(t.TempDir(), "limits"), s.issuer.Anchor(), s.now); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/test/hold", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(workerplacement.Hold{Worker: "w1", Under: placementv1.UnderOrder, Seq: 5, OrderRef: workersRef, ID: workersRef})
	})
	selectWorker := func(w http.ResponseWriter, r *http.Request) {
		var q workerplacement.Request
		if decodeErr := json.NewDecoder(r.Body).Decode(&q); decodeErr != nil {
			http.Error(w, decodeErr.Error(), http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/test/select" {
			s.selected.Add(1)
		}
		worker := "w1"
		if set := s.selects.Load(); set != nil {
			worker = *set
		}
		_ = json.NewEncoder(w).Encode(workerplacement.Reply{OrderRef: workersRef, Statement: placementv1.Statement{
			Version: q.Version, Cell: q.Cell, Worker: worker, Team: q.Team, Controller: q.Controller, Epoch: q.Epoch,
			Under: placementv1.UnderOrder, Seq: 5, Session: q.Session, Kind: q.Kind, Class: q.Class, Generation: q.Generation,
			Shape: q.Shape, EndBy: q.EndBy, CreateID: q.CreateID, IssuedAt: q.IssuedAt, CreateBy: q.CreateBy,
		}})
	}
	mux.HandleFunc("/test/select", selectWorker)
	mux.HandleFunc("/test/finalize", selectWorker)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.peer.Store(r.TLS.PeerCertificates[0])
		mux.ServeHTTP(w, r)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pin := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)

	s.cfg = WorkerSessions{
		Anchor: s.issuer.Anchor(), Operator: workersOperator, Cell: workersCell, Team: workersTeam, Epoch: 3,
		Reader: fleetlink.Endpoint{Pin: workersReader},
		Source: func(r workeradmission.Reports) (workeradmission.Source, error) {
			s.source.reports = r
			return s.source, nil
		},
		Service:     fleetlink.Endpoint{URL: srv.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(pin[:])},
		Certificate: s.clientCertificate(s.host), Path: "/test/select",
	}
	dir := t.TempDir()
	s.records = workerplacement.Dir(filepath.Join(dir, "workers", "reservations"))
	s.workers, err = newWorkers[*workerEnd](s.cfg, dir, s.host, s.policy, func(context.Context, workerplacement.Scope, string, int64) error { return s.used }, noneCalled, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *workerSite) clientCertificate(key ed25519.PrivateKey) tls.Certificate {
	s.t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: s.now.Add(-time.Hour), NotAfter: s.now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		s.t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func (s *workerSite) checkPeer(want tls.Certificate) {
	s.t.Helper()
	if got := s.peer.Swap(nil); got == nil || !bytes.Equal(got.Raw, want.Certificate[0]) {
		s.t.Fatal("the service did not receive the current client certificate")
	}
}

// allow applies signed limits number seq to the team: at most 4 vCPUs and
// memory bytes for the team, with the operator's hold when held.
func (s *workerSite) allow(seq uint64, memory int64, held bool) {
	s.t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	issuer := *s.issuer
	issuer.CellID = ""
	doc := limitsv1.Document{
		Version: limitsv1.Version, MinReader: 1, Operator: workersOperator, TeamID: workersTeam, Seq: seq,
		IssuedAt: signed.At(s.now), NotAfter: signed.At(s.now.Add(24 * time.Hour)), Limits: limitsv1.Limits{VCPUs: 4, MemoryBytes: memory},
	}
	if held {
		doc.Hold = &limitsv1.Hold{ReasonCode: "test"}
	}
	certs := []string{issuer.Certificate(s.t, key, "limits", seq, s.now)}
	if err := s.limits.Apply(certs, checktest.Sign(key, signed.Limits, doc), s.now); err != nil {
		s.t.Fatal(err)
	}
}

// presents is what a connection of w1 brings.
func (s *workerSite) presents() workeradmission.Presented {
	s.t.Helper()
	return s.presentsAs("w1")
}

// presentsAs is what a connection of worker brings.
func (s *workerSite) presentsAs(worker string) workeradmission.Presented {
	s.t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	public := key.Public().(ed25519.PublicKey)
	return workeradmission.Presented{
		PeerKey: public, MachineCertificate: s.machineCertificate(worker, public),
		OrderAction: workeradmission.Assign, OrderRef: workersRef, OrderEpoch: 3, OrderSeq: 5,
	}
}

// machineCertificate is worker's machine certificate for the key public.
func (s *workerSite) machineCertificate(worker string, public ed25519.PublicKey) string {
	return checktest.Sign(s.identity, signed.MachineCertificate, fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: workersOperator, CellID: workersCell, WorkerID: worker,
		PublicKey: placementv1.ControllerName(public), Classes: []string{},
		IssuedAt: signed.At(s.now.Add(-time.Hour)), NotAfter: signed.At(s.now.Add(23 * time.Hour)),
	})
}

// link admits w1's connection end once the controller read its view, and
// returns what ends the link.
func (s *workerSite) link(end *workerEnd) (ended func()) {
	s.t.Helper()
	p, shown := s.presents(), s.source.evidence.TeamCertificate
	var err error
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var certificate string
		if certificate, ended, err = s.admit(p, end); err == nil {
			if certificate != shown {
				s.t.Fatalf("w1 was shown %q, not the controller's team certificate", certificate)
			}
			return ended
		}
	}
	s.t.Fatalf("w1's link did not open: %v", err)
	return nil
}

func session(run string, cpus float64) (workerplacement.Want, *hostpb.HostSpec) {
	return workerplacement.Want{Session: run, Generation: 1, Class: "standard", EndBy: time.Now().Add(time.Hour)},
		&hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: cpus, MemoryLimitBytes: 2 << 30}
}

func TestWorkerReaderClientCertificate(t *testing.T) {
	s := newWorkerSite(t)
	cfg := s.cfg
	cfg.Reader = cfg.Service
	failed := errors.New("certificate unavailable")
	var current *tls.Certificate
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		if current == nil {
			return nil, failed
		}
		return current, nil
	}
	connect, host, err := readerConnection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), workerReadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/test/hold", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	for _, cert := range []tls.Certificate{cfg.Certificate, s.clientCertificate(s.identity)} {
		current = &cert
		conn, dialErr := connect(ctx)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		if err = conn.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		if err = req.Write(conn); err != nil {
			t.Fatal(err)
		}
		resp, readErr := http.ReadResponse(bufio.NewReader(conn), req)
		if readErr != nil {
			t.Fatal(readErr)
		}
		_ = resp.Body.Close()
		_ = conn.Close()
		s.checkPeer(cert)
	}
	current = nil
	if conn, dialErr := connect(ctx); conn != nil || !errors.Is(dialErr, failed) {
		t.Fatalf("reader with failed source = %v, %v", conn, dialErr)
	}

	silent := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(silent.Close)
	sum := sha256.Sum256(silent.Certificate().RawSubjectPublicKeyInfo)
	cfg.Reader = fleetlink.Endpoint{URL: silent.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])}
	current = &cfg.Certificate
	connect, _, err = readerConnection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if conn, dialErr := connect(ctx); conn != nil || dialErr == nil {
		t.Fatal("reader accepted a service that never requested a certificate")
	}
	cfg.GetClientCertificate = nil
	connect, _, err = readerConnection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := connect(ctx)
	if err != nil {
		t.Fatalf("static reader refused a service with optional client authentication: %v", err)
	}
	_ = conn.Close()
}

func TestWorkerPlacementClientCertificate(t *testing.T) {
	s := newWorkerSite(t)
	s.allow(1, 8<<30, false)
	s.cfg.HoldPath, s.cfg.FinalizePath = "/test/hold", "/test/finalize"
	var current atomic.Pointer[tls.Certificate]
	failed := errors.New("certificate unavailable")
	s.cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		if cert := current.Load(); cert != nil {
			return cert, nil
		}
		return nil, failed
	}
	unused := func(context.Context, workerplacement.Scope, string, int64) error { return nil }
	var err error
	s.workers, err = newWorkers[*workerEnd](s.cfg, t.TempDir(), s.host, s.policy, unused, noneCalled, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	go s.control.Run(ctx)
	end := &workerEnd{}
	defer s.link(end)()
	first := s.clientCertificate(s.identity)
	current.Store(&first)
	want, spec := session("run-1", 1.5)
	if _, err = s.placer.Create(ctx, want, spec); err != nil {
		t.Fatal(err)
	}
	s.checkPeer(first)
	want, spec = session("run-2", 1.5)
	if _, err = s.placer.Select(ctx, want, spec); err != nil {
		t.Fatal(err)
	}
	s.checkPeer(first)
	current.Store(nil)
	if _, err = s.placer.Create(ctx, want, spec); !errors.Is(err, failed) || s.peer.Load() != nil {
		t.Fatalf("finalize with failed source = %v", err)
	}
	current.Store(&s.cfg.Certificate)
	if _, err = s.placer.Create(ctx, want, spec); err != nil {
		t.Fatal(err)
	}
	s.checkPeer(s.cfg.Certificate)
}

func TestWorkersHoldUntilCreate(t *testing.T) {
	s := newWorkerSite(t)
	s.allow(1, 8<<30, false)
	unused := func(context.Context, workerplacement.Scope, string, int64) error { return nil }
	s.cfg.HoldPath = "/test/hold"
	if _, err := newWorkers[*workerEnd](s.cfg, t.TempDir(), s.host, s.policy, unused, noneCalled, func(error) {}); err == nil {
		t.Fatal("accepted a hold path without a finalize path")
	}
	s.cfg.FinalizePath = "/test/finalize"
	var err error
	s.workers, err = newWorkers[*workerEnd](s.cfg, t.TempDir(), s.host, s.policy, unused, noneCalled, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	go s.control.Run(ctx)
	end := &workerEnd{}
	defer s.link(end)()
	want, spec := session("run-1", 1.5)
	held, err := s.placer.Select(ctx, want, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !held.Held || held.HoldID != workersRef || !held.Request.CreateBy.IsZero() || len(end.statements) != 0 {
		t.Fatalf("expected a hold without a create window, got %+v", held)
	}
	if _, err = s.placer.Create(ctx, want, spec); err != nil {
		t.Fatal(err)
	}
	if len(end.statements) != 1 || s.selected.Load() != 0 {
		t.Fatalf("got %d creates and %d direct selections", len(end.statements), s.selected.Load())
	}
}

// A create leaves only on a link the controller admitted after it read
// its view, and what the controller then gives of the create is what it
// stored and what the worker it placed it on recorded.
func TestWorkersCreateOnlyOnAnAdmittedLink(t *testing.T) {
	s := newWorkerSite(t)
	s.allow(1, 8<<30, false)
	ctx := t.Context()
	end := &workerEnd{}
	want, spec := session("run-1", 1.5)

	_, err := s.placer.Create(ctx, want, spec)
	if !errors.Is(err, workerplacement.ErrNotAssigned) {
		t.Fatalf("Create before the controller read its view = %v", err)
	}
	if _, _, err = s.reach(ctx, "w1"); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("reach with no link open = %v", err)
	}
	if certificate, _, admitErr := s.admit(s.presents(), end); admitErr == nil || certificate != "" {
		t.Fatalf("a connection was admitted before the controller read its view, and shown %q", certificate)
	}
	if _, err = s.admitted(ctx, "run-1", 1); !errors.Is(err, workerplacement.ErrUnsettled) {
		t.Fatalf("admitted before the create was made = %v", err)
	}

	// The failed create stored its selection: w1 is where the generation
	// is reserved, before anything was sent there.
	here := workerrecovery.Target{Source: workerrecovery.Session{Run: "run-1"}, Worker: "w1", Generation: 1}
	if err = s.reserved(ctx, here); err != nil || len(end.statements) != 0 {
		t.Fatalf("reserved before the create left = %v, and the worker was sent %d creates", err, len(end.statements))
	}

	go s.control.Run(ctx)
	ended := s.link(end)
	// The worker held the team's VMs while it had no link: they are thawed
	// once, on the admitted link.
	for deadline := time.Now().Add(time.Minute); end.thawed() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if end.thawed() != 1 {
		t.Fatalf("the worker was thawed %d times after its link opened", end.thawed())
	}
	// A connection that is not the worker's admitted link is told nothing.
	stale := &workerEnd{}
	if err = s.thaw(ctx, "w1", stale); err == nil || stale.thawed() != 0 {
		t.Fatalf("a thaw on a connection that is not the admitted link = %v, sent %d times", err, stale.thawed())
	}
	if _, err = s.placer.Create(ctx, want, spec); err != nil {
		t.Fatal(err)
	}
	if _, err = s.placer.FirstBoot(ctx, "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if len(end.statements) != 1 || end.boots != 1 || s.selected.Load() != 2 {
		t.Fatalf("the worker was sent %d creates and %d boots, and the service asked %d times", len(end.statements), end.boots, s.selected.Load())
	}
	conn, residentOnly, err := s.reach(ctx, "w1")
	if err != nil || conn != end || residentOnly {
		t.Fatalf("reach = %p, %v, %v", conn, residentOnly, err)
	}

	sent, err := placementv1.OpenStatement(end.statements[0], s.host.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	recorded := workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: workersRef, Epoch: 3, Seq: 5, CreateID: sent.CreateID, CreatedAt: signed.At(s.now),
	}
	end.admission = recorded
	got, err := s.admitted(ctx, "run-1", 1)
	if err != nil || got.Statement != sent || got.OrderRef != workersRef || got.Admission != recorded {
		t.Fatalf("admitted = %+v, %v", got, err)
	}
	for name, edit := range map[string]func(*workercheck.Admission){
		"another create": func(a *workercheck.Admission) { a.CreateID = "other" },
		"another order": func(a *workercheck.Admission) {
			a.GrantID = "2222222222222222222222222222222222222222222222222222222222222222"
		},
		"another epoch":    func(a *workercheck.Admission) { a.Epoch = 4 },
		"another seq":      func(a *workercheck.Admission) { a.Seq = 6 },
		"a lease":          func(a *workercheck.Admission) { a.LeaseID = workersRef },
		"a grant":          func(a *workercheck.Admission) { a.Under = string(signed.PlacementGrant) },
		"no time accepted": func(a *workercheck.Admission) { a.CreatedAt = signed.Time{} },
	} {
		end.admission = recorded
		edit(&end.admission)
		if _, err = s.admitted(ctx, "run-1", 1); err == nil {
			t.Errorf("admitted took a record of %s", name)
		}
	}
	end.admission, end.refuses = recorded, errors.New("the link is cut")
	if _, err = s.admitted(ctx, "run-1", 1); err == nil {
		t.Error("admitted answered with no record read")
	}

	if err = s.reserved(ctx, here); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*workerrecovery.Target){
		"another worker":     func(d *workerrecovery.Target) { d.Worker = "w2" },
		"no worker":          func(d *workerrecovery.Target) { d.Worker = "" },
		"another generation": func(d *workerrecovery.Target) { d.Generation = 2 },
		"another session":    func(d *workerrecovery.Target) { d.Source.Run = "run-9" },
	} {
		dst := here
		edit(&dst)
		if err = s.reserved(ctx, dst); err == nil {
			t.Errorf("reserved held for %s", name)
		}
	}

	// The connection is gone: its link is ended, which closes the
	// connection once, and carries nothing more.
	ended()
	if _, _, err = s.reach(ctx, "w1"); !errors.Is(err, workeradmission.ErrNoLink) || end.aborts != 1 {
		t.Fatalf("reach after the connection ended = %v, and it was closed %d times", err, end.aborts)
	}
}

// No worker is selected for a VM the team's signed limits do not allow,
// while the operator holds the team's starts, while no signed limits are
// applied, or for a generation another caller already made calls for.
func TestWorkersSelectNothingOutsideTheSignedLimits(t *testing.T) {
	s := newWorkerSite(t)
	ctx := t.Context()
	refused := func(when, run string, cpus float64) {
		t.Helper()
		want, spec := session(run, cpus)
		if _, err := s.placer.Create(ctx, want, spec); err == nil || s.selected.Load() != 0 {
			t.Fatalf("Create %s = %v, and the service was asked %d times", when, err, s.selected.Load())
		}
	}
	refused("with no signed limits applied", "run-1", 1)
	s.allow(1, 1<<30, false)
	refused("above the team's memory limit", "run-5", 1)
	s.allow(2, 8<<30, false)
	refused("above the team's vCPU limit", "run-2", 4.5)
	s.used = errors.New("a call is recorded for the generation")
	want, spec := session("run-3", 1)
	if _, err := s.placer.Create(ctx, want, spec); !errors.Is(err, workerplacement.ErrLane) || s.selected.Load() != 0 {
		t.Fatalf("Create of a generation with calls recorded = %v, and the service was asked %d times", err, s.selected.Load())
	}
	s.used = nil
	s.allow(3, 8<<30, true)
	refused("under the operator's hold", "run-4", 1)

	s.allow(4, 8<<30, false)
	want, spec = session("run-6", 1)
	if _, err := s.placer.Create(ctx, want, spec); !errors.Is(err, workerplacement.ErrNotAssigned) || s.selected.Load() != 1 {
		t.Fatalf("Create inside the limits with no link open = %v, and the service was asked %d times", err, s.selected.Load())
	}
}

// noneCalled is a record that holds no call of any generation.
func noneCalled(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil }

func TestNewWorkersRefusesWhatLacksAPart(t *testing.T) {
	s := newWorkerSite(t)
	unused := func(context.Context, workerplacement.Scope, string, int64) error { return nil }
	whole := WorkerSessions{
		Anchor: s.issuer.Anchor(), Operator: workersOperator, Cell: workersCell, Team: workersTeam, Epoch: 3, Reader: fleetlink.Endpoint{Pin: workersReader},
		Source: func(workeradmission.Reports) (workeradmission.Source, error) { return s.source, nil },
	}
	if _, err := newWorkers[*workerEnd](whole, t.TempDir(), s.host, s.policy, nil, noneCalled, func(error) {}); err == nil {
		t.Error("newWorkers with no record of calls made workers")
	}
	if _, err := newWorkers[*workerEnd](whole, t.TempDir(), s.host, s.policy, unused, nil, func(error) {}); err == nil {
		t.Error("newWorkers accepted a missing call counter")
	}
	if _, err := newWorkers[*workerEnd](whole, t.TempDir(), s.host[:8], s.policy, unused, noneCalled, func(error) {}); err == nil {
		t.Error("newWorkers with no host key made workers")
	}
	if _, err := newWorkers[*workerEnd](whole, t.TempDir(), s.host, s.policy, unused, noneCalled, func(error) {}); err == nil {
		t.Error("newWorkers with no selection service made workers")
	}
	for name, edit := range map[string]func(*WorkerSessions){
		"no source":        func(c *WorkerSessions) { c.Source = nil },
		"epoch zero":       func(c *WorkerSessions) { c.Epoch = 0 },
		"no anchor":        func(c *WorkerSessions) { c.Anchor = nil },
		"no pinned reader": func(c *WorkerSessions) { c.Reader = fleetlink.Endpoint{} },
	} {
		cfg := whole
		edit(&cfg)
		if _, err := newWorkers[*workerEnd](cfg, t.TempDir(), s.host, s.policy, unused, noneCalled, func(error) {}); err == nil {
			t.Errorf("newWorkers with %s made workers", name)
		}
	}
}

// A server's worker sessions start with its own host key, a database that
// syncs every commit and its recovery storage, and admit no connection
// before the controller read its view. Without the host key nothing
// starts.
func TestWorkerSessionsStartClosed(t *testing.T) {
	site := newWorkerSite(t)
	dir := t.TempDir()
	cfg := WorkerSessions{
		Anchor: site.issuer.Anchor(), Operator: workersOperator, Cell: workersCell, Team: workersTeam, Epoch: 3, Reader: fleetlink.Endpoint{Pin: workersReader},
		StateDir: "state", StateTarget: "/state", Class: "std", Lifetime: time.Hour,
		Source:  func(workeradmission.Reports) (workeradmission.Source, error) { return site.source, nil },
		Service: fleetlink.Endpoint{URL: "https://selection.example", Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size))},
		Path:    "/test/select",
		Mark:    workerrelease.LocalDisk,
	}
	git := func() *gitengine.Engine { return nil }
	homes := &streamTestHomes{}
	db, err := storetest.OpenDurable(StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = startWorkerSessions(cfg, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("worker sessions started with no host key")
	}
	if _, err = sshd.LoadOrCreateHostKey(HostKeyPath(dir)); err != nil {
		t.Fatal(err)
	}
	unmarked := cfg
	unmarked.Mark = nil
	if _, err = startWorkerSessions(unmarked, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("worker sessions started with nothing that says when a release is durable")
	}
	for name, without := range map[string]func(*WorkerSessions){
		"state directory":      func(c *WorkerSessions) { c.StateDir = "" },
		"state target":         func(c *WorkerSessions) { c.StateTarget = "" },
		"class":                func(c *WorkerSessions) { c.Class = "" },
		"lifetime":             func(c *WorkerSessions) { c.Lifetime = 0 },
		"release confirmation": func(c *WorkerSessions) { c.TimedRelease = true },
	} {
		less := cfg
		without(&less)
		if _, err = startWorkerSessions(less, dir, site.policy, db, objects, git, homes); err == nil {
			t.Fatalf("worker sessions started with no %s", name)
		}
	}
	if _, err = startWorkerSessions(cfg, dir, site.policy, db, objects, nil, homes); err == nil {
		t.Fatal("worker sessions started with no git engine to pack a checkout's base from")
	}
	signing := cfg
	signing.SignIns = true
	if _, err = startWorkerSessions(signing, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("sign-ins on workers started with nowhere to hold one")
	}
	signing.HoldPath, signing.FinalizePath = "/test/hold", "/test/finalize"
	publishing := signing
	publishing.Environment = func(context.Context, string, string) (string, error) { return "", nil }
	publishing.LaunchEnvironment = func(context.Context, workerplacement.Reservation, string, string) (WorkerEnvironment, error) {
		return WorkerEnvironment{}, nil
	}
	if _, err = startWorkerSessions(publishing, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("environment selection started with no dispatch check")
	}
	publishing.CheckEnvironment = func(context.Context, workerplacement.Reservation) error { return nil }
	if _, err = startWorkerSessions(publishing, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("environment selection started without verified image defaults")
	}
	publishing.EnvironmentDefaults = func(context.Context, string, string, string) ([]string, string, error) { return nil, "", nil }
	publishing.Selector = &signInBed{t: t}
	if _, err = startWorkerSessions(publishing, dir, site.policy, db, objects, git, homes); err == nil {
		t.Fatal("explicit selector started without its holder")
	}
	with, err := startWorkerSessions(signing, dir, site.policy, db, objects, git, homes)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := with.(scheduler.WorkerSignIns); !ok {
		t.Fatal("workers that are to run sign-ins run none")
	}
	links, err := startWorkerSessions(cfg, dir, site.policy, db, objects, git, homes)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := links.(scheduler.WorkerSignIns); ok {
		t.Fatal("workers run sign-ins that nobody switched on")
	}
	certificate, ended, err := links.admit(t.Context(), nil, site.presents())
	if err == nil || certificate != "" || ended != nil {
		t.Fatalf("a connection was admitted before any view was read: %q, %v", certificate, err)
	}
	// The VM runtime reads the sessions on workers as it starts, which is
	// before the git engine does: that needs no pack.
	if runs, runsErr := links.hosts().Runs(t.Context()); runsErr != nil || len(runs) != 0 {
		t.Fatalf("the sessions on workers of a new server are %v, %v; want none", runs, runsErr)
	}
}

// A stage goes out only under the order its reservation was selected
// with, while the controller's view assigns the worker under that very
// order on an open link, and only while the stored reservation is still
// the one it was built from.
func TestAStageGoesOutUnderItsReservationsOrder(t *testing.T) {
	s := newWorkerSite(t)
	s.allow(1, 8<<30, false)
	ctx := t.Context()
	want, spec := session("run-1", 1.5)
	// The selection is stored though no link is open yet.
	if _, err := s.placer.Create(ctx, want, spec); !errors.Is(err, workerplacement.ErrNotAssigned) {
		t.Fatalf("Create before the controller read its view = %v", err)
	}
	r, ok, err := s.placer.Reservation("run-1", 1)
	if err != nil || !ok || r.Worker != "w1" {
		t.Fatalf("the stored reservation is %+v, %v, %v", r, ok, err)
	}
	if _, _, err = s.staging("run-1", r); err == nil {
		t.Fatal("a stage was bound with no link open")
	}

	go s.control.Run(ctx)
	ended := s.link(&workerEnd{})
	order, check, err := s.staging("run-1", r)
	if err != nil {
		t.Fatal(err)
	}
	if want := (workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 5, OrderRef: workersRef}); order != want {
		t.Fatalf("the stage's order is %+v; want %+v", order, want)
	}
	if err = check(ctx); err != nil {
		t.Fatalf("the check of the stored reservation: %v", err)
	}
	for name, change := range map[string]func(*workerplacement.Reservation){
		"another session":       func(r *workerplacement.Reservation) { r.Request.Session = "run-2" },
		"no worker":             func(r *workerplacement.Reservation) { r.Worker = "" },
		"a worker with no link": func(r *workerplacement.Reservation) { r.Worker = "w2" },
		"another order's seq":   func(r *workerplacement.Reservation) { r.Seq = 6 },
		"no order seq":          func(r *workerplacement.Reservation) { r.Seq = 0 },
		"another order":         func(r *workerplacement.Reservation) { r.OrderRef = "2222" },
		"no create ID":          func(r *workerplacement.Reservation) { r.Request.CreateID = "" },
		"a closed reservation":  func(r *workerplacement.Reservation) { r.Closed = true },
	} {
		other := r
		change(&other)
		if _, _, err = s.staging("run-1", other); err == nil {
			t.Fatalf("a stage was bound for %s", name)
		}
	}
	// A reservation that is not the stored one binds, and its check fails.
	for name, change := range map[string]func(*workerplacement.Reservation){
		"another spec":       func(r *workerplacement.Reservation) { r.Spec = "other" },
		"another create":     func(r *workerplacement.Reservation) { r.Request.CreateID = "other" },
		"another generation": func(r *workerplacement.Reservation) { r.Request.Generation = 2 },
	} {
		other := r
		change(&other)
		_, stale, bindErr := s.staging("run-1", other)
		if bindErr != nil {
			t.Fatalf("%s: %v", name, bindErr)
		}
		if err = stale(ctx); err == nil {
			t.Fatalf("the check held for %s than the one stored", name)
		}
	}

	ended()
	if _, _, err = s.staging("run-1", r); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a stage bound after the link ended = %v", err)
	}
	if err = check(ctx); err != nil {
		t.Fatalf("the reservation still stands with the link gone: %v", err)
	}
}

func TestClosedWorkerCreateCanBeDiscardedOrSettled(t *testing.T) {
	s := newWorkerSite(t)
	s.allow(1, 8<<30, false)
	ctx := t.Context()
	go s.control.Run(ctx)
	end := &workerEnd{}
	defer s.link(end)()
	want, spec := session("run-1", 1.5)
	r, err := s.placer.Select(ctx, want, spec)
	if err != nil {
		t.Fatal(err)
	}
	save := func() {
		t.Helper()
		r.Revision++
		if saveErr := s.records.Save(r); saveErr != nil {
			t.Fatal(saveErr)
		}
	}
	r.Closed = true
	save()
	if _, _, err = s.staging("run-1", r); err == nil {
		t.Fatal("a closed create could stage new bytes")
	}
	_, check, err := s.stageBinding("run-1", r, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(ctx); err != nil {
		t.Fatalf("discard of an expired unsent create: %v", err)
	}
	r.Create.State = workerplacement.Sent
	save()
	if _, err := s.made("run-1", 1); err == nil {
		t.Fatal("an unanswered create counted as made")
	}
	end.admission = workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: workersRef, Epoch: 3, Seq: 5, CreateID: "another", CreatedAt: signed.At(s.now),
	}
	if _, err := s.admissionOf(ctx, r); err == nil {
		t.Fatal("accepted evidence from another create")
	}
	end.admission.CreateID = r.Request.CreateID
	if _, err := s.admissionOf(ctx, r); err != nil {
		t.Fatalf("evidence for a lost answer: %v", err)
	}
	if _, err := s.madeOf(ctx, r); err != nil {
		t.Fatalf("a made create's evidence for a lost answer: %v", err)
	}
	end.unmade = errors.New("the create was not answered as made")
	if _, err := s.admissionOf(ctx, r); err != nil {
		t.Fatalf("the admission of a create that was cut short: %v", err)
	}
	if _, err := s.madeOf(ctx, r); err == nil {
		t.Fatal("an admitted create that was cut short counted as made")
	}
	end.unmade = nil
	r.Create.State = hostcall.StatusDone
	save()
	if err := check(ctx); err == nil {
		t.Fatal("a discard still stood after the create was settled as made")
	}
	if _, err := s.admitted(ctx, "run-1", 1); err != nil {
		t.Fatalf("settled after expiry: %v", err)
	}
}
