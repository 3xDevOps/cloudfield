package server

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The server's coordination applies the carried mail rule of its carry
// service, and its waiting carry requests are shown once the scheduler
// recovered its sessions.
func TestServerWiresCarryIntoCoordinationAndRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Unix socket paths must not grow with the test name.
	root, err := os.MkdirTemp("", "cf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	s, err := New(ctx, Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err = s.db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "w", BaseBranch: "main", OwnerID: ada.ID}
	if err = s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	var runs [2]*domain.Run
	for i := range runs {
		runs[i] = &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err = s.db.CreateRun(ctx, runs[i]); err != nil {
			t.Fatal(err)
		}
	}
	confined, plain := runs[0], runs[1]
	if err = s.db.RecordCarrySandbox(ctx, store.CarrySandbox{RunID: confined.ID, Sandbox: "sb-1", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	var mail *coord.Service
	for _, n := range s.services {
		if svc, ok := n.svc.(*coord.Service); ok {
			mail = svc
		}
	}
	if mail == nil {
		t.Fatal("the server built no coordination service")
	}
	if _, err = mail.Provision(ctx, confined.ID, nil); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", filepath.Join(root, "coord", string(confined.ID), coordtransport.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	err = protocol.NewClient(conn).Call(protocol.MethodCoordSend, protocol.CoordSendParams{ToRunID: string(plain.ID), Body: "done", IdempotencyKey: "send-1"}, nil)
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeDenied ||
		rpcErr.Message != protocol.MethodCoordSend+": a carried session messages only carried sessions; ask the person with cloudfield-internal ask" {
		t.Fatalf("send from a confined session to an uncarried one: %v", err)
	}

	sessions := &carrytest.Sessions{Read: s.db.GetRun}
	s.carry.SetSessions(sessions)
	waiting := &store.CarryRequest{RunID: plain.ID, WorkspaceID: ws.ID, Kind: string(carry.RequestPublish), Ref: "refs/heads/fix", New: "a1", State: string(carry.RequestWaiting), CreatedAt: time.Now()}
	if err = s.db.CreateCarryRequest(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	shown := make(chan struct{})
	go func() {
		defer close(shown)
		s.showCarryRequests(ctx)
	}()
	select {
	case <-shown:
		t.Fatal("waiting requests were shown before the scheduler recovered its sessions")
	case <-time.After(100 * time.Millisecond):
	}
	go func() { _ = s.sched.Start(ctx) }()
	select {
	case <-shown:
	case <-time.After(30 * time.Second):
		t.Fatal("waiting requests were not taken up after recovery")
	}
	after, err := s.db.GetRun(ctx, plain.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.carry.Get(ctx, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, shownNow := sessions.Shown()[waiting.ID]
	if after.Status.Terminal() && got.State != carry.RequestWithdrawn || !after.Status.Terminal() && !shownNow {
		t.Fatalf("after recovery the session is %s and its request %s (shown %v)", after.Status, got.State, shownNow)
	}
}

// carryRuntime finds no container by creation key, as after a restart
// whose sessions' containers are gone.
type carryRuntime struct{ workspaceDeletionRuntime }

func (carryRuntime) FindByCreationKey(context.Context, string) (runtime.ID, error) {
	return "", runtime.ErrNotFound
}
