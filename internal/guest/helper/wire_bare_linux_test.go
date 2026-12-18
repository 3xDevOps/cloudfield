package helper

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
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
