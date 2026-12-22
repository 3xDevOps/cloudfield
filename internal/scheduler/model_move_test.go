package scheduler

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

type modelMoveUsage map[domain.Account][]quota.Window

func (u modelMoveUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u modelMoveUsage) ReadLogin(_ context.Context, login domain.Account, _ bool) ([]quota.Provider, error) {
	if windows, ok := u[login]; ok {
		return []quota.Provider{{Provider: "claude", Status: "ok", Windows: windows}}, nil
	}
	return nil, nil
}

func TestClaudeFirstTurnLimitMovesAndRemembersOnlyTheModel(t *testing.T) {
	e, _, notes, _, second := newLoginMoveEnv(t, enhancedClaude)
	owner := e.member.ID
	first := domain.AccountOf(owner)
	t.Cleanup(func() { fallback.ForgetRunOuts(owner, "claude") })
	e.addLogin(t, owner, "lgn-console000", "console", "")
	full := e.addLogin(t, owner, "lgn-full000000", "full", workLogin)
	left := e.addLogin(t, owner, "lgn-left000000", "left", workLogin)
	usage := modelMoveUsage{
		second: {{ID: "five_hour", UsedPercent: 5}, {Model: "Opus", UsedPercent: 95}},
		full:   {{ID: "five_hour", UsedPercent: 100}, {Model: "Opus", UsedPercent: 5}},
		left:   {{ID: "five_hour", UsedPercent: 50}, {Model: "Sonnet", UsedPercent: 100}},
	}
	e.sched.UseUsageFallback(UsageFallback{Usage: usage, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, owner, owner, acpmock.PromptUsageLimit, "claude", domain.LaunchACP, domain.LaunchOptions{Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first subscription with Opus left", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Account() == left && row.Model == "opus" && len(notes.all()) == 1
	})
	for _, model := range []string{"opus", "sonnet"} {
		asked := fallback.ModelLaunch{Model: model, Payer: func() (string, error) { return "", nil }}
		measured, err := asked.Measure(t.Context(), e.db, usage, owner, first, "claude", domain.AccountFallback{})
		if err != nil {
			t.Fatal(err)
		}
		got, excluded, refusal := asked.Select(t.Context(), e.db, measured, owner, first, "claude", []domain.WorkspaceID{e.ws.ID}, domain.AccountFallback{}, nil)
		want := first
		if model == "opus" {
			want = left
		}
		if got != want || excluded != nil || refusal != nil {
			t.Fatalf("%s chose %s, excluded %v, refused %v; want %s", model, got, excluded, refusal, want)
		}
	}
}

func TestClaudeModelRestrictionStillSkipsSameAccount(t *testing.T) {
	e, _, _, _, _ := newLoginMoveEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	from := domain.AccountOf(e.member.ID)
	t.Cleanup(func() { fallback.ForgetRunOuts(from.Member, "claude") })
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, from.Member, from.Member, "fix it", "claude", domain.LaunchTUI, domain.LaunchOptions{Model: "fable"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.report(t, run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"})
	limit, ok := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"Fable 5 requires usage credits"}`))
	if !ok {
		t.Fatal("the StopFailure hook was not mapped")
	}
	e.report(t, run.ID, limit)
	if got := e.waitSpent(t, run.ID); got.Account() != from || fallback.ModelRefusals(from)["fable"].Until.IsZero() {
		t.Fatalf("run on %s, refusals %v; want the first login held for Fable", got.Account(), fallback.ModelRefusals(from))
	}
}
