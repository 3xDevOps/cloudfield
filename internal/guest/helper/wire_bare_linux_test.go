package helper

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostbare"
	"github.com/3xDevOps/cloudfield/internal/hostbare/baretest"
	"github.com/3xDevOps/cloudfield/wire/conformance"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

// oneVM is the test's one helper as the helper of one VM: every VM of the
// test shares it, so each keeps its process ids apart, and a process runs
// as the test's user, since the test is not root.
type oneVM struct {
	hostbare.Guest
	vm string
}

func (g oneVM) Spawn(ctx context.Context, spec guest.ProcessSpec) error {
	spec.ID = g.vm + "/" + spec.ID
	if spec.User == "" {
		spec.User = self
	}
	return g.Guest.Spawn(ctx, spec)
}

func (g oneVM) Process(id string) hostbare.Process { return g.Guest.Process(g.vm + "/" + id) }

// The service that runs bare VMs on a host passes the worker's conformance
// suite with a real helper behind it, which it calls with the wire
// module's messages. The VMs themselves are stand-ins.
//
// It starts the helper's reaper, which from then on collects every child
// of the test binary, os/exec's included. Tests run in the order of their
// files, so this file's name keeps it after the git tests, which wait for
// git with os/exec, as helper_linux_test.go's name keeps its own.
func TestBareVMsPassConformanceOnTheHelper(t *testing.T) {
	socket, _ := startHelper(t)
	engine := baretest.NewEngine()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	svc, err := hostbare.New(t.Context(), hostbare.Config{
		Engine: engine, Journal: filepath.Join(t.TempDir(), "bare.json"), Now: time.Now,
		Dial: func(vm string) (hostbare.Guest, error) {
			if _, err := engine.Dial(vm); err != nil {
				return nil, err
			}
			helper, err := hostbare.DialHelper(socket)
			if err != nil {
				return nil, err
			}
			return oneVM{Guest: helper, vm: vm}, nil
		},
		Pin:   hostbare.Pin{Worker: "host1", Controller: "srv1", Team: workerv1.TeamLocal, PlacementKey: key.Public().(ed25519.PublicKey)},
		Epoch: func(context.Context) int64 { return 2 },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.Run(ctx, 200*time.Millisecond)
	server := grpc.NewServer()
	workerv1.RegisterVMsServer(server, svc)
	workerv1.RegisterProcessesServer(server, svc)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	var mu sync.Mutex
	var conn *grpc.ClientConn
	link := func(t testing.TB) *grpc.ClientConn {
		mu.Lock()
		defer mu.Unlock()
		if conn == nil {
			conn, err = grpc.NewClient("passthrough:///worker", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
			if err != nil {
				t.Fatal(err)
			}
		}
		return conn
	}
	cut := func(testing.TB) {
		mu.Lock()
		defer mu.Unlock()
		if conn != nil {
			_ = conn.Close()
			conn = nil
		}
	}
	t.Cleanup(func() { cut(t) })
	conformance.Run(t, conformance.Peer{
		Conn:  func(t testing.TB) grpc.ClientConnInterface { return link(t) },
		Cut:   cut,
		Image: "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Team:  workerv1.TeamLocal, Key: key, Worker: "host1", Controller: "srv1", Epoch: 2,
		Boot: 20 * time.Second, Removal: 10 * time.Second,
	})
}

// The helper of a bare VM keeps every process id it was given for the VM's
// life: output nobody has read is still there after 128 later processes
// and a restart of the host's service, an id that was read to its end is
// still used, and the VM takes no id beyond its 128, while a repeat of one
// it has is answered as a repeat.
func TestABareVMsHelperKeepsEveryProcessID(t *testing.T) {
	socket, _ := startHelper(t)
	testProcs.mu.Lock()
	testProcs.bare, testProcs.kept = true, 0
	testProcs.mu.Unlock()
	t.Cleanup(func() {
		testProcs.mu.Lock()
		testProcs.bare = false
		testProcs.mu.Unlock()
	})
	engine := baretest.NewEngine()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	journal := filepath.Join(t.TempDir(), "bare.json")
	serve := func() *hostbare.Service {
		svc, err := hostbare.New(t.Context(), hostbare.Config{
			Engine: engine, Journal: journal, Now: time.Now,
			Dial: func(vm string) (hostbare.Guest, error) {
				helper, err := hostbare.DialHelper(socket)
				if err != nil {
					return nil, err
				}
				return oneVM{Guest: helper, vm: t.Name() + "/" + vm}, nil
			},
			Pin:   hostbare.Pin{Worker: "host1", Controller: "srv1", Team: workerv1.TeamLocal, PlacementKey: key.Public().(ed25519.PublicKey)},
			Epoch: func(context.Context) int64 { return 2 },
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := serve()
	req, err := baretest.Request(key, "vm1", "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = svc.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	start := func(id string) (*workerv1.StartReply, error) {
		return svc.Start(ctx, &workerv1.StartRequest{VmId: "vm1", Generation: 1, ProcessId: id, Argv: []string{"/bin/sh", "-c", "echo " + id}})
	}
	// read reads the process's output from its start to its end.
	read := func(svc *hostbare.Service, id string) string {
		t.Helper()
		var out []byte
		for {
			reply, readErr := svc.Read(ctx, &workerv1.ReadRequest{
				VmId: "vm1", Generation: 1, ProcessId: id, Stream: workerv1.Stream_STREAM_STDOUT, Offset: int64(len(out)), WaitMillis: workerv1.MaxWaitMillis,
			})
			if readErr != nil {
				t.Errorf("read %s: %v", id, readErr)
				return string(out)
			}
			if out = append(out, reply.GetData()...); reply.GetEof() {
				return string(out)
			}
		}
	}
	exited := func(id string) {
		t.Helper()
		state, statusErr := svc.Status(ctx, &workerv1.StatusRequest{VmId: "vm1", Generation: 1, ProcessId: id, WaitMillis: workerv1.MaxWaitMillis})
		if statusErr != nil || !state.GetExited() {
			t.Fatalf("status of %s = %v, %v", id, state, statusErr)
		}
	}

	if _, err = start("unread"); err != nil {
		t.Fatal(err)
	}
	if _, err = start("settled"); err != nil {
		t.Fatal(err)
	}
	if got := read(svc, "settled"); got != "settled\n" {
		t.Fatalf("the output of settled is %q", got)
	}
	if _, err = svc.Read(ctx, &workerv1.ReadRequest{VmId: "vm1", Generation: 1, ProcessId: "settled", Stream: workerv1.Stream_STREAM_STDERR, WaitMillis: workerv1.MaxWaitMillis}); err != nil {
		t.Fatal(err)
	}
	exited("settled")
	for i := 2; i < guest.MaxBareProcesses; i++ {
		id := fmt.Sprintf("later%d", i)
		if _, err = start(id); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
		exited(id)
	}

	if _, err = start("onemore"); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a start of process id %d = %v, want ResourceExhausted", guest.MaxBareProcesses+1, err)
	}
	for _, id := range []string{"unread", "settled"} {
		if again, startErr := start(id); startErr != nil || !again.GetRepeat() {
			t.Errorf("a repeat of the start of %s with the VM full = %v, %v, want a repeat", id, again, startErr)
		}
	}
	if got := read(serve(), "unread"); got != "unread\n" {
		t.Errorf("after %d later processes and a restart the output of unread is %q", guest.MaxBareProcesses-1, got)
	}
}
