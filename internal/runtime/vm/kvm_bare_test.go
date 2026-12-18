//go:build kvm

package vm_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/3xDevOps/cloudfield/internal/hostbare"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	"github.com/3xDevOps/cloudfield/wire/conformance"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

// TestKVMBareVMsPassConformance runs the worker's conformance suite
// against the service a host answers with, over real bare VMs: each is
// made from an image by its digest, runs the suite's programs through its
// helper and is gone at its end.
func TestKVMBareVMsPassConformance(t *testing.T) {
	host := vm.KVMHost(t)
	tag, err := name.ParseReference("docker.io/library/ubuntu:24.04")
	if err != nil {
		t.Fatal(err)
	}
	head, err := remote.Head(tag, remote.WithContext(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	image := tag.Context().Name() + "@" + head.Digest.String()

	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	svc, err := hostbare.New(t.Context(), hostbare.Config{
		Engine: host, Journal: filepath.Join(t.TempDir(), "bare.json"), Now: time.Now,
		Dial: func(key string) (hostbare.Guest, error) {
			path, pathErr := host.VsockPath(key)
			if pathErr != nil {
				return nil, pathErr
			}
			return hostbare.DialHelper(path)
		},
		Pin:   hostbare.Pin{Worker: "host1", Controller: "srv1", Team: workerv1.TeamLocal, PlacementKey: key.Public().(ed25519.PublicKey)},
		Epoch: func(context.Context) int64 { return 2 },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.Run(ctx, time.Second)
	server := grpc.NewServer()
	workerv1.RegisterVMsServer(server, svc)
	workerv1.RegisterProcessesServer(server, svc)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	var mu sync.Mutex
	var conn *grpc.ClientConn
	link := func(t testing.TB) grpc.ClientConnInterface {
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
		Conn: link, Cut: cut, Image: image, Team: workerv1.TeamLocal, Key: key, Worker: "host1", Controller: "srv1", Epoch: 2,
		Boot: 5 * time.Minute, Removal: time.Minute,
	})

	// A bare VM's guest sees the helper's disk and its root, and no swap.
	now := time.Now()
	spec := &workerv1.VMSpec{Kind: workerv1.Kind_KIND_BARE, Image: image, CpuMillis: 1000, MemoryBytes: 1 << 30, LifetimeSeconds: 300}
	grant, err := placementv1.Sign(key, placementv1.Grant{
		Version: placementv1.Version, Worker: "host1", Team: workerv1.TeamLocal, Controller: "srv1", Epoch: 2,
		Session: "disks", Kind: placementv1.KindBare, Generation: 1, Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30},
		EndBy: signed.At(now.Add(10 * time.Minute)), GrantID: "grantfordisksgeneration1", IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)),
	})
	if err != nil {
		t.Fatal(err)
	}
	api, processes := workerv1.NewVMsClient(link(t)), workerv1.NewProcessesClient(link(t))
	if _, err = api.Create(t.Context(), &workerv1.CreateRequest{VmId: "disks", Spec: spec, Grant: grant}); err != nil {
		t.Fatal(err)
	}
	_, err = processes.Start(t.Context(), &workerv1.StartRequest{
		VmId: "disks", Generation: 1, ProcessId: "look",
		Argv: []string{"/bin/sh", "-c", "cat /proc/swaps; for d in /sys/block/vd*; do cat $d/serial; echo; done"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var seen []byte
	for {
		reply, readErr := processes.Read(t.Context(), &workerv1.ReadRequest{
			VmId: "disks", Generation: 1, ProcessId: "look", Stream: workerv1.Stream_STREAM_STDOUT, Offset: int64(len(seen)), WaitMillis: workerv1.MaxWaitMillis,
		})
		if readErr != nil {
			t.Fatal(readErr)
		}
		if seen = append(seen, reply.GetData()...); reply.GetEof() {
			break
		}
	}
	words := strings.Fields(string(seen))
	if !slices.Contains(words, "root") || slices.Contains(words, "data") || slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, "/") }) {
		t.Errorf("a bare VM's guest has the swap and the disks %q, want no swap file and no data disk beside its root", seen)
	}
	if _, err = api.End(t.Context(), &workerv1.EndRequest{VmId: "disks", Generation: 1}); err != nil {
		t.Fatal(err)
	}

	vms, err := host.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vms {
		if v.Kind == vmkind.Bare {
			t.Errorf("the engine still holds the bare VM %s", v.Key)
		}
	}
}
