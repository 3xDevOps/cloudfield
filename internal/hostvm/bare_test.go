package hostvm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/baretest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// slowCreate is the stand-in engine whose first CreateBare waits until
// made closes.
type slowCreate struct {
	*baretest.Engine
	first        atomic.Bool
	making, made chan struct{}
}

func (e *slowCreate) CreateBare(ctx context.Context, key string, s vm.BareSpec) error {
	if e.first.CompareAndSwap(false, true) {
		close(e.making)
		<-e.made
	}
	return e.Engine.CreateBare(ctx, key, s)
}

// A bare VM takes its room from the admission the sessions' starts use,
// for as long as it is being made: a second one, or a session's start,
// that the machine has no room for beside it is refused, and so is a bare
// VM beside a session's held start or on a full disk. The room is given
// back when the create ends, made or not.
func TestABareVMTakesItsRoomFromTheSessionsAdmission(t *testing.T) {
	const gib = 1 << 30
	machine := scheduler.MachineStatus{
		MemoryAvailableBytes: 4*gib + gib + gib/2, MemoryFloorBytes: 4 * gib, StartMemoryBytes: gib, StartDiskBytes: gib,
		Filesystems: []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", FreeBytes: 60 * gib, ReserveBytes: 10 * gib}},
	}
	var mu sync.Mutex
	a := newAdmission(func() scheduler.MachineStatus {
		mu.Lock()
		defer mu.Unlock()
		return machine
	}, time.Now)
	engine := &slowCreate{Engine: baretest.NewEngine(), making: make(chan struct{}), made: make(chan struct{})}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	svc, err := hostbare.New(t.Context(), hostbare.Config{
		Engine: engine, Dial: engine.Dial, Journal: filepath.Join(t.TempDir(), "bare.json"), Now: time.Now,
		Pin:   hostbare.Pin{Worker: "host1", Controller: "srv1", Team: workerv1.TeamLocal, PlacementKey: key.Public().(ed25519.PublicKey)},
		Epoch: func(context.Context) int64 { return 2 },
		Room:  func(memoryBytes int64) (func(), error) { return a.reserve(uint64(memoryBytes)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string) error {
		req, reqErr := baretest.Request(key, id, "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", gib)
		if reqErr != nil {
			return reqErr
		}
		_, createErr := svc.Create(context.Background(), req)
		return createErr
	}
	refused := func(what string, got error) {
		t.Helper()
		if status.Code(got) != codes.ResourceExhausted {
			t.Fatalf("%s = %v, want ResourceExhausted", what, got)
		}
	}

	first := make(chan error, 1)
	go func() { first <- create("a") }()
	<-engine.making
	refused("a second bare VM while the first is made", create("b"))
	if _, _, err = a.admit("run-a"); err == nil || !strings.Contains(err.Error(), "VMs that are no session's need 1073741824") {
		t.Fatalf("a session's admit while a bare VM is made = %v", err)
	}
	close(engine.made)
	if err = <-first; err != nil {
		t.Fatal(err)
	}
	if err = create("b"); err != nil {
		t.Fatalf("a bare VM after the first was made = %v", err)
	}

	engine.FailStart = errors.New("no boot")
	if err = create("c"); status.Code(err) != codes.Unavailable {
		t.Fatalf("a create whose boot fails = %v, want Unavailable", err)
	}
	engine.FailStart = nil
	if _, _, err = a.admit("run-a"); err != nil {
		t.Fatalf("a session's admit after a bare create failed = %v", err)
	}
	refused("a bare VM beside a session's held start", create("d"))
	a.release("run-a")

	mu.Lock()
	machine.Filesystems[0].FreeBytes = 11*gib - 1
	mu.Unlock()
	refused("a bare VM on a full disk", create("d"))
	mu.Lock()
	machine.Filesystems[0].FreeBytes = 60 * gib
	mu.Unlock()
	if err = create("d"); err != nil {
		t.Fatalf("a bare VM once there is room = %v", err)
	}
}
