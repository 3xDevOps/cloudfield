package conformance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// output is what every process of the strict worker has written.
const output = "0123456789"

// strictWorker is a worker that does only what the protocol asks of it,
// where a lenient one hides a caller's mistake: a read answers with at
// most 2 bytes, a byte is gone as soon as a read acknowledged it, and an
// End ends only the generation it names. It runs no program: every
// process has written output and waits.
type strictWorker struct {
	workerv1.UnimplementedVMsServer
	workerv1.UnimplementedProcessesServer
	key ed25519.PublicKey

	mu  sync.Mutex
	vms map[string]*workerv1.VM
	// acknowledged is how many bytes of a VM's process a read has
	// acknowledged.
	acknowledged map[string]int64
	// unanswered holds the ids whose next create is done and gets no
	// answer, as when the link drops before the reply.
	unanswered map[string]bool
}

func (w *strictWorker) Create(_ context.Context, r *workerv1.CreateRequest) (*workerv1.CreateReply, error) {
	grant, err := placementv1.Open(r.GetGrant(), w.key)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.vms[r.GetVmId()] != nil {
		return nil, status.Error(codes.AlreadyExists, "the id has a VM")
	}
	vm := &workerv1.VM{
		VmId: r.GetVmId(), Team: grant.Team, Kind: r.GetSpec().GetKind(), Image: r.GetSpec().GetImage(), State: workerv1.VMState_VM_STATE_RUNNING,
		EndsAtUnix: time.Now().Unix() + r.GetSpec().GetLifetimeSeconds(), Generation: grant.Generation,
	}
	w.vms[vm.GetVmId()], w.acknowledged[vm.GetVmId()] = vm, 0
	if w.unanswered[vm.GetVmId()] {
		delete(w.unanswered, vm.GetVmId())
		return nil, status.Error(codes.Unavailable, "the link dropped")
	}
	return &workerv1.CreateReply{Vm: vm}, nil
}

func (w *strictWorker) End(_ context.Context, r *workerv1.EndRequest) (*workerv1.EndReply, error) {
	if r.GetGeneration() < 1 {
		return nil, status.Error(codes.InvalidArgument, "an end names a generation")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if vm := w.vms[r.GetVmId()]; vm == nil || vm.GetGeneration() != r.GetGeneration() {
		return &workerv1.EndReply{}, nil
	}
	delete(w.vms, r.GetVmId())
	return &workerv1.EndReply{Existed: true}, nil
}

func (w *strictWorker) List(context.Context, *workerv1.ListRequest) (*workerv1.ListReply, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	reply := &workerv1.ListReply{}
	for _, vm := range w.vms {
		reply.Vms = append(reply.Vms, vm)
	}
	return reply, nil
}

// has answers NOT_FOUND unless the VM is there at that generation.
func (w *strictWorker) has(id string, generation int64) error {
	if vm := w.vms[id]; vm == nil || vm.GetGeneration() != generation {
		return status.Error(codes.NotFound, "no such VM")
	}
	return nil
}

func (w *strictWorker) Start(_ context.Context, r *workerv1.StartRequest) (*workerv1.StartReply, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &workerv1.StartReply{}, w.has(r.GetVmId(), r.GetGeneration())
}

func (w *strictWorker) Status(_ context.Context, r *workerv1.StatusRequest) (*workerv1.StatusReply, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &workerv1.StatusReply{}, w.has(r.GetVmId(), r.GetGeneration())
}

func (w *strictWorker) Read(ctx context.Context, r *workerv1.ReadRequest) (*workerv1.ReadReply, error) {
	w.mu.Lock()
	err := w.has(r.GetVmId(), r.GetGeneration())
	held := w.acknowledged[r.GetVmId()]
	if err == nil && r.GetOffset() >= held {
		w.acknowledged[r.GetVmId()] = r.GetOffset()
	}
	w.mu.Unlock()
	switch {
	case err != nil:
		return nil, err
	case r.GetOffset() < held:
		return nil, status.Errorf(codes.OutOfRange, "the stream is held from offset %d", held)
	case r.GetOffset() >= int64(len(output)):
		select {
		case <-time.After(time.Duration(r.GetWaitMillis()) * time.Millisecond):
		case <-ctx.Done():
		}
		return &workerv1.ReadReply{Offset: r.GetOffset()}, nil
	}
	n := min(2, int64(len(output))-r.GetOffset())
	if r.GetMaxBytes() > 0 {
		n = min(n, int64(r.GetMaxBytes()))
	}
	return &workerv1.ReadReply{Offset: r.GetOffset(), Data: []byte(output[r.GetOffset() : r.GetOffset()+n])}, nil
}

// The cases that read by offset and end by generation pass against a
// worker that answers reads short, drops what a read acknowledged and
// ends only the generation an End names, and the suite leaves it with no
// VM.
func TestCasesAgainstAStrictWorker(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	worker := &strictWorker{key: key.Public().(ed25519.PublicKey), vms: map[string]*workerv1.VM{}, acknowledged: map[string]int64{}, unanswered: map[string]bool{}}
	server := grpc.NewServer()
	workerv1.RegisterVMsServer(server, worker)
	workerv1.RegisterProcessesServer(server, worker)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///worker", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s := suite{Peer{
		Conn:  func(testing.TB) grpc.ClientConnInterface { return conn },
		Image: "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Team:  workerv1.TeamLocal, Key: key, Worker: "host1", Controller: "srv1", Epoch: 2, Boot: time.Minute, Removal: time.Minute,
	}, new(atomic.Int64), new(sync.Map)}
	t.Run("ReadFromOffset", s.readFromOffset)
	t.Run("EndAfterReplacement", s.endAfterReplacement)
	// A case's end removes the VM of a create that was done and never
	// answered, though the id had an earlier VM whose generation is the
	// last one the suite was told.
	t.Run("CreateWithNoAnswer", func(t *testing.T) {
		const id = "unanswered1"
		first := s.create(t, id, 600)
		if ended, err := s.vms(t).End(within(t, time.Minute), &workerv1.EndRequest{VmId: id}); err != nil || !ended.GetExisted() {
			t.Fatalf("end answered %v, %v", ended, err)
		}
		worker.mu.Lock()
		worker.unanswered[id] = true
		worker.mu.Unlock()
		req := s.request(t, id, 600)
		s.endAfter(t, req)
		_, err := s.vms(t).Create(within(t, time.Minute), req)
		wantCode(t, "a create whose answer is lost", err, codes.Unavailable)
		if got := s.listed(t)[id]; got.GetGeneration() <= first.GetGeneration() {
			t.Fatalf("after the create, list shows %v", got)
		}
	})
	t.Run("NothingLeft", s.nothingLeft)
}
