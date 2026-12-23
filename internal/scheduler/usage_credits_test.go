package scheduler

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
)

func (e *loginShareEnv) spendCredits(t *testing.T, login domain.Account) {
	t.Helper()
	if err := e.db.SetAgentLoginUsageCredits(t.Context(), login.Member, "claude", login.Login, true); err != nil {
		t.Fatal(err)
	}
}

func (e *loginShareEnv) measureLogin(t *testing.T, usage *loginUsage, login domain.Account) float64 {
	t.Helper()
	measured, err := fallback.Measure(t.Context(), e.db, usage, login.Member, login, "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	return measured[login]
}

func (e *loginShareEnv) checkCreditsRefused(t *testing.T, usage *loginUsage, login domain.Account) {
	t.Helper()
	first := domain.AccountOf(e.member.ID)
	start, err := e.sched.StartLogin(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "claude", domain.LaunchACP, domain.PermissionDefault)
	if err != nil || start != first.Login {
		t.Fatalf("starting login %q, %v; want default", start, err)
	}
	asked := fallback.ModelLaunch{UsageUnknown: e.sched.LoginUsageUnknown}
	measured, err := asked.Measure(t.Context(), e.db, usage, e.member.ID, first, "claude", domain.AccountFallback{})
	if err != nil {
		t.Fatal(err)
	}
	got, excluded, refusal := asked.Select(t.Context(), e.db, measured, e.member.ID, first, "claude", []domain.WorkspaceID{e.ws.ID}, domain.AccountFallback{}, nil)
	if got != first || excluded != nil || refusal != nil {
		t.Fatalf("next launch chose %s, excluded %v, refused %v; want the default login", got, excluded, refusal)
	}
	if fallback.ReadCredits(usage, login, "claude", true).RefusedUntil.IsZero() {
		t.Fatalf("login %s shows no credit refusal", login)
	}
}

// Ada's session moves to her second login on usage credits. Once they run
// out, the login list shows the refusal and her next launch passes it over.
func TestCreditsSpentInTheOwnersSessionAreNoted(t *testing.T) {
	t.Parallel()
	e, rt, _, usage, second := newLoginMoveEnv(t, enhancedClaude)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	writeHomeFiles(t, e.adaHome, claudeLogin)
	e.spendCredits(t, second)
	usage.set(domain.AccountOf(e.member.ID), 97)
	usage.set(second, 97)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	waitFor(t, "the session on the second login", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		sc, scErr := e.sched.readSidecar(run.ID)
		_, liveErr := e.sched.acp.live(t.Context(), run.ID)
		return rowErr == nil && scErr == nil && liveErr == nil && row.Account() == second && sc.AccountSwap == nil
	})
	if got := e.measureLogin(t, usage, second); got != fallback.OnCredits {
		t.Fatalf("second measured %v before it ran out; want it on credits", got)
	}
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	if got := e.waitSpent(t, run.ID); got.Account() != second || len(rt.all()) != 2 {
		t.Fatalf("run on %s with %q after %d agents; want it left on second", got.Account(), got.Reason, len(rt.all()))
	}
	e.checkCreditsRefused(t, usage, second)
}

// Ada's session cannot move while it shares a VM with a subsession. Her
// next launch still passes over the login shown as refused.
func TestCreditsSpentInASharedVMAreNoted(t *testing.T) {
	t.Parallel()
	e, rt, _, usage, second := newLoginMoveEnv(t, enhancedClaude)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	writeHomeFiles(t, e.adaHome, claudeLogin)
	e.spendCredits(t, second)
	usage.set(domain.AccountOf(e.member.ID), 97)
	usage.set(second, 97)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{AccountLogin: second.Login})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	hold := func(places int) {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		e.sched.runs[run.ID].helperHolds += places
	}
	hold(1)
	defer hold(-1)
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	if got := e.waitSpent(t, run.ID); !strings.Contains(got.Reason, "shares its VM with a subsession") || len(rt.all()) != 1 {
		t.Fatalf("run rests with %q after %d agents; want it kept beside its subsession", got.Reason, len(rt.all()))
	}
	e.checkCreditsRefused(t, usage, second)
}

// With usage credits off, a limit on a login whose usage reads leaves no
// mark: its windows say when it is usable again.
func TestALimitWithCreditsOffIsNotNoted(t *testing.T) {
	t.Parallel()
	e, _, _, usage, second := newLoginMoveEnv(t, enhancedClaude)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	usage.set(second, 97)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP,
		domain.LaunchOptions{AccountLogin: second.Login, Fallback: domain.AccountFallback{Disabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	e.waitSpent(t, run.ID)
	e.spendCredits(t, second)
	if got := e.measureLogin(t, usage, second); got != fallback.OnCredits {
		t.Fatalf("second measured %v once on credits; want no run-out noted", got)
	}
}

// Ada's session on Grace's work login, which spends usage credits, reports
// a limit from inside Ada's container: her session moves on, but the login
// is not marked, since the report can be forged.
func TestATeammatesLimitDoesNotSpendTheOwnersCredits(t *testing.T) {
	t.Parallel()
	e, _, _, usage, _ := newLoginMoveEnv(t, enhancedClaude)
	e.share(t)
	work := e.addLogin(t, e.owner.ID, "lgn-work000000", "work", workLogin)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.owner.ID, "claude") })
	e.spendCredits(t, work)
	usage.set(work, 97)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{AccountLogin: work.Login})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	waitFor(t, "the session off the work login", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && row.Account() == domain.AccountOf(e.owner.ID) && !row.Status.Terminal()
	})
	if got := e.measureLogin(t, usage, work); got != fallback.OnCredits {
		t.Fatalf("work measured %v after Ada's report; want it still on credits", got)
	}
}

// An Enhanced session's agent reports that it spends usage credits: its
// login shows them in use until the agent reports it is back on the plan.
func TestAnEnhancedSessionReportsUsageCreditsOnItsLogin(t *testing.T) {
	t.Parallel()
	e, _, _, usage, second := newLoginMoveEnv(t, enhancedClaude)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	usage.set(second, 100)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{AccountLogin: second.Login, Fallback: domain.AccountFallback{Disabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	report := func(info string) {
		t.Helper()
		if _, injectErr := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRateLimitPrefix + info}, false, nil); injectErr != nil {
			t.Fatal(injectErr)
		}
	}
	using := func(login domain.Account) bool {
		return !fallback.ReadCredits(usage, login, "claude", false).UsingAt.IsZero()
	}
	report(`{"status":"rejected","overageStatus":"allowed","isUsingOverage":true}`)
	waitFor(t, "credits in use on the second login", func() bool { return using(second) })
	if using(domain.AccountOf(e.member.ID)) {
		t.Fatal("the default login shows credits in use; want only the session's login")
	}
	waitFor(t, "the turn's end", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	report(`{"status":"allowed","isUsingOverage":false}`)
	waitFor(t, "credits no longer in use", func() bool { return !using(second) })
	waitFor(t, "the second turn's end", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })

	report(`{"status":"rejected","overageStatus":"allowed","isUsingOverage":true}`)
	waitFor(t, "credits in use again", func() bool { return using(second) })
	waitFor(t, "the third turn's end", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	e.waitSpent(t, run.ID)
	if using(second) {
		t.Fatal("credits still in use after the owner's session ran out; want none")
	}
	e.spendCredits(t, second)
	if got := e.measureLogin(t, usage, second); got != fallback.OnCredits {
		t.Fatalf("second measured %v once on credits; want no run-out noted while the switch was off", got)
	}
}
