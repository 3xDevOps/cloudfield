package workerinventory

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const selectPath = "/test/placement/select"

// checks is the worker's end of its controller's link: its checks take
// each create under the statement sent with it, which is what the journal
// records. No VM is made.
type checks struct {
	w      *world
	worker *workercheck.Worker
	link   *workercheck.Link
	// took is every call received, as its operation, op_id and seq.
	took *[]string
}

func (c checks) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	*c.took = append(*c.took, fmt.Sprintf("%s %s %d", req.GetOp(), req.GetOpId(), req.GetSeq()))
	s, err := placementv1.OpenStatement(statement, public(seeded(2)))
	if err != nil {
		return nil, err
	}
	made, err := c.worker.CreateUnderOrder(c.link, statement, workercheck.Request{
		Session: req.GetRunId(), Kind: s.Kind, Class: s.Class, Shape: s.Shape, EndsAt: s.EndBy.Time,
	}, c.w.clock)
	if err != nil {
		return nil, err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone, Repeat: made.Repeat}, nil
}

func (c checks) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	*c.took = append(*c.took, fmt.Sprintf("%s %s %d", req.GetOp(), req.GetOpId(), req.GetSeq()))
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

// picker is a selection service beside w's inventory service. It gives
// the one worker, under the order that worker holds for the team, to the
// controller its connection shows, once the worker's inventory has been
// settled, and reserves once for each create ID.
type picker struct {
	w        *world
	worker   *workercheck.Worker
	mu       *sync.Mutex
	asked    []workerplacement.Request
	reserved map[string]workerplacement.Reply
}

func (p *picker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var asked workerplacement.Request
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&asked); err != nil {
		rw.WriteHeader(http.StatusBadRequest)
		return
	}
	shown := r.TLS.PeerCertificates
	if len(shown) != 1 {
		rw.WriteHeader(http.StatusForbidden)
		return
	}
	if key, ok := shown[0].PublicKey.(ed25519.PublicKey); !ok || placementv1.ControllerName(key) != asked.Controller {
		rw.WriteHeader(http.StatusForbidden)
		return
	}
	p.asked = append(p.asked, asked)
	reply, ok := p.reserved[asked.Team+"/"+asked.CreateID]
	if !ok {
		targets := p.worker.DialTargets()
		if p.w.service.snapshots == 0 || len(targets) != 1 || targets[0].Team.String() != asked.Team || targets[0].Withdrawn {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply = workerplacement.Reply{OrderRef: targets[0].Ref, Statement: placementv1.Statement{
			Version: asked.Version, Cell: asked.Cell, Worker: "w1", Team: asked.Team, Controller: asked.Controller, Epoch: asked.Epoch,
			Under: placementv1.UnderOrder, Seq: targets[0].Seq, Session: asked.Session, Kind: asked.Kind, Class: asked.Class,
			Generation: asked.Generation, Shape: asked.Shape, EndBy: asked.EndBy, CreateID: asked.CreateID, IssuedAt: asked.IssuedAt, CreateBy: asked.CreateBy,
		}}
		p.reserved[asked.Team+"/"+asked.CreateID] = reply
	}
	_ = json.NewEncoder(rw).Encode(reply)
}

// both serves w's inventory service and p on one pinned address, which
// takes a certificate from a client that shows one.
func (w *world) both(p *picker) served {
	w.t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(requestPath, answered(w, p.mu, w.service.Request))
	mux.HandleFunc(partPath, answered(w, p.mu, w.service.Part))
	mux.Handle(selectPath, p)
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	w.t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	return served{fleetlink.Endpoint{URL: srv.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])}, p.mu}
}

