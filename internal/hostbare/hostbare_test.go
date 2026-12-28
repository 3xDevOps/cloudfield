package hostbare_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/baretest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/wire/conformance"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

const image = "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var placementKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))

// worker is a Service over a stand-in engine, reached as on a link.
type worker struct {
	t       *testing.T
	engine  *baretest.Engine
	journal string
	// epoch is what the link's controller showed; offset moves the clock.
	epoch  atomic.Int64
	offset atomic.Int64
	// controller and key are the primary the host pinned at the next start.
	controller string
	key        ed25519.PrivateKey
	// over and dial, when set, stand in for the engine and its Dial at the
	// next start, and sweep for the time between two sweeps.
	over  hostbare.Engine
	dial  func(key string) (hostbare.Guest, error)
	sweep time.Duration

	mu   sync.Mutex
	svc  *hostbare.Service
	stop func()
	cc   *grpc.ClientConn
}

func newWorker(t *testing.T) *worker {
	w := &worker{t: t, engine: baretest.NewEngine(), journal: filepath.Join(t.TempDir(), "host", "bare.json"), controller: "srv1", key: placementKey}
	w.epoch.Store(2)
	w.engine.Now = w.now
	w.start()
	t.Cleanup(func() { w.stop() })
	return w
}

func (w *worker) now() time.Time { return time.Now().Add(time.Duration(w.offset.Load())) }

// start makes the Service anew from its journal, as a restart of the host
// does, and serves it.
func (w *worker) start() {
	w.t.Helper()
	engine, dial, sweep := hostbare.Engine(w.engine), w.engine.Dial, 200*time.Millisecond
	if w.over != nil {
		engine = w.over
	}
	if w.dial != nil {
		dial = w.dial
	}
	if w.sweep != 0 {
		sweep = w.sweep
	}
	svc, err := hostbare.New(w.t.Context(), hostbare.Config{
		Engine: engine, Dial: dial, Journal: w.journal, Now: w.now,
		Pin:   hostbare.Pin{Worker: "host1", Controller: w.controller, Team: workerv1.TeamLocal, PlacementKey: w.key.Public().(ed25519.PublicKey)},
		Epoch: func(context.Context) int64 { return w.epoch.Load() },
	})
	if err != nil {
		w.t.Fatal(err)
	}
	g := grpc.NewServer()
	workerv1.RegisterVMsServer(g, svc)
	workerv1.RegisterProcessesServer(g, svc)
	l := bufconn.Listen(1 << 20)
	go func() { _ = g.Serve(l) }()
	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx, sweep)
	cc, err := grpc.NewClient("passthrough:///worker", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.svc, w.cc = svc, cc
	w.stop = func() {
		cancel()
		_ = cc.Close()
		g.Stop()
	}
	w.mu.Unlock()
}

func (w *worker) conn() *grpc.ClientConn {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cc
}

func (w *worker) vms() workerv1.VMsClient { return workerv1.NewVMsClient(w.conn()) }

func (w *worker) grant(spec *workerv1.VMSpec, generation int64, edit func(*placementv1.Grant)) string {
	w.t.Helper()
	now := w.now()
	g := placementv1.Grant{
		Version: placementv1.Version, Worker: "host1", Team: workerv1.TeamLocal, Controller: w.controller, Epoch: w.epoch.Load(),
		Session: "vm1", Kind: placementv1.KindBare, Generation: generation,
		Shape:   placementv1.Shape{CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes()},
		EndBy:   signed.At(now.Add(time.Duration(spec.GetLifetimeSeconds()+60) * time.Second)),
		GrantID: "grantvm1generation" + string(rune('a'+generation)), IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)),
	}
	if edit != nil {
		edit(&g)
	}
	doc, err := placementv1.Sign(w.key, g)
	if err != nil {
		w.t.Fatal(err)
	}
	return doc
}

// request is a create of the VM vm1, for ten minutes.
func (w *worker) request(generation int64) *workerv1.CreateRequest {
	const id = "vm1"
	spec := &workerv1.VMSpec{Kind: workerv1.Kind_KIND_BARE, Image: image, CpuMillis: 1000, MemoryBytes: 1 << 30, LifetimeSeconds: 600}
	return &workerv1.CreateRequest{VmId: id, Spec: spec, Grant: w.grant(spec, generation, nil)}
}

func (w *worker) listed() map[string]*workerv1.VM {
	w.t.Helper()
	reply, err := w.vms().List(w.t.Context(), &workerv1.ListRequest{})
	if err != nil {
		w.t.Fatal(err)
	}
	vms := map[string]*workerv1.VM{}
	for _, v := range reply.GetVms() {
		vms[v.GetVmId()] = v
	}
	return vms
}

