package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
)

func TestWorkerEmptyStateDiskRequiresSelectedEnvironment(t *testing.T) {
	h := workerHosts{s: &workerSessions{state: workerpoint.Mapping{Dir: "var/lib/state", Target: "/var/lib/state"}}}
	if h.EmptyStateDisk() {
		t.Fatal("accepted an empty state disk with no selected environment")
	}
	h.s.launchEnvironment = func(context.Context, workerplacement.Reservation, string, string) (WorkerEnvironment, error) {
		return WorkerEnvironment{}, errors.New("unexpected launch")
	}
	if !h.EmptyStateDisk() {
		t.Fatal("rejected the configured recovery disk")
	}
	h.s.joined = true
	if h.EmptyStateDisk() {
		t.Fatal("changed the joined machine's state layout")
	}
	h.s.joined = false
	for _, state := range []workerpoint.Mapping{
		{Dir: ".codex/vm-sqlite", Target: "/var/lib/state"},
		{Dir: "var/lib/state", Target: "/home/agent/.codex/vm-sqlite"},
	} {
		h.s.state = state
		if h.EmptyStateDisk() {
			t.Fatal("accepted an agent-specific state directory as an empty recovery disk")
		}
	}
}

func TestWorkerEnvironmentOnSelectedLink(t *testing.T) {
	ctx := t.Context()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("root")))
	program := fmt.Sprintf("%x", sha256.Sum256([]byte("agent")))
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	var selected workerplacement.Reservation
	var opens, checks int
	denied := errors.New("launch unavailable")
	allowed := false
	e, _ := configuredEvidenceSite(t, func(cfg *WorkerSessions) {
		cfg.HoldPath, cfg.FinalizePath = "/test/hold", "/test/finalize"
		cfg.Environment = func(context.Context, string, string) (string, error) { return digest, nil }
		cfg.EnvironmentDefaults = func(context.Context, string, string, string) ([]string, string, error) { return nil, "", nil }
		cfg.LaunchEnvironment = func(_ context.Context, r workerplacement.Reservation, image, got string) (WorkerEnvironment, error) {
			if image != "cloudfield/standard:1" || got != digest || r.ImageDigest != digest || r.Worker != "w1" || !r.Held ||
				!r.Request.IssuedAt.IsZero() || r.Create.State != "" {
				t.Fatal("expected a held selection before finalization")
			}
			opens++
			selected = r
			return WorkerEnvironment{
				Member: string(member.ID), Generation: 7, ImageDigest: digest, ProgramDigest: program,
				ImageSize: 4, ProgramSize: 5, Image: io.NopCloser(strings.NewReader("root")), Program: io.NopCloser(strings.NewReader("agent")),
				Check: func(context.Context) error {
					checks++
					return nil
				},
			}, nil
		}
		cfg.CheckEnvironment = func(_ context.Context, r workerplacement.Reservation) error {
			if r.Request.CreateID != selected.Request.CreateID || r.Spec != selected.Spec || r.ImageDigest != digest || !allowed {
				return denied
			}
			return nil
		}
	})
	s := e.s
	worker := linkBedFor(t, e).link(t, "w1")
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := io.WriteString(w, "pack of "+base)
		return err
	}
	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	row := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI,
		Status: domain.RunQueued, Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, row); err != nil {
		t.Fatal(err)
	}
	id := string(row.ID)
	hosts := s.hosts().(workerHosts)
	checkout, err := hosts.Checkout(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
	spec := &hostpb.HostSpec{Image: "cloudfield/standard:1", ImageDigest: digest, CpuLimit: 1.5,
		MemoryLimitBytes: 2 << 30, StateDisk: true, Checkouts: []*hostpb.CheckoutStage{checkout}}
	req := &hostpb.CallRequest{OpId: "create-" + id, Op: "create", RunId: id, Generation: 1, Spec: spec}
	if _, err = hosts.Call(ctx, "", req); !errors.Is(err, denied) {
		t.Fatalf("dispatch without grant: %v", err)
	}
	calls, stages := worker.took()
	if calls != "" || checks < 3 || len(stages) != 2 || stages[0].Op != linkwire.OpFresh || stages[1].Op != linkwire.OpEnvironment ||
		stages[1].Create != selected.Request.CreateID || stages[1].Member != string(member.ID) || stages[1].Version != 7 {
		t.Fatalf("got calls %q, %d checks and %d stages", calls, checks, len(stages))
	}
	allowed = true
	if reply, callErr := hosts.Call(ctx, "", req); callErr != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("retry create: %v, %v", reply, callErr)
	}
	allowed = false
	if _, err = s.placer.FirstBoot(ctx, id, 1); !errors.Is(err, denied) {
		t.Fatalf("first boot without grant: %v", err)
	}
	allowed = true
	if reply, err := s.placer.FirstBoot(ctx, id, 1); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("retry boot: %v, %v", reply, err)
	}
	if calls, stages = worker.took(); calls != "create boot" || opens != 1 || len(stages) != 2 {
		t.Fatalf("got %q, %d opens, %d stages", calls, opens, len(stages))
	}
	if err := (WorkerSessions{}).environmentDispatch()(ctx, selected); !errors.Is(err, errWorkerEnvironment) {
		t.Fatalf("after disabling publication: %v", err)
	}
}