// admitted is the links of team A's controller with the worker's link
// open: the controller's view has the worker under the order the worker
// holds, installed as a verified answer of the reader named "reader" would
// be, and the worker showed a machine certificate for the key of its
// connection.
func (w *world) admitted(worker *workercheck.Worker, conn checks) (*workeradmission.Links[checks], workeradmission.Entry) {
	w.t.Helper()
	identity, host, clock := seeded(3), public(seeded(2)), func() time.Time { return w.clock }
	scope := workeradmission.Scope{Operator: "o", Cell: "c1", Team: teamA, ControllerKey: placementv1.ControllerName(host), Epoch: 7}
	reader, err := workeradmission.New(workeradmission.Config{
		Scope: scope, Reader: "reader", Store: workeradmission.FileStore{Path: filepath.Join(w.t.TempDir(), "view.json")},
		Rand: rand.Reader, RequestTimeout: time.Minute, Now: clock, Denied: func(string) bool { return false },
	})
	if err != nil {
		w.t.Fatal(err)
	}
	links, err := workeradmission.NewLinks[checks](workeradmission.LinksConfig{
		Reader:   reader,
		Identity: func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{public(identity)} },
		Controller: func(now time.Time) (workeradmission.Scope, workeradmission.Validity, error) {
			return scope, workeradmission.Validity{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(23 * time.Hour)}, nil
		},
		Held: func() bool { return false },
		Now:  clock,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	order := worker.DialTargets()[0]
	row := workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: uint64(order.Epoch), OrderSeq: uint64(order.Seq), OrderRef: order.Ref}
	view := &workeradmission.View{
		Scope: scope, Head: workeradmission.Head{Revision: 1, Issuance: 1, Digest: [32]byte{1}},
		IssuedAt: w.clock.Add(-time.Minute), ExpiresAt: w.clock.Add(time.Hour), Complete: true, Workers: []workeradmission.Entry{row},
	}
	req, err := reader.Begin("channel")
	if err == nil {
		err = reader.Apply(workeradmission.Response{
			Channel: req.Channel, Peer: "reader", Nonce: req.Nonce, Scope: scope, Kind: workeradmission.Current, Head: view.Head, View: view,
		})
	}
	if err != nil {
		w.t.Fatal(err)
	}
	machine := public(enrolled().Key)
	_, err = links.Open(workeradmission.Presented{
		PeerKey: machine,
		MachineCertificate: checktest.Sign(identity, signed.MachineCertificate, fleet.MachineCertificate{
			Version: fleet.Version, Operator: "o", CellID: "c1", WorkerID: "w1", PublicKey: placementv1.ControllerName(machine), Classes: []string{},
			IssuedAt: signed.At(w.clock.Add(-time.Hour)), NotAfter: signed.At(w.clock.Add(23 * time.Hour)),
		}),
		OrderAction: row.Action, OrderRef: row.OrderRef, OrderEpoch: row.OrderEpoch, OrderSeq: row.OrderSeq,
	}, conn, func() {})
	if err != nil {
		w.t.Fatal(err)
	}
	return links, row
}

