//go:build linux

package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func serverWithJoinedSession(t *testing.T) (*Server, Config, *domain.Member, *domain.Host, domain.RunID, domain.RunID) {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.OpenDurable(StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := Config{DataDir: dir, Runtime: lifecycleRuntime{}, StandardImage: "busybox:1.36", Operator: &operator.Policy{},
		SessionRuntime: SessionRuntimeVM, DurableCommits: true, CarryGitWork: true}
	if cfg.Workers, err = (&Server{db: db}).openJoined(cfg); err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err = s.db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "proj", BaseBranch: "main", OwnerID: ada.ID}
	if err = s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if _, err = s.git.InitWorkspaceRepo(ctx, ws.ID); err != nil {
		t.Fatal(err)
	}
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	host := &domain.Host{Name: "studio", PublicKey: string(ssh.MarshalAuthorizedKey(key))}
	if err = errors.Join(s.db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 1, ""), s.db.JoinHost(ctx, "hash", host, time.Now())); err != nil {
		t.Fatal(err)
	}
	session := func(machine domain.HostID, status domain.RunStatus) domain.RunID {
		t.Helper()
		run := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: status,
			Branch: "work-" + string(status), BaseBranch: "main", BaseCommit: strings.Repeat("c", 40), ChosenMachine: machine}
		if createErr := s.db.CreateRun(ctx, run); createErr != nil {
			t.Fatal(createErr)
		}
		return run.ID
	}
	there, here := session(host.ID, domain.RunRunning), session("", domain.RunCompleted)
	return s, cfg, ada, host, there, here
}

func TestRemovingAHostWithoutWorkerSupport(t *testing.T) {
	s, cfg, ada, host, run, _ := serverWithJoinedSession(t)
	ctx, now := t.Context(), time.Now()
	if err := s.db.AssignRunToWorkers(ctx, run, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ReserveWorkerGeneration(ctx, run, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := s.db.PlaceRunOnWorker(ctx, run, 1, string(host.ID), now); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Workers, cfg.CarryGitWork = nil, false
	disabled, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disabled.Close() })
	params := protocol.HostRemoveParams{HostID: string(host.ID), Force: true, PoweredOff: true}
	if _, perr := disabled.ssh.Local(ada.ID).Call(ctx, protocol.MethodHostRemove, mustJSON(t, params)); perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "still has sessions") {
		t.Fatalf("removing a machine with a placed session while worker support was disabled: %v", perr)
	}
	if h, err := disabled.db.GetHost(ctx, host.ID); err != nil || h.RemovedAt != nil {
		t.Fatalf("after refusal: %+v, %v", h, err)
	}
}

// A person removes a joined machine and starts its session again, by the
// calls a client makes to a server that New built. Before the removal, and
// for a session that never was on a machine, the start is refused.
func TestASessionOfARemovedMachineStartsHereByItsCall(t *testing.T) {
	ctx := t.Context()
	s, _, ada, host, there, here := serverWithJoinedSession(t)
	call := func(method string, params any) (json.RawMessage, *protocol.Error) {
		return s.ssh.Local(ada.ID).Call(ctx, method, mustJSON(t, params))
	}
	refused := func(run domain.RunID, want string) {
		t.Helper()
		if _, perr := call(protocol.MethodRunStartElsewhere, protocol.RunStartElsewhereParams{RunID: string(run)}); perr == nil || !strings.Contains(perr.Message, want) {
			t.Fatalf("the start was answered %v; want %q", perr, want)
		}
	}
	refused(here, "is on the main machine already")
	refused(there, "machine studio was not removed")
	if row, readErr := s.db.GetRun(ctx, there); readErr != nil || row.ChosenMachine != host.ID || row.Status != domain.RunRunning {
		t.Fatalf("the refusal left %+v, %v", row, readErr)
	}

	if _, perr := call(protocol.MethodHostRemove, protocol.HostRemoveParams{HostID: string(host.ID)}); perr != nil {
		t.Fatal(perr)
	}
	raw, perr := call(protocol.MethodRunStartElsewhere, protocol.RunStartElsewhereParams{RunID: string(there)})
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil || got.Run.ID != string(there) || got.Run.Machine != nil {
		t.Fatalf("the start was answered %+v, %v; want the session with no machine", got.Run, err)
	}
	row, err := s.db.GetRun(context.WithoutCancel(ctx), there)
	if err != nil || row.ChosenMachine != "" || row.Status.Terminal() {
		t.Fatalf("the session is %+v, %v; want it open here", row, err)
	}
	if move, moveErr := s.db.RunTransfer(ctx, there); moveErr != nil || move.Machine != host.ID || move.Stage == store.TransferLeaving {
		t.Fatalf("its move is %+v, %v; want it recorded and past its machine", move, moveErr)
	}
}
