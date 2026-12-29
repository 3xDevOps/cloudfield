// Package conformance is the test suite a worker that serves
// cloudfield.wire.worker.v1 must pass. Run takes any peer: the public
// worker in this repository's tests, or another one in its own.
package conformance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// Peer is the worker under test, as a controller reaches it.
type Peer struct {
	// Conn waits for a link to the worker and returns its connection. The
	// suite asks again after every Cut.
	Conn func(t testing.TB) grpc.ClientConnInterface
	// Cut drops the link and returns once it is gone. Nil skips the cases
	// that cut it.
	Cut func(t testing.TB)
	// Image is a digest-pinned image that has /bin/sh, cat and sleep.
	Image string
	// Team is the team the worker serves this link for.
	Team string
	// Key signs the suite's placement grants: the worker trusts its public
	// half for placement on this link, and no other key.
	Key ed25519.PrivateKey
	// Worker and Controller are the ids the worker knows itself and the
	// link's controller by, Cell the worker's cell, empty where there are
	// none, and Class its class. Epoch is the highest epoch of the
	// controller the worker has seen, at least 2 so that the suite can
	// present a lower one.
	Worker, Controller, Cell, Class string
	Epoch                           int64
	// Boot is how long a Create may take, and Removal how long after its
	// lifetime a VM may still be listed. Zero is 2 minutes for each.
	Boot, Removal time.Duration
}

type suite struct {
	p Peer
	// generation grows with every grant, from the time the suite starts, so
	// that a second run against one worker never presents a lower one.
	generation *atomic.Int64
	// made is the generation of each VM the suite made, by id.
	made *sync.Map
}

// Run runs every case against p. Each case ends the VMs it made.
func Run(t *testing.T, p Peer) {
	if p.Boot == 0 {
		p.Boot = 2 * time.Minute
	}
	if p.Removal == 0 {
		p.Removal = 2 * time.Minute
	}
	s := suite{p, new(atomic.Int64), new(sync.Map)}
	s.generation.Store(time.Now().Unix())
	t.Run("Describe", s.describe)
	t.Run("RefusedCreates", s.refusedCreates)
	t.Run("RefusedGrants", s.refusedGrants)
	t.Run("CreateRepeatEnd", s.createRepeatEnd)
	t.Run("EndAfterReplacement", s.endAfterReplacement)
	t.Run("Process", s.process)
	t.Run("ReadFromOffset", s.readFromOffset)
	t.Run("Signal", s.signal)
	t.Run("RefusedProcessCalls", s.refusedProcessCalls)
	t.Run("Lifetime", s.lifetime)
	t.Run("CutLink", s.cutLink)
	t.Run("NothingLeft", s.nothingLeft)
}

// vms is the worker's VM calls, an End sent with the generation of the VM
// it names unless the case set one.
func (s suite) vms(t testing.TB) workerv1.VMsClient {
	return endAtGeneration{workerv1.NewVMsClient(s.p.Conn(t)), s.made}
}

type endAtGeneration struct {
	workerv1.VMsClient
	made *sync.Map
}

func (c endAtGeneration) End(ctx context.Context, r *workerv1.EndRequest, opts ...grpc.CallOption) (*workerv1.EndReply, error) {
	if g, ok := c.made.Load(r.GetVmId()); ok && r.GetGeneration() == 0 {
		r.Generation = g.(int64)
	}
	return c.VMsClient.End(ctx, r, opts...)
}

// processes is the worker's process calls, each sent with the generation
// of the VM it names unless the case set one.
func (s suite) processes(t testing.TB) workerv1.ProcessesClient {
	return atGeneration{workerv1.NewProcessesClient(s.p.Conn(t)), s.made}
}

type atGeneration struct {
	workerv1.ProcessesClient
	made *sync.Map
}

func (c atGeneration) of(id string, set int64) int64 {
	if g, ok := c.made.Load(id); ok && set == 0 {
		return g.(int64)
	}
	return set
}

func (c atGeneration) Start(ctx context.Context, r *workerv1.StartRequest, opts ...grpc.CallOption) (*workerv1.StartReply, error) {
	r.Generation = c.of(r.GetVmId(), r.GetGeneration())
	return c.ProcessesClient.Start(ctx, r, opts...)
}

func (c atGeneration) Read(ctx context.Context, r *workerv1.ReadRequest, opts ...grpc.CallOption) (*workerv1.ReadReply, error) {
	r.Generation = c.of(r.GetVmId(), r.GetGeneration())
	return c.ProcessesClient.Read(ctx, r, opts...)
}

func (c atGeneration) Write(ctx context.Context, r *workerv1.WriteRequest, opts ...grpc.CallOption) (*workerv1.WriteReply, error) {
	r.Generation = c.of(r.GetVmId(), r.GetGeneration())
	return c.ProcessesClient.Write(ctx, r, opts...)
}