// A controller put together from its parts creates on the worker its
// admitted link is from: the selection service, reached on its pinned
// address, gives the worker only once the worker's inventory is settled
// there, the create and the first boot go out on the admitted link as the
// calls stored with the reservation, and the snapshot the worker then
// sends on the same address settles one holding, of the create ID,
// generation and order the controller stored. Asked again after its
// answer, the create is the same call and the worker holds the same one.
func TestAComposedCreateIsSettledAsTheHoldingItStored(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, _ := w.boot()
	var took []string
	conn := checks{w: w, worker: worker, link: w.link(worker, teamA), took: &took}
	p := &picker{w: w, worker: worker, mu: &sync.Mutex{}, reserved: map[string]workerplacement.Reply{}}
	at := w.both(p)
	sender := w.over(worker, at)
	links, row := w.admitted(worker, conn)

	host := seeded(2)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: start, NotAfter: start.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, host.Public(), host)
	if err != nil {
		t.Fatal(err)
	}
	dir := workerplacement.Dir(t.TempDir())
	scope := workerplacement.Scope{Operator: "o", Cell: "c1", Team: teamA, Controller: placementv1.ControllerName(public(host)), Epoch: 7}
	var limited, numbered int
	parts := workerplacement.Parts[checks]{
		Scope: scope, Key: host, Service: at.Endpoint, Certificate: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: host}, Path: selectPath,
		Reservations: dir, Links: links,
		Limits: func(_ context.Context, asked workerplacement.Scope, r workerplacement.Request) error {
			limited++
			if asked != scope || r.Team != teamA || r.Shape.MemoryBytes > 1<<30 {
				return errors.New("over the team's limits")
			}
			return nil
		},
		Unused: func(_ context.Context, asked workerplacement.Scope, session string, generation int64) error {
			numbered++
			if asked != scope || session != "run-1" || generation != 1 {
				return errors.New("not this test's generation")
			}
			return nil
		},
		Called: func(context.Context, workerplacement.Scope, string, int64) (int64, error) { return 0, nil },
		Now:    func() time.Time { return w.clock },
	}
	if placer, composeErr := workerplacement.Compose(parts); !errors.Is(composeErr, workerplacement.ErrOff) || placer != nil {
		t.Fatalf("Compose of parts that are not switched on = %v, %v", placer, composeErr)
	}
	parts.On = true
	placer, err := workerplacement.Compose(parts)
	if err != nil {
		t.Fatal(err)
	}

	want := workerplacement.Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: w.clock.Add(time.Hour)}
	spec := &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1, MemoryLimitBytes: 1 << 30}
	if _, err = placer.Create(t.Context(), want, spec); !errors.Is(err, workerplacement.ErrUnavailable) || len(took) != 0 {
		t.Fatalf("Create before the worker's inventory is settled: %v, after %d calls", err, len(took))
	}
	if err = sender.Publish(t.Context(), enrolled()); err != nil || len(w.service.holdings) != 0 {
		t.Fatalf("Publish of a worker that holds nothing: %v, %d holdings", err, len(w.service.holdings))
	}
	reply, err := placer.Create(t.Context(), want, spec)
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("Create = %v, %v", reply, err)
	}
	kept, ok, err := dir.Load(workerplacement.Key{Operator: "o", Cell: "c1", Team: teamA, Session: "run-1", Generation: 1})
	if err != nil || !ok || kept.Worker != "w1" || kept.OrderRef != row.OrderRef || kept.Create.State != hostcall.StatusDone || kept.Boot.State != "" {
		t.Fatalf("the reservation = %+v, %v, %v", kept, ok, err)
	}
	held := func() {
		t.Helper()
		if err = sender.Publish(t.Context(), enrolled()); err != nil || len(w.service.holdings) != 1 {
			t.Fatalf("Publish = %v, with %d holdings settled", err, len(w.service.holdings))
		}
		h := w.service.holdings[0]
		if h.Team != teamA || h.Session != "run-1" || h.Generation != 1 || h.Kind != "session" || h.Class != "standard" || h.Epoch != 7 ||
			h.Source != (inventoryv1.Source{Under: placementv1.UnderOrder, Seq: int64(row.OrderSeq), CreateID: kept.Request.CreateID}) {
			t.Fatalf("the service settled the holding %+v for the create %+v", h, kept.Request)
		}
	}
	held()
	if reply, err = placer.Create(t.Context(), want, spec); err != nil || !reply.GetRepeat() {
		t.Fatalf("Create asked again = %v, %v", reply, err)
	}
	if reply, err = placer.FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("FirstBoot = %v, %v", reply, err)
	}
	held()

	if calls := []string{"create " + kept.Create.ID + " 2", "create " + kept.Create.ID + " 2", "boot " + kept.Boot.ID + " 3"}; !slices.Equal(took, calls) {
		t.Errorf("the worker took the calls %v, want %v", took, calls)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.asked) != 3 || p.asked[0] != p.asked[1] || p.asked[1] != p.asked[2] || len(p.reserved) != 1 || limited != 5 || numbered != 1 {
		t.Errorf("the selection service reserved %d times for %+v; limits were read %d times and the calls numbered %d times", len(p.reserved), p.asked, limited, numbered)
	}
}