func TestConformance(t *testing.T) {
	w := newWorker(t)
	conformance.Run(t, conformance.Peer{
		Conn: func(testing.TB) grpc.ClientConnInterface { return w.conn() },
		// A cut link takes every call in flight with it, and the worker's
		// agent may restart before the next: both happen here.
		Cut: func(testing.TB) {
			w.stop()
			w.start()
		},
		Image: image, Team: workerv1.TeamLocal, Key: placementKey, Worker: "host1", Controller: "srv1", Epoch: 2,
		Boot: 20 * time.Second, Removal: 10 * time.Second,
	})
	if vms, _ := w.engine.List(t.Context()); len(vms) != 0 {
		t.Errorf("the engine still holds %v", vms)
	}
}

func wantCode(t *testing.T, what string, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Errorf("%s: got %v, want %s", what, err, code)
	}
}

// A create that failed after the grant was written down spent the grant:
// its repeat neither makes a second VM nor says the first was made.
func TestAFailedCreateSpendsItsGrant(t *testing.T) {
	w := newWorker(t)
	w.engine.FailStart = errors.New("no boot")
	req := w.request(1)
	_, err := w.vms().Create(t.Context(), req)
	wantCode(t, "a create whose VM did not boot", err, codes.Unavailable)
	w.engine.FailStart = nil
	_, err = w.vms().Create(t.Context(), req)
	wantCode(t, "the repeat of a create that failed", err, codes.PermissionDenied)
	if n := w.engine.Creates["bare-tlocal-vm1"]; n != 1 {
		t.Errorf("the engine made the VM %d times", n)
	}
	if vms, _ := w.engine.List(t.Context()); len(vms) != 0 || len(w.listed()) != 0 {
		t.Errorf("the failed create left %v, listed %v", vms, w.listed())
	}
	// The same generation is spent too; the next one makes the VM.
	_, err = w.vms().Create(t.Context(), w.request(1))
	wantCode(t, "another grant of the spent generation", err, codes.PermissionDenied)
	if _, err = w.vms().Create(t.Context(), w.request(2)); err != nil {
		t.Fatal(err)
	}
}