func (c atGeneration) Signal(ctx context.Context, r *workerv1.SignalRequest, opts ...grpc.CallOption) (*workerv1.SignalReply, error) {
	r.Generation = c.of(r.GetVmId(), r.GetGeneration())
	return c.ProcessesClient.Signal(ctx, r, opts...)
}

func (c atGeneration) Status(ctx context.Context, r *workerv1.StatusRequest, opts ...grpc.CallOption) (*workerv1.StatusReply, error) {
	r.Generation = c.of(r.GetVmId(), r.GetGeneration())
	return c.ProcessesClient.Status(ctx, r, opts...)
}

func within(t testing.TB, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func (s suite) spec(lifetime int64) *workerv1.VMSpec {
	return &workerv1.VMSpec{Kind: workerv1.Kind_KIND_BARE, Image: s.p.Image, CpuMillis: 1000, MemoryBytes: 1 << 30, LifetimeSeconds: lifetime}
}

// grant signs a placement grant that covers a create of id with spec now,
// after edit changed it.
func (s suite) grant(t testing.TB, key ed25519.PrivateKey, id string, spec *workerv1.VMSpec, edit func(*placementv1.Grant)) string {
	t.Helper()
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	g := placementv1.Grant{
		Version: placementv1.Version, Cell: s.p.Cell, Worker: s.p.Worker, Team: s.p.Team, Controller: s.p.Controller, Epoch: s.p.Epoch,
		Session: id, Kind: placementv1.KindBare, Class: s.p.Class, Generation: s.generation.Add(1),
		Shape:   placementv1.Shape{CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes()},
		EndBy:   signed.At(now.Add(time.Duration(spec.GetLifetimeSeconds())*time.Second + s.p.Boot)),
		GrantID: hex.EncodeToString(random), IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)),
	}
	if edit != nil {
		edit(&g)
	}
	doc, err := placementv1.Sign(key, g)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// request is a create of id that its grant covers.
func (s suite) request(t testing.TB, id string, lifetime int64) *workerv1.CreateRequest {
	spec := s.spec(lifetime)
	return &workerv1.CreateRequest{VmId: id, Spec: spec, Grant: s.grant(t, s.p.Key, id, spec, nil)}
}

// endAfter has the case's end remove the VM req makes, at the generation
// of req's own grant: the VM is there at that generation whether or not
// the create was answered, and whatever else took the id before or after.
// A grant the suite's key did not sign makes no VM.
func (s suite) endAfter(t *testing.T, req *workerv1.CreateRequest) {
	t.Helper()
	grant, err := placementv1.Open(req.GetGrant(), s.p.Key.Public().(ed25519.PublicKey))
	if err != nil {
		return
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.p.Boot)
		defer cancel()
		end := &workerv1.EndRequest{VmId: req.GetVmId(), Generation: grant.Generation}
		if _, err := workerv1.NewVMsClient(s.p.Conn(t)).End(ctx, end); err != nil {
			t.Errorf("end %s at generation %d: %v", end.GetVmId(), end.GetGeneration(), err)
		}
	})
}

// create makes a VM that the case's end removes.
func (s suite) create(t *testing.T, id string, lifetime int64) *workerv1.VM {
	t.Helper()
	return s.createWith(t, s.request(t, id, lifetime))
}

func (s suite) createWith(t *testing.T, req *workerv1.CreateRequest) *workerv1.VM {
	t.Helper()
	id := req.GetVmId()
	s.endAfter(t, req)
	reply, err := s.vms(t).Create(within(t, s.p.Boot), req)
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	s.made.Store(id, reply.GetVm().GetGeneration())
	return reply.GetVm()
}

func wantCode(t *testing.T, what string, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Errorf("%s: got %v, want %s", what, err, code)
	}
}

