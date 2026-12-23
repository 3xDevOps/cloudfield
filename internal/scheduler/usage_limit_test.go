package scheduler

import (
	"cmp"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

func (e *loginShareEnv) limitTo60(t *testing.T, login domain.Account) {
	t.Helper()
	if err := e.db.SetAgentLoginUsageLimit(t.Context(), login.Member, "claude", cmp.Or(login.Login, domain.DefaultLogin), 60); err != nil {
		t.Fatal(err)
	}
}

// weekUsage reports every login's five-hour window spent and its seven-day
// one, which resets later, at 70%.
type weekUsage struct{ hours, week time.Time }

func (u weekUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u weekUsage) ReadLogin(context.Context, domain.Account, bool) ([]quota.Provider, error) {
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: 100, ResetsAt: &u.hours}, {ID: "seven_day", UsedPercent: 70, ResetsAt: &u.week},
	}}}, nil
}

// Ada's session on her default login crosses that login's usage limit and
// stays: only Claude Code's own usage-limit message moves it. Her second
// login, at its limit too, is then no login to move to.
func TestARunningSessionMovesOnlyOnTheAgentsReport(t *testing.T) {
	t.Parallel()
	e, rt, _, usage, second := newLoginMoveEnv(t, enhancedClaude)
	def := domain.AccountOf(e.member.ID)
	e.limitTo60(t, def)
	e.limitTo60(t, second)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	usage.set(def, 70)
	usage.set(second, 70)
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn's end", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	if row, rowErr := e.db.GetRun(t.Context(), run.ID); rowErr != nil || row.Account() != def || len(rt.all()) != 1 {
		t.Fatalf("run = %+v, %v after %d agents; want it still on the default login", row, rowErr, len(rt.all()))
	}
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	got := e.waitSpent(t, run.ID)
	if want := "Usage limit reached on Ada's account; no fallback has usage left"; got.Reason != want || got.Account() != def || len(rt.all()) != 1 {
		t.Fatalf("run on %s with %q after %d agents; want it left on the default login with %q", got.Account(), got.Reason, len(rt.all()), want)
	}
}

// The logins a session tried are usable again once every window that keeps
// them passed over has reset, one at the owner's usage limit included.
func TestTheTriedLoginsAreUsableAgainBelowTheirUsageLimit(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	def := domain.AccountOf(e.member.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
	waitFor(t, "the session on the second login", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && row.Account() == second
	})
	usage := weekUsage{hours: time.Now().Add(time.Hour), week: time.Now().Add(72 * time.Hour)}
	usable := func() string {
		_, at, _ := strings.Cut(e.sched.triedLogins(t.Context(), &UsageFallback{Usage: usage}, run, accountMove{}), "the first is usable again at ")
		return at
	}
	if got, want := usable(), usage.hours.UTC().Format(time.RFC3339); got != want {
		t.Fatalf("with no usage limit, usable again at %q; want the five-hour reset %s", got, want)
	}
	e.limitTo60(t, def)
	e.limitTo60(t, second)
	if got, want := usable(), usage.week.UTC().Format(time.RFC3339); got != want {
		t.Fatalf("with both limited to 60%%, usable again at %q; want the weekly reset %s", got, want)
	}
}

// A login's own usage limit does not back a teammate's session's claim that
// the vendor stopped it: at 70% the plan has usage left.
func TestAUsageLimitDoesNotConfirmATeammatesSignal(t *testing.T) {
	t.Parallel()
	e, _, _, usage, _ := newLoginMoveEnv(t, enhancedClaude)
	work := e.addLogin(t, e.owner.ID, "lgn-work000000", "work", workLogin)
	e.limitTo60(t, work)
	usage.set(work, 70)
	run := &domain.Run{MemberID: e.member.ID, Harness: "claude"}
	if got := e.sched.checkTeammateSignal(t.Context(), &UsageFallback{Usage: usage}, run, work); got == "" {
		t.Fatal("a teammate's signal at 70% of a login limited to 60% was believed; want it refused")
	}
}
