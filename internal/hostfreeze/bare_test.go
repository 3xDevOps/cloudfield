package hostfreeze

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/baretest"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// firstBoot is the stand-in engine on a machine that has run no VM yet:
// its Start waits until boot closes and then makes the slice, as systemd
// does with the first VM unit.
type firstBoot struct {
	*baretest.Engine
	started        sync.Once
	starting, boot chan struct{}
	makeSlice      func() error
}

func (e *firstBoot) Start(ctx context.Context, key string) error {
	e.started.Do(func() { close(e.starting) })
	select {
	case <-e.boot:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := e.makeSlice(); err != nil {
		return err
	}
	return e.Engine.Start(ctx, key)
}

// A bare VM is made only once the primary has thawed the machine's VMs on
// the link that is up, and a create refused before that spends nothing.
// A freeze that starts while the machine's first VM boots waits for the
// boot and then freezes the slice the boot made.
func TestABareVMBootsOnlyAfterTheThawAndAFreezeWaitsForItsBoot(t *testing.T) {
	f, _, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	made := group + ".later"
	if err := os.Rename(group, made); err != nil {
		t.Fatal(err)
	}
	engine := &firstBoot{
		Engine: baretest.NewEngine(), starting: make(chan struct{}), boot: make(chan struct{}),
		makeSlice: func() error { return os.Rename(made, group) },
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	svc, err := hostbare.New(t.Context(), hostbare.Config{
		Engine: engine, Dial: engine.Dial, Journal: filepath.Join(t.TempDir(), "bare.json"), Now: time.Now,
		Pin:   hostbare.Pin{Worker: "host1", Controller: "srv1", Team: workerv1.TeamLocal, PlacementKey: key.Public().(ed25519.PublicKey)},
		Epoch: func(context.Context) int64 { return 2 },
		Guard: func(ctx context.Context) (context.Context, func(), error) {
			return f.OperationOn(ctx, f.Link(), "create", time.Minute)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := baretest.Request(key, "vm1", "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 1<<30)
	if err != nil {
		t.Fatal(err)
	}

	if err = f.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	early, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err = svc.Create(early, req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a create with no link = %v, want FailedPrecondition", err)
	}
	if err = f.Up(); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Create(early, req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a create on a link the primary has not thawed = %v, want FailedPrecondition", err)
	}
	if len(engine.Creates) != 0 {
		t.Fatalf("the refused creates reached the engine: %v", engine.Creates)
	}
	if _, err = f.Group(t.Context(), f.Link(), OpThaw); err != nil {
		t.Fatal(err)
	}

	created := make(chan error, 1)
	go func() {
		_, createErr := svc.Create(context.Background(), req)
		created <- createErr
	}()
	<-engine.starting
	frozen := make(chan error, 1)
	go func() { frozen <- f.Freeze(context.Background(), "stopped", true, 0) }()
	select {
	case err = <-frozen:
		t.Fatalf("the freeze ended (%v) while the machine's first VM was booting", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(engine.boot)
	if err = <-created; err != nil {
		t.Fatal(err)
	}
	if err = <-frozen; err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("the slice the boot made is not frozen: cgroup.freeze %q", got)
	}
}