func (s suite) listed(t *testing.T) map[string]*workerv1.VM {
	t.Helper()
	reply, err := s.vms(t).List(within(t, time.Minute), &workerv1.ListRequest{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	vms := map[string]*workerv1.VM{}
	for _, v := range reply.GetVms() {
		if v.GetTeam() != s.p.Team {
			t.Errorf("list shows VM %s of team %q on a link of team %q", v.GetVmId(), v.GetTeam(), s.p.Team)
		}
		vms[v.GetVmId()] = v
	}
	return vms
}

func (s suite) describe(t *testing.T) {
	reply, err := s.vms(t).Describe(within(t, time.Minute), &workerv1.DescribeRequest{Version: workerv1.Version, MinVersion: workerv1.MinVersion})
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if err = workerv1.Compatible(reply.GetVersion(), reply.GetMinVersion()); err != nil {
		t.Error(err)
	}
	if reply.GetTeam() != s.p.Team {
		t.Errorf("the worker serves team %q, want %q", reply.GetTeam(), s.p.Team)
	}
	bare := false
	for _, k := range reply.GetKinds() {
		bare = bare || k == workerv1.Kind_KIND_BARE
	}
	if !bare {
		t.Errorf("the worker serves kinds %v, without KIND_BARE", reply.GetKinds())
	}
	if max := reply.GetMaxLifetimeSeconds(); max < 1 || max > workerv1.MaxLifetimeSeconds {
		t.Errorf("max_lifetime_seconds is %d, want 1 to %d", max, workerv1.MaxLifetimeSeconds)
	}
	_, err = s.vms(t).Describe(within(t, time.Minute), &workerv1.DescribeRequest{Version: workerv1.Version + 2, MinVersion: workerv1.Version + 1})
	wantCode(t, "describe from a caller that needs a newer protocol", err, codes.FailedPrecondition)
	_, err = s.vms(t).Describe(within(t, time.Minute), &workerv1.DescribeRequest{})
	wantCode(t, "describe from a caller that speaks no version", err, codes.FailedPrecondition)
}

// unknownField is field 15000 with the varint 1, which no message of the
// protocol defines.
func unknownField(m proto.Message) {
	m.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 15000, protowire.VarintType), 1))
}

func (s suite) refusedCreates(t *testing.T) {
	cases := []struct {
		name string
		id   string
		edit func(*workerv1.CreateRequest)
	}{
		{"an id with a dash", "refused-1", func(*workerv1.CreateRequest) {}},
		{"an empty id", "", func(*workerv1.CreateRequest) {}},
		{"no spec", "refused2", func(r *workerv1.CreateRequest) { r.Spec = nil }},
		{"no kind", "refused3", func(r *workerv1.CreateRequest) { r.Spec.Kind = workerv1.Kind_KIND_UNSPECIFIED }},
		{"a kind the protocol does not have", "refused4", func(r *workerv1.CreateRequest) { r.Spec.Kind = 9999 }},
		{"an image by tag", "refused5", func(r *workerv1.CreateRequest) { r.Spec.Image = strings.SplitN(s.p.Image, "@", 2)[0] + ":latest" }},
		{"no lifetime", "refused6", func(r *workerv1.CreateRequest) { r.Spec.LifetimeSeconds = 0 }},
		{"a lifetime past the longest", "refused7", func(r *workerv1.CreateRequest) { r.Spec.LifetimeSeconds = workerv1.MaxLifetimeSeconds + 1 }},
		{"no memory", "refused8", func(r *workerv1.CreateRequest) { r.Spec.MemoryBytes = 0 }},
		{"no cpu", "refused9", func(r *workerv1.CreateRequest) { r.Spec.CpuMillis = 0 }},
		{"an unknown field in the request", "refused10", func(r *workerv1.CreateRequest) { unknownField(r) }},
		{"an unknown field in the spec", "refused11", func(r *workerv1.CreateRequest) { unknownField(r.Spec) }},
	}
	for _, c := range cases {
		// The form of a request is checked before its grant, so the grant
		// of every case is one for a well-formed id.
		req := s.request(t, "refused0", 60)
		req.VmId = c.id
		c.edit(req)
		_, err := s.vms(t).Create(within(t, s.p.Boot), req)
		wantCode(t, "create with "+c.name, err, codes.InvalidArgument)
	}
	for id := range s.listed(t) {
		if strings.HasPrefix(id, "refused") {
			t.Errorf("a refused create left VM %s", id)
		}
	}
}

