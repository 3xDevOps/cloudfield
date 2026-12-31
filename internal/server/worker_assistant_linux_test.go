package server

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

func TestAssistantAttemptOnSelectedLink(t *testing.T) {
	ctx := t.Context()
	e, _ := configuredEvidenceSite(t, func(cfg *WorkerSessions) {
		cfg.HoldPath, cfg.FinalizePath = "/test/hold", "/test/finalize"
		cfg.SandboxImage = "standard"
	})
	s := e.s
	worker := linkBedFor(t, e).link(t, "w1")
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	var routed string
	s.hosts().(workerHosts).OnSignIns(func(name string, host domain.HostID, generation int64) runtime.ID {
		if kind, _ := vmkind.WorkerSandbox(name); kind != vmkind.Assistant || host != "w1" || generation != 1 {
			t.Fatalf("unexpected route for %q on %q at generation %d", name, host, generation)
		}
		routed = name
		return vm.AssistantID(name)
	}, func(name string) {
		if name == routed {
			routed = ""
		}
	})
	launch := func() (runtime.ID, error) {
		hs := &hostpb.HostSpec{Image: "standard", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30}
		return s.launchWorkerAssistant(ctx, member.ID, hs, &home.Config{UID: 1000, GID: 1000}, nil)
	}
	id, err := launch()
	if err != nil || routed == "" {
		t.Fatalf("launch = %q, %v", id, err)
	}
	r, err := s.made(routed, 1)
	if err != nil || r.Request.Kind != string(vmkind.Assistant) || !r.Held || r.HoldID == "" {
		t.Fatalf("Assistant placement = %+v, %v", r, err)
	}
	runs, err := s.hosts().Runs(ctx)
	if err != nil || len(runs) != 1 || runs[0].Run != routed || runs[0].Host != "w1" || runs[0].Generation != 1 {
		t.Fatalf("Assistant recovery routes = %+v, %v", runs, err)
	}
	if _, err = s.placer.FirstBoot(ctx, routed, 1); !errors.Is(err, errWorkerEnvironment) {
		t.Fatalf("boot without current launch = %v", err)
	}
	if _, err = launch(); err == nil {
		t.Fatal("started two Assistants for one home")
	}
	if err = s.RemoveWorkerAssistant(ctx, member.ID, "another"); !errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("another VM's removal = %v", err)
	}
	if err = s.RemoveWorkerAssistant(ctx, member.ID, id); err != nil || routed != "" {
		t.Fatalf("removal = %v", err)
	}
	if calls, stages := worker.took(); calls != "create boot destroy" || len(stages) != 0 {
		t.Fatalf("calls = %q, stages = %d", calls, len(stages))
	}
	// The permission can disappear between the create and its first boot.
	before := s.build.Worker
	s.build.Worker = func(ctx context.Context, workerID string) (WorkerEvidence, error) {
		if calls, _ := worker.took(); calls == "create boot destroy create" {
			if _, roleErr := s.db.SetMemberRole(ctx, member.ID, domain.RoleViewer, ""); roleErr != nil {
				t.Fatal(roleErr)
			}
		}
		return before(ctx, workerID)
	}
	if _, err = launch(); err == nil {
		t.Fatal("a viewer started the Assistant")
	}
	if calls, _ := worker.took(); calls != "create boot destroy create destroy" || routed != "" {
		t.Fatalf("calls after revocation = %q, route = %q", calls, routed)
	}
}
