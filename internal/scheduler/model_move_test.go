package scheduler

import (
	"context"
	"testing"
	"time"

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

func TestClaudeRunOutScope(t *testing.T) {
	e, _, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	first := domain.AccountOf(e.member.ID)
	run := &domain.Run{MemberID: first.Member, Harness: "claude"}
	asked := fallback.ModelLaunch{Model: "opus", Payer: func() (string, error) { return "", nil }}
	usage := modelMoveUsage{first: {}, second: {{ID: "seven_day", UsedPercent: 32}}}
	f := &UsageFallback{Usage: usage}
	t.Cleanup(func() { fallback.ForgetRunOuts(first.Member, "claude") })

	// An ok response with credit amounts alone says nothing about the plan.
	e.sched.noteRunOut(t.Context(), f, run, first, &fallback.ModelLaunch{})
	got, err := fallback.Measure(t.Context(), e.db, usage, first.Member, first, "claude", domain.AccountFallback{})
	if err != nil || got[first] != 100 || got[second] != 32 {
		t.Fatalf("after a windowless reading: %v, %v", got, err)
	}
	fallback.ForgetRunOuts(first.Member, "claude")
	run.AccountLoginPerUse = true
	e.sched.noteRunOut(t.Context(), f, run, first, &asked)
	if len(fallback.ModelRefusals(first)) != 0 {
		t.Fatal("a Console credit limit refused Opus")
	}
	run.AccountLoginPerUse = false
	for _, id := range []string{"five_hour", "seven_day"} {
		fallback.ForgetRunOuts(first.Member, "claude")
		usage[first] = []quota.Window{{ID: id, UsedPercent: 100}, {Model: "Opus", UsedPercent: 40}}
		e.sched.noteRunOut(t.Context(), f, run, first, &asked)
		usage[first][0].UsedPercent = 0
		got, err = asked.Measure(t.Context(), e.db, usage, first.Member, first, "claude", domain.AccountFallback{})
		if err != nil || got[first] != 40 || len(fallback.ModelRefusals(first)) != 0 {
			t.Fatalf("after %s reset: %v, %v", id, got, err)
		}
	}
}

func TestClaudeCreditRunOutDoesNotWaitForWeeklyReset(t *testing.T) {
	e, _, _, _, _ := newLoginMoveEnv(t, enhancedClaude)
	owner := e.member.ID
	first := domain.AccountOf(owner)
	t.Cleanup(func() { fallback.ForgetRunOuts(owner, "claude") })
	if err := e.db.SetAgentLoginUsageCredits(t.Context(), owner, "claude", domain.DefaultLogin, true); err != nil {
		t.Fatal(err)
	}
	reset := time.Now().Add(4 * 24 * time.Hour)
	usage := modelMoveUsage{first: {{Model: "Fable", UsedPercent: 100, ResetsAt: &reset}}}
	asked := fallback.ModelLaunch{Model: "fable", Payer: func() (string, error) { return "", nil }}
	run := &domain.Run{MemberID: owner, Harness: "claude"}
	e.sched.noteCreditsSpent(t.Context(), run, first)
	e.sched.noteRunOut(t.Context(), &UsageFallback{Usage: usage}, run, first, &asked)
	if len(fallback.ModelRefusals(first)) != 0 {
		t.Fatal("a credit top-up would have to wait until the weekly reset")
	}
	if got, err := asked.Measure(t.Context(), e.db, usage, owner, first, "claude", domain.AccountFallback{}); err != nil || got[first] != fallback.OnCredits || fallback.ReadCredits(usage, first, "claude", true).RefusedUntil.IsZero() {
		t.Fatalf("the existing credit hold should still apply: %v, %v", got, err)
	}
}

func TestClaudeSoleAPIKeyAfterTopUp(t *testing.T) {
	e := newLoginShareEnv(t)
	first := domain.AccountOf(e.member.ID)
	t.Cleanup(func() { fallback.ForgetRunOuts(first.Member, "claude") })
	run := &domain.Run{MemberID: first.Member, Harness: "claude", Model: "opus"}
	usage := modelMoveUsage{}
	asked := fallback.ModelLaunch{Model: run.Model, Payer: func() (string, error) { return "", nil }, UsageUnknown: e.sched.LoginUsageUnknown}
	e.sched.noteRunOut(t.Context(), &UsageFallback{Usage: usage}, run, first, &asked)
	if len(fallback.ModelRefusals(first)) != 0 {
		t.Fatal("API-key default got a subscription hold")
	}
	policy := domain.AccountFallback{Order: []domain.MemberID{first.Member}}
	got, err := asked.MeasureStart(t.Context(), e.db, usage, first.Member, first, "claude", policy, true)
	if err != nil {
		t.Fatal(err)
	}
	chosen, excluded, refusal := asked.Select(t.Context(), e.db, got, first.Member, first, "claude", []domain.WorkspaceID{e.ws.ID}, policy, nil)
	if chosen != first || excluded != nil || refusal != nil {
		t.Fatalf("sole API key: %v, %v, %v", chosen, excluded, refusal)
	}
}