// refusedGrants presents every grant that does not cover the create it
// comes with. The worker creates nothing for any.
func (s suite) refusedGrants(t *testing.T) {
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x5a}, ed25519.SeedSize))
	cases := []struct {
		name string
		key  ed25519.PrivateKey
		edit func(*placementv1.Grant)
	}{
		{"a key the worker does not trust", other, nil},
		{"another machine", s.p.Key, func(g *placementv1.Grant) { g.Worker += "x" }},
		{"another team", s.p.Key, func(g *placementv1.Grant) { g.Team = "tzzzzzzzzzzzz" }},
		{"another controller", s.p.Key, func(g *placementv1.Grant) { g.Controller += "x" }},
		{"another cell", s.p.Key, func(g *placementv1.Grant) { g.Cell += "x" }},
		{"another class", s.p.Key, func(g *placementv1.Grant) { g.Class += "x" }},
		{"a lower epoch", s.p.Key, func(g *placementv1.Grant) { g.Epoch-- }},
		{"another VM", s.p.Key, func(g *placementv1.Grant) { g.Session += "x" }},
		{"another kind", s.p.Key, func(g *placementv1.Grant) { g.Kind = "session" }},
		{"less CPU than asked", s.p.Key, func(g *placementv1.Grant) { g.Shape.CPUMillis-- }},
		{"less memory than asked", s.p.Key, func(g *placementv1.Grant) { g.Shape.MemoryBytes-- }},
		{"an end before the VM's", s.p.Key, func(g *placementv1.Grant) { g.EndBy = signed.At(time.Now().Add(30 * time.Second)) }},
		{"a window that has passed", s.p.Key, func(g *placementv1.Grant) {
			g.IssuedAt = signed.At(time.Now().Add(-5 * time.Minute))
			g.CreateBy = signed.At(g.IssuedAt.Add(placementv1.Life))
		}},
		{"a window yet to come", s.p.Key, func(g *placementv1.Grant) {
			g.IssuedAt = signed.At(time.Now().Add(5 * time.Minute))
			g.CreateBy = signed.At(g.IssuedAt.Add(placementv1.Life))
		}},
	}
	const id = "granted1"
	for _, c := range cases {
		spec := s.spec(600)
		_, err := s.vms(t).Create(within(t, s.p.Boot), &workerv1.CreateRequest{VmId: id, Spec: spec, Grant: s.grant(t, c.key, id, spec, c.edit)})
		wantCode(t, "create with a grant for "+c.name, err, codes.PermissionDenied)
	}
	good := s.request(t, id, 600)
	for name, doc := range map[string]string{
		"no grant":                       "",
		"a grant that is no envelope":    "grant",
		"a grant with its signature cut": good.GetGrant()[:len(good.GetGrant())-4],
	} {
		_, err := s.vms(t).Create(within(t, s.p.Boot), &workerv1.CreateRequest{VmId: id, Spec: good.GetSpec(), Grant: doc})
		wantCode(t, "create with "+name, err, codes.PermissionDenied)
	}
	if got := s.listed(t)[id]; got != nil {
		t.Fatalf("a create with no good grant left %v", got)
	}

	// A grant is used once: not for a second VM, and not again once its VM
	// has ended.
	s.createWith(t, good)
	second := &workerv1.CreateRequest{VmId: "granted2", Spec: good.GetSpec(), Grant: good.GetGrant()}
	_, err := s.vms(t).Create(within(t, s.p.Boot), second)
	wantCode(t, "create of a second VM with a used grant", err, codes.PermissionDenied)
	if _, err = s.vms(t).End(within(t, s.p.Boot), &workerv1.EndRequest{VmId: id}); err != nil {
		t.Fatalf("end %s: %v", id, err)
	}
	_, err = s.vms(t).Create(within(t, s.p.Boot), good)
	wantCode(t, "create with the grant of a VM that ended", err, codes.PermissionDenied)
	// A grant of a generation the worker has passed for the VM is refused
	// though nothing else is wrong with it.
	spec := s.spec(600)
	_, err = s.vms(t).Create(within(t, s.p.Boot), &workerv1.CreateRequest{VmId: id, Spec: spec, Grant: s.grant(t, s.p.Key, id, spec, func(g *placementv1.Grant) { g.Generation = 1 })})
	wantCode(t, "create with a grant of a passed generation", err, codes.PermissionDenied)
	for _, id := range []string{id, "granted2"} {
		if got := s.listed(t)[id]; got != nil {
			t.Errorf("list shows %v", got)
		}
	}
}

func (s suite) createRepeatEnd(t *testing.T) {
	const id = "repeat1"
	before := time.Now()
	req := s.request(t, id, 600)
	vm := s.createWith(t, req)
	if vm.GetVmId() != id || vm.GetTeam() != s.p.Team || vm.GetKind() != workerv1.Kind_KIND_BARE || vm.GetImage() != s.p.Image || vm.GetState() != workerv1.VMState_VM_STATE_RUNNING {
		t.Errorf("create answered %v", vm)
	}
	ends := time.Unix(vm.GetEndsAtUnix(), 0)
	if ends.Before(before.Add(599*time.Second)) || ends.After(time.Now().Add(601*time.Second)) {
		t.Errorf("a VM with 600 s to live, made between %s and now, ends at %s", before, ends)
	}
	again, err := s.vms(t).Create(within(t, s.p.Boot), req)
	if err != nil || !again.GetRepeat() || again.GetVm().GetEndsAtUnix() != vm.GetEndsAtUnix() {
		t.Errorf("a repeated create answered %v, %v: want the same VM as a repeat", again, err)
	}
	other := s.spec(600)
	other.MemoryBytes *= 2
	_, err = s.vms(t).Create(within(t, s.p.Boot), &workerv1.CreateRequest{VmId: id, Spec: other, Grant: req.GetGrant()})
	wantCode(t, "a repeated create with a changed spec", err, codes.PermissionDenied)
	_, err = s.vms(t).Create(within(t, s.p.Boot), &workerv1.CreateRequest{VmId: id, Spec: other, Grant: s.grant(t, s.p.Key, id, other, nil)})
	wantCode(t, "create of an id that exists, with a grant of its own", err, codes.AlreadyExists)
	if got := s.listed(t)[id]; got == nil || got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
		t.Errorf("list shows %v for a running VM", got)
	}
	ended, err := s.vms(t).End(within(t, s.p.Boot), &workerv1.EndRequest{VmId: id})
	if err != nil || !ended.GetExisted() {
		t.Errorf("end answered %v, %v", ended, err)
	}
	ended, err = s.vms(t).End(within(t, s.p.Boot), &workerv1.EndRequest{VmId: id})
	if err != nil || ended.GetExisted() {
		t.Errorf("end of an ended VM answered %v, %v: want success with existed unset", ended, err)
	}
	if got := s.listed(t)[id]; got != nil {
		t.Errorf("list shows %v after its end", got)
	}
	_, err = s.processes(t).Start(within(t, time.Minute), &workerv1.StartRequest{VmId: id, ProcessId: "p1", Argv: []string{"/bin/sh", "-c", "true"}})
	wantCode(t, "start in an ended VM", err, codes.NotFound)
}

