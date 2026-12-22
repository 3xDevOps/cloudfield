package scheduler

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// opusSpent adds an Opus week at 100% to every login's reading but one, which
// cannot be read, as a Console login's cannot.
type opusSpent struct{ unreadableLogin }

func (u opusSpent) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u opusSpent) ReadLogin(ctx context.Context, account domain.Account, refresh bool) ([]quota.Provider, error) {
	providers, err := u.unreadableLogin.ReadLogin(ctx, account, refresh)
	for i := range providers {
		providers[i].Windows = append(providers[i].Windows, quota.Window{ID: "seven_day_opus", Model: "Opus", UsedPercent: 100})
	}
	return providers, err
}

// Ada's order is default, console (billed per use), work, and both
// subscriptions are out of Opus. An Opus session on the default login whose
// agent reports a usage limit moves by the general windows alone: to work
// while those have usage left, and to console once they do not or work ran
// out in the session too.
func TestASessionOutOfItsModelEndsOnTheLoginBilledPerUse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		general float64
		moves   []string
	}{
		{"general usage left", 10, []string{"work", "console"}},
		{"general usage spent", 97, []string{"console"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
			if err != nil {
				t.Fatal(err)
			}
			fe, _, notes := newFallbackEnv(t, func(cfg *Config) {
				cfg.Logins = logins
				enhancedClaude(cfg)
			})
			e := &loginShareEnv{shareEnv: fe, logins: logins}
			console := e.addLogin(t, e.member.ID, "lgn-console000", "console", "")
			work := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
			named := map[string]domain.Account{"console": console, "work": work}
			usage := newLoginUsage()
			usage.set(domain.AccountOf(e.member.ID), tc.general)
			usage.set(work, tc.general)
			e.sched.UseUsageFallback(UsageFallback{Usage: opusSpent{unreadableLogin{loginUsage: usage, login: console}}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{Model: "opus"})
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			var went []string
			for _, to := range tc.moves {
				_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
				waitFor(t, "the session on "+to, func() bool {
					row, rowErr := e.db.GetRun(t.Context(), run.ID)
					sc, scErr := e.sched.readSidecar(run.ID)
					_, liveErr := e.sched.acp.live(t.Context(), run.ID)
					return rowErr == nil && scErr == nil && liveErr == nil && row.Account() == named[to] && sc.AccountSwap == nil
				})
			}
			segments, err := e.db.ListRunAccountSegments(t.Context(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, segment := range segments[1:] {
				for name, login := range named {
					if segment.Account() == login {
						went = append(went, name)
					}
				}
			}
			if !slices.Equal(went, tc.moves) {
				t.Fatalf("the session moved to %v; want %v", went, tc.moves)
			}
		})
	}
}