// The host stopped between writing a grant down and finishing the create.
// At its next start the half-made VM is removed and stays ended.
func TestAStopBetweenJournalAndCreateEndsTheVM(t *testing.T) {
	w := newWorker(t)
	req := w.request(3)
	if _, err := w.vms().Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	w.stop()
	// Put the journal back to where it was before the engine was called.
	raw, err := os.ReadFile(w.journal)
	if err != nil {
		t.Fatal(err)
	}
	var j map[string]any
	if err = json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	entry := j["vms"].(map[string]any)["vm1"].(map[string]any)
	if entry["state"] != "created" || entry["generation"] != float64(3) {
		t.Fatalf("the journal holds %v", entry)
	}
	entry["state"] = "journaled"
	raw, err = json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(w.journal, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	w.start()
	if vms, _ := w.engine.List(t.Context()); len(vms) != 0 || len(w.listed()) != 0 {
		t.Fatalf("after the restart the engine holds %v and the list %v", vms, w.listed())
	}
	_, err = w.vms().Create(t.Context(), req)
	wantCode(t, "the repeat of a create the stop interrupted", err, codes.PermissionDenied)
	if n := w.engine.Creates["bare-tlocal-vm1"]; n != 1 {
		t.Errorf("the engine made the VM %d times", n)
	}
	_, err = w.vms().Create(t.Context(), w.request(3))
	wantCode(t, "a new grant of the interrupted generation", err, codes.PermissionDenied)
	if _, err = w.vms().Create(t.Context(), w.request(4)); err != nil {
		t.Fatal(err)
	}
}

func TestEpochOfTheLinkAndOfTheGrant(t *testing.T) {
	w := newWorker(t)
	describe := func() error {
		_, err := w.vms().Describe(t.Context(), &workerv1.DescribeRequest{Version: workerv1.Version, MinVersion: workerv1.MinVersion})
		return err
	}
	w.epoch.Store(0)
	wantCode(t, "a call on a link whose controller showed no epoch", describe(), codes.FailedPrecondition)
	w.epoch.Store(3)
	req := w.request(1)
	spec := req.GetSpec()
	for name, epoch := range map[string]int64{"an epoch below the link's": 2, "an epoch above the link's": 4} {
		_, err := w.vms().Create(t.Context(), &workerv1.CreateRequest{VmId: "vm1", Spec: spec, Grant: w.grant(spec, 1, func(g *placementv1.Grant) { g.Epoch = epoch })})
		wantCode(t, "a grant of "+name, err, codes.PermissionDenied)
	}
	created, err := w.vms().Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	// The controller of epoch 2 returns: nothing of the VM answers it, on
	// this start of the host or the next.
	w.epoch.Store(2)
	for range 2 {
		wantCode(t, "describe from a controller of a passed epoch", describe(), codes.FailedPrecondition)
		_, err = w.vms().End(t.Context(), &workerv1.EndRequest{VmId: "vm1", Generation: created.GetVm().GetGeneration()})
		wantCode(t, "end from a controller of a passed epoch", err, codes.FailedPrecondition)
		_, err = workerv1.NewProcessesClient(w.conn()).Start(t.Context(), &workerv1.StartRequest{VmId: "vm1", ProcessId: "p1", Argv: []string{"/bin/sh"}, Generation: created.GetVm().GetGeneration()})
		wantCode(t, "start from a controller of a passed epoch", err, codes.FailedPrecondition)
		w.stop()
		w.start()
	}
	w.epoch.Store(3)
	if w.listed()["vm1"] == nil {
		t.Error("the VM is gone for its own controller")
	}
}

// With no link and no caller, the host ends a VM at its end, across its
// own restart, and the end does not move.
func TestTheHostEndsAVMAtItsEndWithNoLink(t *testing.T) {
	w := newWorker(t)
	created, err := w.vms().Create(t.Context(), w.request(1))
	if err != nil {
		t.Fatal(err)
	}
	ends := created.GetVm().GetEndsAtUnix()
	w.engine.Add(vm.VM{Key: "bare-tlocal-stray", Kind: vmkind.Bare, Booted: true, UnitActive: true})
	w.engine.Add(vm.VM{Key: "run-a", Kind: vmkind.Session, Booted: true, UnitActive: true})
	w.stop()
	w.offset.Store(int64(9 * time.Minute))
	w.start()
	if got := w.listed()["vm1"]; got == nil || got.GetEndsAtUnix() != ends {
		t.Fatalf("after a restart at 9 minutes the VM is %v, want it with its end at %d", got, ends)
	}
	held := map[string]bool{}
	vms, _ := w.engine.List(t.Context())
	for _, v := range vms {
		held[v.Key] = true
	}
	if !held["bare-tlocal-vm1"] || !held["run-a"] || held["bare-tlocal-stray"] {
		t.Fatalf("the engine holds %v: want the journal's bare VM and the session, and no bare VM the journal does not know", held)
	}
	w.stop()
	w.offset.Store(int64(10*time.Minute + time.Second))
	_, err = workerv1.NewProcessesClient(w.conn()).Status(t.Context(), &workerv1.StatusRequest{VmId: "vm1", ProcessId: "p1", Generation: 1})
	if err == nil {
		t.Fatal("a call on a stopped host answered")
	}
	// The sweep of a start is the one a host runs with bare VMs turned
	// off: it needs no link and no service.
	w.start()
	vms, _ = w.engine.List(t.Context())
	if len(vms) != 1 || vms[0].Key != "run-a" {
		t.Errorf("past its end the engine holds %v, want the session alone", vms)
	}
	if len(w.listed()) != 0 {
		t.Errorf("past its end the VM is listed: %v", w.listed())
	}
}

// A host whose record of bare VMs outlives its pin, as when a person
// removes the link's file and joins another server, gives the new server
// nothing of the earlier one's: it does not list, end, enter or replace
// the VM, cannot go below the epoch or the generation the host has seen,
// and the VM still ends at its end.
func TestAnotherPrimaryGetsNothingOfAnEarlierOnes(t *testing.T) {
	w := newWorker(t)
	w.epoch.Store(5)
	created, err := w.vms().Create(t.Context(), w.request(7))
	if err != nil {
		t.Fatal(err)
	}
	generation := created.GetVm().GetGeneration()

	w.stop()
	w.controller, w.key = "srv2", ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, ed25519.SeedSize))
	w.epoch.Store(4)
	w.start()
	_, err = w.vms().List(t.Context(), &workerv1.ListRequest{})
	wantCode(t, "list from a primary below the epoch this machine has seen", err, codes.FailedPrecondition)
	w.epoch.Store(5)
	if vms := w.listed(); len(vms) != 0 {
		t.Errorf("the new primary's list shows %v", vms)
	}
	ended, err := w.vms().End(t.Context(), &workerv1.EndRequest{VmId: "vm1", Generation: generation})
	if err != nil || ended.GetExisted() {
		t.Errorf("end by the new primary answered %v, %v", ended, err)
	}
	_, err = workerv1.NewProcessesClient(w.conn()).Start(t.Context(), &workerv1.StartRequest{VmId: "vm1", ProcessId: "p1", Argv: []string{"/bin/sh"}, Generation: generation})
	wantCode(t, "start by the new primary", err, codes.NotFound)
	_, err = w.vms().Create(t.Context(), w.request(7))
	wantCode(t, "create by the new primary at the generation the id has had", err, codes.PermissionDenied)
	_, err = w.vms().Create(t.Context(), w.request(8))
	wantCode(t, "create by the new primary while the earlier VM lives", err, codes.AlreadyExists)
	if vms, _ := w.engine.List(t.Context()); len(vms) != 1 {
		t.Fatalf("the engine holds %v: want the earlier primary's VM alone", vms)
	}

	w.offset.Store(int64(11 * time.Minute))
	deadline := time.Now().Add(10 * time.Second)
	for {
		vms, _ := w.engine.List(t.Context())
		if len(vms) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("past its end the engine still holds %v", vms)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