// endAfterReplacement: an End names the generation it ends. One that names
// a generation the VM does not have, as the repeat of an End does once the
// id has a new VM, ends nothing.
func (s suite) endAfterReplacement(t *testing.T) {
	const id = "replace1"
	first := s.create(t, id, 600)
	end := func(generation int64) (*workerv1.EndReply, error) {
		return workerv1.NewVMsClient(s.p.Conn(t)).End(within(t, s.p.Boot), &workerv1.EndRequest{VmId: id, Generation: generation})
	}
	for _, generation := range []int64{0, -1} {
		_, err := end(generation)
		wantCode(t, "end at a generation below 1", err, codes.InvalidArgument)
	}
	if got := s.listed(t)[id]; got.GetGeneration() != first.GetGeneration() {
		t.Fatalf("after ends that name no generation, list shows %v", got)
	}
	if ended, err := end(first.GetGeneration()); err != nil || !ended.GetExisted() {
		t.Fatalf("end at the VM's generation answered %v, %v", ended, err)
	}
	second := s.create(t, id, 600)
	if second.GetGeneration() <= first.GetGeneration() {
		t.Fatalf("the VM that took the id is of generation %d, after %d", second.GetGeneration(), first.GetGeneration())
	}
	s.start(t, id, "p1", `echo up; exec sleep 600`)
	for _, generation := range []int64{first.GetGeneration(), second.GetGeneration() + 1} {
		if ended, err := end(generation); err != nil || ended.GetExisted() {
			t.Errorf("end at generation %d of a VM of generation %d answered %v, %v: want success with existed unset", generation, second.GetGeneration(), ended, err)
		}
	}
	if got := s.listed(t)[id]; got.GetGeneration() != second.GetGeneration() || got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
		t.Errorf("after ends at other generations, list shows %v", got)
	}
	if state, err := s.processes(t).Status(within(t, time.Minute), &workerv1.StatusRequest{VmId: id, ProcessId: "p1"}); err != nil || state.GetExited() {
		t.Errorf("after ends at other generations, the VM's process is %v, %v", state, err)
	}
	if ended, err := end(second.GetGeneration()); err != nil || !ended.GetExisted() {
		t.Errorf("end at the VM's generation answered %v, %v", ended, err)
	}
}

// readSome reads at most max bytes of stream at offset, again until a
// byte arrives, and fails when the answer starts anywhere else.
func (s suite) readSome(t *testing.T, vm, process string, stream workerv1.Stream, offset int64, max uint32) []byte {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		reply, err := s.processes(t).Read(within(t, time.Minute), &workerv1.ReadRequest{VmId: vm, ProcessId: process, Stream: stream, Offset: offset, MaxBytes: max, WaitMillis: 2000})
		if err != nil {
			t.Fatalf("read %s of %s at %d: %v", stream, process, offset, err)
		}
		if reply.GetOffset() != offset || len(reply.GetData()) > int(max) {
			t.Fatalf("read of at most %d bytes of %s of %s at %d answered %d bytes from offset %d", max, stream, process, offset, len(reply.GetData()), reply.GetOffset())
		}
		if len(reply.GetData()) > 0 {
			return reply.GetData()
		}
		if reply.GetEof() || time.Now().After(deadline) {
			t.Fatalf("read %s of %s at %d: no byte, eof %t", stream, process, offset, reply.GetEof())
		}
	}
}

