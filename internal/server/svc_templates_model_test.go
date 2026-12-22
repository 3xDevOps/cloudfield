package server

import (
	"cmp"
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// modelUsage answers each login's windows by model, "" being the five-hour
// one, and counts the reads.
type modelUsage struct {
	used  map[domain.Account]map[string]float64
	reads atomic.Int64
}

func (u *modelUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u *modelUsage) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	u.reads.Add(1)
	provider := quota.Provider{Provider: "claude", Status: "ok"}
	for model, used := range u.used[account] {
		provider.Windows = append(provider.Windows, quota.Window{ID: cmp.Or(model, "five_hour"), Model: model, UsedPercent: used})
	}
	return []quota.Provider{provider}, nil
}

// templateRuns is lockedRuns with what a model's choice of login asks.
type templateRuns struct {
	lockedRuns
	launched int
	payer    string
}

func (r *templateRuns) LoginPayer(context.Context, domain.WorkspaceID, domain.MemberID, string, domain.LaunchMode) (string, error) {
	return r.payer, nil
}

func (r *templateRuns) FallbackLaunchable(context.Context, domain.MemberID, domain.MemberID, domain.Account, string, domain.LaunchMode, domain.Permission) (bool, error) {
	return true, nil
}

func (r *templateRuns) LaunchWithOptions(ctx context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	r.launched++
	return r.lockedRuns.LaunchWithOptions(ctx, ws, member, account, task, harness, mode, opts)
}

// A template launch that asks for a model no login can serve is refused, for
// a member who added logins and for one with the default login alone.
func TestATemplateLaunchNoLoginCanServeIsRefused(t *testing.T) {
	db, err := storetest.Open(filepath.Join(t.TempDir(), "templates.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	mu := &ctxlock.Mutex{}
	runs := &templateRuns{lockedRuns: lockedRuns{mu: mu}}
	work := domain.Account{Member: ada.ID, Login: "lgn-work000000"}
	usage := &modelUsage{used: map[domain.Account]map[string]float64{
		domain.AccountOf(ada.ID): {"": 97, "Opus": 100}, work: {"": 97, "Opus": 100},
	}}
	agent := "claude"
	launch := func(model string, wantRefused bool) {
		t.Helper()
		before := runs.launched
		_, err := guardedRuns{ssh: &sshd.Config{Runs: runs, Store: db, AuthorizationMu: mu, Services: sshd.Services{Usage: usage}}}.LaunchWithOptions(t.Context(), "ws-1", ada.ID, ada.ID, "t", agent, domain.LaunchTUI, domain.LaunchOptions{Model: model})
		if held(mu) {
			t.Fatal("the mutex is still held after the launch")
		}
		if wantRefused {
			if want := "No login has Opus usage left; choose another model"; err == nil || err.Error() != want || runs.launched != before {
				t.Fatalf("launch on %q = %v after %d launches; want %q and none", model, err, runs.launched-before, want)
			}
		} else if err != nil || runs.launched != before+1 {
			t.Fatalf("launch on %q = %v after %d launches; want one", model, err, runs.launched-before)
		}
	}
	launch("opus", true)
	launch("sonnet", false)
	usage.reads.Store(0)
	launch("", false)
	if n := usage.reads.Load(); n != 0 {
		t.Fatalf("a launch with no model read usage %d times; want none", n)
	}
	runs.payer = "ANTHROPIC_API_KEY signs the agent in"
	launch("opus", false)
	runs.payer = ""
	agent = "codex"
	launch("opus", false)
	agent = "claude"
	if n := usage.reads.Load(); n != 0 {
		t.Fatalf("a template a variable pays and a Codex one read usage %d times; want none, as with no model", n)
	}
	if _, err := db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: ada.ID, Agent: "claude", ID: work.Login, Name: "work", Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	launch("opus", true)
	launch("sonnet", false)
}
