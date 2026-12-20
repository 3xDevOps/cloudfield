package scheduler

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A move to another login is the one place a container is made again for a
// session that already runs, and it is made from the session's stored
// limits. run.handoff gives a session above the server's limits only to a
// super admin, who keeps them here.
func TestAHandedOffSessionsReplacementContainerKeepsItsLimits(t *testing.T) {
	t.Parallel()
	e, _, _, usage, second := newLoginMoveEnv(t, func(cfg *Config) {
		enhancedClaude(cfg)
		cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = 2, 4<<30, 1024
	})
	ctx := t.Context()
	zoe := &domain.Member{DisplayName: "Zoe", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleSuperAdmin}
	if err := e.db.CreateMember(ctx, zoe); err != nil {
		t.Fatal(err)
	}
	above := domain.RunLimits{CPUs: 16, MemoryBytes: 32 << 30, Pids: 8192}
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{Limits: above})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	first := e.rt.byName(string(run.ID)).id
	usage.set(domain.AccountOf(e.member.ID), 100)
	if _, err = e.db.ShareAccount(ctx, e.member.ID, zoe.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, run.ID, zoe.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if row, rowErr := e.db.GetRun(context.WithoutCancel(ctx), run.ID); rowErr == nil {
			t.Logf("session: status %s, reason %q, account %+v", row.Status, row.Reason, row.Account())
		}
	})
	_, _ = e.sched.Inject(ctx, run.ID, zoe.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	waitFor(t, "the session on the second login", func() bool {
		row, rowErr := e.db.GetRun(ctx, run.ID)
		return rowErr == nil && row.Account() == second
	})
	var c *fakeContainer
	waitFor(t, "the replacement container", func() bool {
		c = e.rt.byName(string(run.ID))
		return c != nil && c.id != first
	})
	if got := (domain.RunLimits{CPUs: c.spec.CPULimit, MemoryBytes: c.spec.MemoryLimitBytes, Pids: c.spec.PidsLimit}); got != above {
		t.Fatalf("the replacement container of a session handed to a super admin has %+v; want the session's %+v", got, above)
	}
}