// readExactly reads the n bytes of stream from offset and never asks for,
// or acknowledges, a byte past them: a read may answer with fewer bytes
// than it was asked for.
func (s suite) readExactly(t *testing.T, vm, process string, stream workerv1.Stream, offset int64, n int) []byte {
	t.Helper()
	var got []byte
	for len(got) < n {
		got = append(got, s.readSome(t, vm, process, stream, offset+int64(len(got)), uint32(n-len(got)))...)
	}
	return got
}

// readAll reads stream from offset until want bytes arrived or the stream
// ended, and returns them with the offset after them.
func (s suite) readAll(t *testing.T, vm, process string, stream workerv1.Stream, offset int64, want int) ([]byte, int64, bool) {
	t.Helper()
	var got []byte
	deadline := time.Now().Add(time.Minute)
	for {
		reply, err := s.processes(t).Read(within(t, time.Minute), &workerv1.ReadRequest{VmId: vm, ProcessId: process, Stream: stream, Offset: offset, WaitMillis: 2000})
		if err != nil {
			t.Fatalf("read %s of %s at %d: %v", stream, process, offset, err)
		}
		if reply.GetOffset() != offset {
			t.Fatalf("read %s of %s at %d answered from offset %d", stream, process, offset, reply.GetOffset())
		}
		got = append(got, reply.GetData()...)
		offset += int64(len(reply.GetData()))
		if reply.GetEof() || (want >= 0 && len(got) >= want) {
			return got, offset, reply.GetEof()
		}
		if time.Now().After(deadline) {
			t.Fatalf("read %s of %s: %d of %d bytes after a minute: %q", stream, process, len(got), want, got)
		}
	}
}

func (s suite) exit(t *testing.T, vm, process string) int32 {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		reply, err := s.processes(t).Status(within(t, time.Minute), &workerv1.StatusRequest{VmId: vm, ProcessId: process, WaitMillis: 2000})
		if err != nil {
			t.Fatalf("status of %s: %v", process, err)
		}
		if reply.GetExited() {
			return reply.GetExitCode()
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not exit within a minute", process)
		}
	}
}

func (s suite) start(t *testing.T, vm, process, script string) {
	t.Helper()
	reply, err := s.processes(t).Start(within(t, time.Minute), &workerv1.StartRequest{VmId: vm, ProcessId: process, Argv: []string{"/bin/sh", "-c", script}, Env: []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}})
	if err != nil || reply.GetRepeat() || reply.GetStartExitCode() != 0 {
		t.Fatalf("start %s: %v, %v", process, reply, err)
	}
}

func (s suite) process(t *testing.T) {
	const vm = "proc1"
	s.create(t, vm, 600)
	s.start(t, vm, "p1", `echo "out $GREETING"; echo err >&2; cat; exit 7`)
	out, offset, _ := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, 0, len("out \n"))
	if string(out) != "out \n" {
		t.Errorf("stdout is %q, want %q: env is the whole environment", out, "out \n")
	}
	errOut, _, _ := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDERR, 0, len("err\n"))
	if string(errOut) != "err\n" {
		t.Errorf("stderr is %q, want %q", errOut, "err\n")
	}
	written, err := s.processes(t).Write(within(t, time.Minute), &workerv1.WriteRequest{VmId: vm, ProcessId: "p1", Data: []byte("typed\n")})
	if err != nil || written.GetWritten() != 6 {
		t.Fatalf("write answered %v, %v", written, err)
	}
	out, offset, _ = s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, offset, len("typed\n"))
	if string(out) != "typed\n" {
		t.Errorf("stdout after the write is %q, want %q", out, "typed\n")
	}
	st, err := s.processes(t).Status(within(t, time.Minute), &workerv1.StatusRequest{VmId: vm, ProcessId: "p1"})
	if err != nil || st.GetExited() {
		t.Errorf("status of a process that reads its input answered %v, %v", st, err)
	}
	if _, err = s.processes(t).Write(within(t, time.Minute), &workerv1.WriteRequest{VmId: vm, ProcessId: "p1", Close: true}); err != nil {
		t.Fatalf("close the input: %v", err)
	}
	if rest, _, eof := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, offset, -1); len(rest) != 0 || !eof {
		t.Errorf("stdout after the input closed: %q, eof %v", rest, eof)
	}
	if code := s.exit(t, vm, "p1"); code != 7 {
		t.Errorf("exit code %d, want 7", code)
	}
	again, err := s.processes(t).Start(within(t, time.Minute), &workerv1.StartRequest{VmId: vm, ProcessId: "p1", Argv: []string{"/bin/sh", "-c", "echo twice"}})
	if err != nil || !again.GetRepeat() {
		t.Errorf("a repeated start answered %v, %v: want a repeat", again, err)
	}
	missing, err := s.processes(t).Start(within(t, time.Minute), &workerv1.StartRequest{VmId: vm, ProcessId: "p2", Argv: []string{"/no/such/program"}})
	if err != nil || missing.GetStartExitCode() != 127 || missing.GetStartError() == "" {
		t.Errorf("start of a program that is not there answered %v, %v: want start_exit_code 127 and its error", missing, err)
	}
	s.start(t, vm, "p3", `pwd`)
	if out, _, _ = s.readAll(t, vm, "p3", workerv1.Stream_STREAM_STDOUT, 0, -1); string(out) != "/\n" {
		t.Errorf("a start with no dir ran in %q, want /", out)
	}
}

