package fallback

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
)

// modelUsage answers each login's windows by model, "" being the five-hour
// one and "past <model>" one that has reset; a login without an entry has no
// readable usage.
type modelUsage map[domain.Account]map[string]float64

func (u modelUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u modelUsage) ReadLogin(_ context.Context, login domain.Account, _ bool) ([]quota.Provider, error) {
	used, ok := u[login]
	if !ok {
		return []quota.Provider{{Provider: "claude", Status: "unsupported"}}, nil
	}
	provider := quota.Provider{Provider: "claude", Status: "ok"}
	for model, percent := range used {
		window := quota.Window{ID: cmp.Or(model, "five_hour"), UsedPercent: percent}
		var reset bool
		if window.Model, reset = strings.CutPrefix(model, "past "); reset {
			past := time.Now().Add(-time.Minute)
			window.ResetsAt = &past
		}
		provider.Windows = append(provider.Windows, window)
	}
	return []quota.Provider{provider}, nil
}

func TestExhaustedModelDoesNotSwitchSubscriptions(t *testing.T) {
	login := domain.AccountOf("member")
	other := domain.Account{Member: login.Member, Login: "lgn-spare"}
	usage := modelUsage{login: {"Opus": 100}, other: {"Opus": 5}}
	m := ModelLaunch{Model: "opus"}
	var refused *NoModelUsageError
	if err := m.Check(t.Context(), usage, login.Member, login, "claude"); !errors.As(err, &refused) || refused.Model != "Opus" {
		t.Fatalf("exhausted login: %v", err)
	}
	if err := m.Check(t.Context(), usage, login.Member, other, "claude"); err != nil {
		t.Fatalf("explicit choice of own login: %v", err)
	}
}

func TestClaudeModelRefusalExpiresAtMatchingReset(t *testing.T) {
	now := time.Now()
	soon, later, past := now.Add(time.Minute), now.Add(time.Hour), now.Add(-time.Minute)
	account := domain.AccountOf("test-owner")
	t.Cleanup(func() { ForgetRunOuts(account.Member, "claude") })
	m := ModelLaunch{Model: "claude-fable-5-2"}
	for _, tc := range []struct {
		status string
		reset  *time.Time
		used   float64
		until  time.Time
	}{
		{"ok", &soon, 95, soon},
		{"ok", &later, 100, later},
		{"ok", &past, 100, now.Add(runOutFor)},
		{"ok", &later, 20, now.Add(runOutFor)},
		{"stale", &later, 100, now.Add(runOutFor)},
		{"ok", nil, 100, now.Add(runOutFor)},
	} {
		NoteModelRunOut(account, m.Model, []quota.Provider{{Provider: "claude", Status: tc.status, Windows: []quota.Window{
			{ID: "five_hour", UsedPercent: 20, ResetsAt: &later},
			{Model: "Fable 5.1", UsedPercent: 100, ResetsAt: &later},
			{Model: "Fable 5.2", UsedPercent: tc.used, ResetsAt: tc.reset},
		}}}, now)
		got := ModelRefusals(account)[m.Model]
		if !got.Until.Equal(tc.until) || got.KnownReset != (tc.reset != nil && tc.reset.Equal(tc.until)) {
			t.Errorf("refusal %+v for %s at %v%% with reset %v", got, tc.status, tc.used, tc.reset)
		}
		if got.KnownReset {
			NoteModelRunOut(account, m.Model, nil, now.Add(time.Second))
		}
		if !m.refused(account, tc.until.Add(-time.Nanosecond)) || m.refused(account, tc.until) {
			t.Errorf("%s at %v%% with reset %v: want refusal until %v", tc.status, tc.used, tc.reset, tc.until)
		}
	}
}

func TestClaudeFreshRoomReleasesOnlyRelevantHolds(t *testing.T) {
	a := domain.AccountOf("test-fresh")
	t.Cleanup(func() { ForgetRunOuts(a.Member, "claude") })
	at := time.Now()
	reset := at.Add(96 * time.Hour)
	p := quota.Provider{Provider: "claude", Status: "ok", CheckedAt: at, Windows: []quota.Window{{ID: "five_hour", UsedPercent: 10}, {Model: "Fable", UsedPercent: 100, ResetsAt: &reset}}}
	NoteModelRunOut(a, "fable", []quota.Provider{p}, at)
	NoteModelRunOut(a, "opus", nil, at)
	p.CheckedAt = at.Add(time.Minute)
	NoteUsage(a, []quota.Provider{p})
	if holds := ModelRefusals(a); len(holds) != 2 {
		t.Fatalf("no Opus figure and Fable at its limit: want both holds, got %v", holds)
	}
	p.CheckedAt = at.Add(2 * time.Minute)
	p.Windows = append(p.Windows, quota.Window{Model: "Opus", UsedPercent: 10})
	NoteUsage(a, []quota.Provider{p})
	if holds := ModelRefusals(a); len(holds) != 1 || !holds["fable"].KnownReset {
		t.Fatalf("fresh room for Opus: %v", holds)
	}
	p.Windows[1].UsedPercent = 3
	p.Status = "stale"
	NoteUsage(a, []quota.Provider{p})
	if len(ModelRefusals(a)) != 1 {
		t.Fatal("stale room released a hold")
	}
	p.Status = "ok"
	NoteUsage(a, []quota.Provider{p})
	if len(ModelRefusals(a)) != 0 {
		t.Fatal("fresh room kept the model hold")
	}
}
