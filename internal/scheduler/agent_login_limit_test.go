package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
)

type planUsage map[domain.Account][]quota.Window

func (u planUsage) CachedClaudeWindows(_ context.Context, login domain.Account) []quota.Window {
	return u[login]
}

func (u planUsage) Read(context.Context, domain.MemberID, bool) ([]quota.Provider, error) {
	panic("a plan limit check must not ask the provider")
}

func TestClaudeLaunchAtPlanLimit(t *testing.T) {
	past, soon, later := time.Now().Add(-time.Hour), time.Now().Add(time.Hour), time.Now().Add(24*time.Hour)
	hourly := quota.Window{ID: "five_hour", UsedPercent: 95, ResetsAt: &soon}
	weekly := quota.Window{ID: "seven_day", UsedPercent: 96, ResetsAt: &later}
	for _, tc := range []struct {
		name                                                              string
		windows                                                           []quota.Window
		on, named, added, helper, scheduled, otherPayer, tailnet, waiting bool
		refused                                                           string
	}{
		{name: "on by default", windows: []quota.Window{weekly}, on: true},
		{name: "unknown"},
		{name: "just below", windows: []quota.Window{{ID: "five_hour", UsedPercent: 94.99}}},
		{name: "reset", windows: []quota.Window{{ID: "seven_day", UsedPercent: 100, ResetsAt: &past}}},
		{name: "model only", windows: []quota.Window{{ID: "seven_day_opus", Model: "Opus", UsedPercent: 100}}},
		{name: "waiting launch", waiting: true, windows: []quota.Window{weekly}, refused: "selected Claude login"},
		{name: "tailnet owner", tailnet: true, windows: []quota.Window{hourly}, refused: "default login has used 95%"},
		{name: "lone default", windows: []quota.Window{hourly}, refused: "default login has used 95% of its 5-hour allowance"},
		{name: "added and last reset", added: true, windows: []quota.Window{weekly, hourly}, refused: "work login has used 96% of its weekly allowance. It resets at " + later.UTC().Format("2 Jan 2006 15:04:05 MST")},
		{name: "unknown reset", windows: []quota.Window{{ID: "seven_day", UsedPercent: 99}}, refused: "weekly allowance. Wait for the reset"},
		{name: "named default", windows: []quota.Window{weekly}, named: true},
		{name: "named added", windows: []quota.Window{weekly}, named: true, added: true},
		{name: "settings pay", windows: []quota.Window{weekly}, otherPayer: true},
		{name: "subsession inherited login", added: true, helper: true, windows: []quota.Window{hourly}, refused: "selected Claude login"},
		{name: "schedule", scheduled: true, windows: []quota.Window{weekly}, refused: "selected Claude login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPersonalLoginEnv(t)
			ctx := t.Context()
			if !tc.helper && !tc.scheduled && !tc.tailnet {
				ctx = domain.WithInPerson(ctx)
			}
			writeHomeFiles(t, e.adaHome, claudeLogin)
			if tc.otherPayer {
				writeHomeFile(t, e.adaHome, ".claude/settings.json", `{"apiKeyHelper":"example"}`)
			}
			member := e.member.ID
			login, id := domain.AccountOf(member), domain.DefaultLogin
			if tc.added {
				login = e.addLogin(t, member, "lgn-work000000", "work", workLogin)
				id = login.Login
				if err := e.db.OrderAgentLogins(ctx, member, "claude", []domain.LoginID{id, domain.DefaultLogin}); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.on {
				if err := e.db.SetAgentLoginUseAtLimit(ctx, member, "claude", id, false); err != nil {
					t.Fatal(err)
				}
			}
			e.sched.UseSubscriptionServices(SubscriptionServices{Usage: planUsage{login: tc.windows}})
			opts := domain.LaunchOptions{AccountLogin: login.Login, NamedLogin: tc.named, LoginOwner: !tc.helper && !tc.scheduled && !tc.waiting, Scheduled: tc.scheduled, Unattended: tc.helper}
			if !tc.named && !tc.helper {
				selected, err := e.sched.StartLogin(ctx, e.ws.ID, member, member, "claude", domain.LaunchTUI, "")
				if err != nil || selected != login.Login {
					t.Fatalf("selected %q, %v, want %q", selected, err, login.Login)
				}
				opts.AccountLogin = selected
			}
			run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, member, member, "task", "claude", domain.LaunchTUI, opts)
			if tc.refused != "" {
				if _, ok := errors.AsType[*LoginPlanLimitError](err); run != nil || !ok || !strings.Contains(err.Error(), tc.refused) || e.containerCount() != 0 {
					t.Fatalf("got session %v, %v, want refusal with %q before launch", run, err, tc.refused)
				}
				if !opts.LoginOwner && (strings.Contains(err.Error(), "%") || !strings.Contains(err.Error(), "in Agents")) {
					t.Fatal("a saved refusal must give neutral recovery steps")
				}
			} else if err != nil || run == nil || run.Account() != login {
				t.Fatalf("got session %v, %v, want a launch on the selected login", run, err)
			}
			if on, err := e.db.AgentLoginUseAtLimit(ctx, member, "claude", id); err != nil || on != tc.on {
				t.Fatalf("launch changed use at limit: %v, %v", on, err)
			}
		})
	}
}