func (s suite) readFromOffset(t *testing.T) {
	const vm = "offset1"
	const out = workerv1.Stream_STREAM_STDOUT
	s.create(t, vm, 600)
	s.start(t, vm, "p1", `printf 0123456789; cat >/dev/null`)
	if got := s.readExactly(t, vm, "p1", out, 0, 4); string(got) != "0123" {
		t.Fatalf("the first 4 bytes are %q", got)
	}
	// A read that got no answer is sent again: nothing past offset 4 is
	// acknowledged, so the worker still holds the bytes from there.
	for range 2 {
		if got := s.readSome(t, vm, "p1", out, 4, 3); !bytes.HasPrefix([]byte("456"), got) {
			t.Fatalf("a read of at most 3 bytes at 4 answered %q: want the start of 456", got)
		}
	}
	if got := s.readExactly(t, vm, "p1", out, 4, 6); string(got) != "456789" {
		t.Fatalf("the bytes from 4 are %q", got)
	}
	began := time.Now()
	reply, err := s.processes(t).Read(within(t, time.Minute), &workerv1.ReadRequest{VmId: vm, ProcessId: "p1", Stream: workerv1.Stream_STREAM_STDOUT, Offset: 10, WaitMillis: 300})
	if err != nil || reply.GetOffset() != 10 || len(reply.GetData()) != 0 || reply.GetEof() {
		t.Errorf("read at the end of a live stream answered %v, %v: want no data at 10", reply, err)
	}
	if waited := time.Since(began); waited < 250*time.Millisecond || waited > 20*time.Second {
		t.Errorf("a read with wait_millis 300 answered after %s", waited)
	}
}

func (s suite) signal(t *testing.T) {
	const vm = "signal1"
	s.create(t, vm, 600)
	s.start(t, vm, "p1", `echo up; exec sleep 600`)
	s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, 0, 3)
	if _, err := s.processes(t).Signal(within(t, time.Minute), &workerv1.SignalRequest{VmId: vm, ProcessId: "p1", Signal: 15}); err != nil {
		t.Fatalf("signal: %v", err)
	}
	if code := s.exit(t, vm, "p1"); code != 128+15 {
		t.Errorf("exit code %d after SIGTERM, want %d", code, 128+15)
	}
}

