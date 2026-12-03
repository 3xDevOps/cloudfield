package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

var (
	serverLimits = domain.RunLimits{CPUs: 2, MemoryBytes: 4 << 30, Pids: 1024}
	aboveLimits  = domain.RunLimits{CPUs: 16, MemoryBytes: 32 << 30, Pids: 8192}
)

func withServerLimits(cfg *Config) {
	cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = serverLimits.CPUs, serverLimits.MemoryBytes, serverLimits.Pids
}

func (e *testEnv) addCollaborator(t *testing.T, name string) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: name, PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *testEnv) containerLimits(t *testing.T, run domain.RunID) domain.RunLimits {
	t.Helper()
	c := e.rt.byName(string(run))
	if c == nil {
		t.Fatalf("no container for session %s", run)
	}
	return domain.RunLimits{CPUs: c.spec.CPULimit, MemoryBytes: c.spec.MemoryLimitBytes, Pids: c.spec.PidsLimit}
}

func TestARelaunchByAnotherMemberIsHeldToTheServersLimits(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = time.Hour
		withServerLimits(cfg)
	})
	ctx := t.Context()
	bob := e.addCollaborator(t, "Bob")
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "trial", "fake", domain.LaunchTUI, domain.LaunchOptions{Limits: aboveLimits})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)

	reopened, err := e.sched.Relaunch(ctx, run.ID, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.containerLimits(t, run.ID); got != serverLimits || reopened.Limits != serverLimits {
		t.Fatalf("relaunched by a member who is not a super admin, the container has %+v and the session stores %+v; want the server's %+v", got, reopened.Limits, serverLimits)
	}
}

func TestAHandedOffSessionIsHeldToTheServersLimits(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withServerLimits)
	ctx := t.Context()
	bob := e.addCollaborator(t, "Bob")
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "trial", "fake", domain.LaunchTUI, domain.LaunchOptions{Limits: aboveLimits})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.containerLimits(t, run.ID); got != serverLimits || row.Limits != serverLimits {
		t.Fatalf("owned by %s, who is not a super admin, the container has %+v and the session stores %+v; want the server's %+v", row.MemberID, got, row.Limits, serverLimits)
	}
}

// The one place a container is made again for a session that already
// runs: a move to another login when usage runs out.
func TestAHandedOffSessionsReplacementContainerIsHeldToTheServersLimits(t *testing.T) {
	t.Parallel()
	e, _, _, usage, second := newLoginMoveEnv(t, func(cfg *Config) {
		enhancedClaude(cfg)
		withServerLimits(cfg)
	})
	ctx := t.Context()
	bob := e.addCollaborator(t, "Bob")
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{Limits: aboveLimits})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	first := e.rt.byName(string(run.ID)).id
	usage.set(domain.AccountOf(e.member.ID), 100)
	if _, err = e.db.ShareAccount(ctx, e.member.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if row, rowErr := e.db.GetRun(context.WithoutCancel(ctx), run.ID); rowErr == nil {
			t.Logf("session: status %s, reason %q, account %+v", row.Status, row.Reason, row.Account())
		}
	})
	_, _ = e.sched.Inject(ctx, run.ID, bob.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	waitFor(t, "the session on the second login", func() bool {
		row, rowErr := e.db.GetRun(ctx, run.ID)
		return rowErr == nil && row.Account() == second
	})
	waitFor(t, "the replacement container", func() bool {
		c := e.rt.byName(string(run.ID))
		return c != nil && c.id != first
	})
	if got := e.containerLimits(t, run.ID); got != serverLimits {
		t.Fatalf("the replacement container of a session owned by a member who is not a super admin has %+v; want the server's %+v", got, serverLimits)
	}
}
