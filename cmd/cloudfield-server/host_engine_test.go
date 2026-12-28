package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

func TestAPushedEgressListReachesTheHostsProxy(t *testing.T) {
	pushed := egress.NewPushed()
	pushed.LinkUp()
	e := pushedEgress{pushed}
	version, err := e.Set(&hostpb.EgressRequest{RunId: "run-a", Generation: 2, Version: 5, WorkspaceId: "ws-a", Hosts: []string{"example.com"}})
	if err != nil || version != 5 {
		t.Fatalf("set = %d, %v", version, err)
	}
	run, err := pushed.GetRun(t.Context(), "run-a")
	if err != nil || run.WorkspaceID != "ws-a" || run.Permission == domain.PermissionIsolated {
		t.Fatalf("run = %+v, %v", run, err)
	}
	ws, err := pushed.GetWorkspace(t.Context(), "ws-a")
	if err != nil || !ws.Environment.Egress.On || !slices.Equal(ws.Environment.Egress.Hosts, []string{"example.com"}) {
		t.Fatalf("workspace = %+v, %v", ws, err)
	}
	if _, err = e.Set(&hostpb.EgressRequest{RunId: "run-b", Generation: 1, Version: 1, WorkspaceId: "ws-b", Isolated: true}); err != nil {
		t.Fatal(err)
	}
	if run, err = pushed.GetRun(t.Context(), "run-b"); err != nil || run.Permission != domain.PermissionIsolated {
		t.Fatalf("isolated run = %+v, %v", run, err)
	}
	e.Remove("run-a")
	if _, err = pushed.GetRun(t.Context(), "run-a"); err == nil {
		t.Error("a removed session's list still answers")
	}
}

type fakeGuard struct {
	up, down int
	upErr    error
}

func (g *fakeGuard) Up() error           { g.up++; return g.upErr }
func (g *fakeGuard) Answered() error     { return nil }
func (g *fakeGuard) Down()               { g.down++ }
func (g *fakeGuard) Unconfirmed() string { return "" }
func (g *fakeGuard) Link() uint64        { return 1 }

type fakeBlocker struct {
	mu         sync.Mutex
	blocked    bool
	unblockErr error
}

func (b *fakeBlocker) BlockNewConnections(_ context.Context, block bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !block && b.unblockErr != nil {
		return b.unblockErr
	}
	b.blocked = block
	return nil
}

func (b *fakeBlocker) is() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.blocked
}

func TestADownLinkBlocksNewVMConnectionsOnlyAfterItsGrace(t *testing.T) {
	blocker := &fakeBlocker{blocked: true}
	g := &linkGuard{Guard: &fakeGuard{}, pushed: egress.NewPushed(), blocker: blocker, after: 50 * time.Millisecond, down: true}
	if err := g.Up(); err != nil || blocker.is() {
		t.Fatalf("up = %v; blocked %v", err, blocker.is())
	}
	g.Down()
	if blocker.is() {
		t.Fatal("blocked at once; the grace is the egress proxy's recheck interval")
	}
	time.Sleep(200 * time.Millisecond)
	if !blocker.is() {
		t.Fatal("still open after the grace")
	}
	if err := g.Up(); err != nil || blocker.is() {
		t.Fatalf("up again = %v; blocked %v", err, blocker.is())
	}
	// A link back within the grace never blocks.
	g.Down()
	if err := g.Up(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if blocker.is() {
		t.Error("a link back within the grace was blocked")
	}
}

func TestALinkThatCannotUnblockTheVMsNeverReachesTheFreeze(t *testing.T) {
	guard := &fakeGuard{}
	blocker := &fakeBlocker{blocked: true, unblockErr: errors.New("no space left on device")}
	g := &linkGuard{Guard: guard, pushed: egress.NewPushed(), blocker: blocker, after: time.Hour, down: true}
	if err := g.Up(); err == nil || guard.up != 0 || !blocker.is() {
		t.Errorf("up = %v; freeze told %d times; blocked %v", err, guard.up, blocker.is())
	}
	// A freeze that refuses the link leaves the VMs blocked.
	blocker.unblockErr, guard.upErr = nil, errors.New("the watchdog timer did not restart")
	if err := g.Up(); err == nil || !blocker.is() {
		t.Errorf("up = %v; blocked %v", err, blocker.is())
	}
}

func TestAHostKeepsRoomToSaveItsVMsMemory(t *testing.T) {
	_, measure, memory, err := hostMachine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := measure()
	if memory == 0 || len(m.Filesystems) == 0 || m.Filesystems[0].SaveBandBytes == 0 {
		t.Fatalf("memory %d, machine %+v; want a save band sized by the host's RAM", memory, m)
	}
}