func (s suite) refusedProcessCalls(t *testing.T) {
	const vm = "refproc1"
	s.create(t, vm, 600)
	p := s.processes(t)
	ctx := within(t, time.Minute)
	_, err := p.Start(ctx, &workerv1.StartRequest{VmId: "nosuchvm", ProcessId: "p1", Argv: []string{"/bin/sh"}})
	wantCode(t, "start in a VM that does not exist", err, codes.NotFound)
	_, err = p.Read(ctx, &workerv1.ReadRequest{VmId: vm, ProcessId: "never", Stream: workerv1.Stream_STREAM_STDOUT})
	wantCode(t, "read of a process that never started", err, codes.NotFound)
	_, err = p.Status(ctx, &workerv1.StatusRequest{VmId: vm, ProcessId: "never"})
	wantCode(t, "status of a process that never started", err, codes.NotFound)
	_, err = p.Start(ctx, &workerv1.StartRequest{VmId: vm, ProcessId: "p1"})
	wantCode(t, "start with no argv", err, codes.InvalidArgument)
	_, err = p.Start(ctx, &workerv1.StartRequest{VmId: vm, ProcessId: "P1", Argv: []string{"/bin/sh"}})
	wantCode(t, "start with an upper-case id", err, codes.InvalidArgument)
	_, err = p.Start(ctx, &workerv1.StartRequest{VmId: vm, ProcessId: "p1", Argv: []string{"/bin/sh"}, User: "root"})
	wantCode(t, "start with a user name", err, codes.InvalidArgument)
	req := &workerv1.StartRequest{VmId: vm, ProcessId: "p1", Argv: []string{"/bin/sh"}}
	unknownField(req)
	_, err = p.Start(ctx, req)
	wantCode(t, "start with an unknown field", err, codes.InvalidArgument)
	s.start(t, vm, "p2", `cat`)
	made, _ := s.made.Load(vm)
	for _, generation := range []int64{made.(int64) - 1, made.(int64) + 1} {
		_, err = p.Status(ctx, &workerv1.StatusRequest{VmId: vm, ProcessId: "p2", Generation: generation})
		wantCode(t, "status of a process in another generation of its VM", err, codes.NotFound)
		_, err = p.Signal(ctx, &workerv1.SignalRequest{VmId: vm, ProcessId: "p2", Signal: 9, Generation: generation})
		wantCode(t, "signal to a process in another generation of its VM", err, codes.NotFound)
		_, err = p.Start(ctx, &workerv1.StartRequest{VmId: vm, ProcessId: "p3", Argv: []string{"/bin/sh"}, Generation: generation})
		wantCode(t, "start in another generation of a VM", err, codes.NotFound)
	}
	state, err := p.Status(ctx, &workerv1.StatusRequest{VmId: vm, ProcessId: "p2"})
	if err != nil || state.GetExited() {
		t.Errorf("after signals to other generations, the process is %v, %v", state, err)
	}
	_, err = p.Read(ctx, &workerv1.ReadRequest{VmId: vm, ProcessId: "p2"})
	wantCode(t, "read that names no stream", err, codes.InvalidArgument)
	_, err = p.Read(ctx, &workerv1.ReadRequest{VmId: vm, ProcessId: "p2", Stream: workerv1.Stream_STREAM_STDOUT, Offset: -1})
	wantCode(t, "read at a negative offset", err, codes.InvalidArgument)
	_, err = p.Write(ctx, &workerv1.WriteRequest{VmId: vm, ProcessId: "p2", Data: make([]byte, workerv1.MaxChunkBytes+1)})
	wantCode(t, "write of more than a chunk", err, codes.InvalidArgument)
	_, err = p.Signal(ctx, &workerv1.SignalRequest{VmId: vm, ProcessId: "p2", Signal: 0})
	wantCode(t, "signal 0", err, codes.InvalidArgument)
}

func (s suite) lifetime(t *testing.T) {
	const id = "short1"
	vm := s.create(t, id, 5)
	deadline := time.Unix(vm.GetEndsAtUnix(), 0).Add(s.p.Removal)
	for s.listed(t)[id] != nil {
		if time.Now().After(deadline) {
			t.Fatalf("a VM with 5 s to live is still listed %s after its end", s.p.Removal)
		}
		time.Sleep(time.Second)
	}
	if time.Now().Before(time.Unix(vm.GetEndsAtUnix(), 0).Add(-2 * time.Second)) {
		t.Errorf("the VM was gone before its lifetime ended at %s", time.Unix(vm.GetEndsAtUnix(), 0))
	}
}

func (s suite) cutLink(t *testing.T) {
	if s.p.Cut == nil {
		t.Skip("the peer cannot cut its link")
	}
	const vm = "cut1"
	s.create(t, vm, 1800)
	s.start(t, vm, "p1", `echo before; sleep 3; echo during; read word; echo "after $word"`)
	before, offset, _ := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, 0, len("before\n"))
	if string(before) != "before\n" {
		t.Fatalf("stdout before the cut is %q", before)
	}
	s.p.Cut(t)
	during, offset, _ := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, offset, len("during\n"))
	if string(during) != "during\n" {
		t.Errorf("stdout from offset %d after the cut is %q, want %q", len(before), during, "during\n")
	}
	if _, err := s.processes(t).Write(within(t, time.Minute), &workerv1.WriteRequest{VmId: vm, ProcessId: "p1", Data: []byte("typed\n"), Close: true}); err != nil {
		t.Fatalf("write after the cut: %v", err)
	}
	after, _, eof := s.readAll(t, vm, "p1", workerv1.Stream_STREAM_STDOUT, offset, -1)
	if string(after) != "after typed\n" || !eof {
		t.Errorf("stdout to its end is %q, eof %v, want %q", after, eof, "after typed\n")
	}
	if code := s.exit(t, vm, "p1"); code != 0 {
		t.Errorf("exit code %d, want 0", code)
	}
	if got := s.listed(t)[vm]; got == nil || got.GetState() != workerv1.VMState_VM_STATE_RUNNING {
		t.Errorf("list shows %v for the VM after the cut", got)
	}
	ended, err := s.vms(t).End(within(t, s.p.Boot), &workerv1.EndRequest{VmId: vm})
	if err != nil || !ended.GetExisted() {
		t.Errorf("end after the cut answered %v, %v", ended, err)
	}
}

// nothingLeft runs last: every case ended what it made.
func (s suite) nothingLeft(t *testing.T) {
	if vms := s.listed(t); len(vms) != 0 {
		t.Errorf("the suite's cases ended and the worker still lists %v", vms)
	}
}
