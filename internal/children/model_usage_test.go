package children

import (
	"cmp"
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// modelUsage answers each login's windows by model, "" being the five-hour
// one.
type modelUsage map[domain.Account]map[string]float64

func (u modelUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u modelUsage) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	provider := quota.Provider{Provider: "claude", Status: "ok"}
	for model, used := range u[account] {
		provider.Windows = append(provider.Windows, quota.Window{ID: cmp.Or(model, "five_hour"), Model: model, UsedPercent: used})
	}
	return []quota.Provider{provider}, nil
}

// A subsession goes by the usage of its model as a launch does: it starts
// from the login it would, goes down the order when that one is out of the
// model, and does not start when no login can serve it.
func TestASubsessionGoesByTheUsageOfItsModel(t *testing.T) {
	const work = domain.LoginID("lgn-second0000")
	for _, tc := range []struct {
		name, model string
		inherited   domain.LoginID
		credits     bool
		want        domain.LoginID
		refused     string
	}{
		{"opus used up", "opus", "", true, work, ""},
		{"sonnet left", "sonnet", "", true, "", ""},
		{"no model", "", "", true, "", ""},
		{"parent on second, both eligible", "sonnet", work, true, "", ""},
		{"parent on second, only first eligible", "sonnet", work, false, "", ""},
		{"no login can serve", "claude-opus-5-5", "", false, "", "No login has Opus usage left; choose another model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.addLogin(h.ada.ID, work, "second")
			h.svc.cfg.Usage = modelUsage{
				domain.AccountOf(h.ada.ID):      {"": 10, "Opus": 100, "Sonnet": 20},
				{Member: h.ada.ID, Login: work}: {"": 97},
			}
			if tc.credits {
				if err := h.db.SetAgentLoginUsageCredits(h.ctx, h.ada.ID, "claude", work, true); err != nil {
					t.Fatal(err)
				}
			}
			parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: h.ada.ID, AccountLogin: tc.inherited, Task: "parent", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err := h.db.CreateRun(h.ctx, parent); err != nil {
				t.Fatal(err)
			}
			started := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Model: tc.model})
			h.settle()
			child, err := h.db.GetChild(h.ctx, domain.RunID(started.RunID))
			if err != nil {
				t.Fatal(err)
			}
			if tc.refused != "" {
				if child.State != domain.ChildRefused || child.Error != tc.refused || len(h.runs.launched) != 0 {
					t.Fatalf("the subsession is %s with %q after %d launches; want refused with %q", child.State, child.Error, len(h.runs.launched), tc.refused)
				}
				return
			}
			if len(h.runs.launched) != 1 || h.runs.launched[0].AccountLogin != tc.want {
				t.Fatalf("launched %+v, state %s %q; want one on login %q", h.runs.launched, child.State, child.Error, tc.want)
			}
		})
	}
}

func TestClaudeSubsessionStartsAtTopForItsOwnModel(t *testing.T) {
	for _, tc := range []struct{ lead, builder string }{{"Fable", "Opus"}, {"Opus", "Fable"}} {
		t.Run(tc.lead+" lead "+tc.builder+" builder", func(t *testing.T) {
			h := newHarness(t)
			first := domain.AccountOf(h.ada.ID)
			team := domain.Account{Member: h.ada.ID, Login: "lgn-second0000"}
			h.addLogin(team.Member, team.Login, "team")
			h.svc.cfg.Usage = modelUsage{
				first: {"": 58, tc.lead: 100, tc.builder: 35},
				team:  {"": 48, tc.lead: 5, tc.builder: 5},
			}
			asked := fallback.ModelLaunch{Model: tc.lead, Payer: func() (string, error) { return "", nil }}
			measured, err := asked.Measure(h.ctx, h.db, h.svc.cfg.Usage, h.ada.ID, first, "claude", domain.AccountFallback{})
			if err != nil {
				t.Fatal(err)
			}
			chosen, excluded, refusal := asked.Select(h.ctx, h.db, measured, h.ada.ID, first, "claude", []domain.WorkspaceID{h.ws.ID}, domain.AccountFallback{}, nil)
			if chosen != team || excluded != nil || refusal != nil {
				t.Fatalf("lead chose %v, %v, %v; want team", chosen, excluded, refusal)
			}
			parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: chosen.Member, AccountLogin: chosen.Login, Task: "parent", Harness: "claude", Model: tc.lead, Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err := h.db.CreateRun(h.ctx, parent); err != nil {
				t.Fatal(err)
			}
			h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Model: tc.builder})
			h.settle()
			if len(h.runs.launched) != 1 || h.runs.launched[0].AccountLogin != first.Login || h.runs.accounts[0] != first.Member {
				t.Fatalf("builder launched on %v with %v, want first", h.runs.accounts, h.runs.launched)
			}
			if lead, err := h.db.GetRun(h.ctx, parent.ID); err != nil || lead.Account() != team {
				t.Fatalf("lead moved from team: %v, %v", lead, err)
			}
		})
	}
}

func TestClaudeSubsessionWithFallbackDisabled(t *testing.T) {
	for _, shared := range []bool{false, true} {
		h := newHarness(t)
		account := domain.Account{Member: h.ada.ID, Login: "lgn-work000000"}
		if shared {
			if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
				t.Fatal(err)
			}
			if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
				t.Fatal(err)
			}
			account.Member = h.bob.ID
			h.agents.missing[h.ada.ID] = true
		}
		h.addLogin(account.Member, account.Login, "work")
		h.runs.startLogin = "lgn-console000"
		parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: account.Member, AccountLogin: account.Login, Task: "parent", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning, Fallback: domain.AccountFallback{Disabled: true}}
		if err := h.db.CreateRun(h.ctx, parent); err != nil {
			t.Fatal(err)
		}
		h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Model: "opus"})
		h.settle()
		if len(h.runs.launched) != 1 || h.runs.accounts[0] != account.Member || h.runs.launched[0].AccountLogin != account.Login {
			t.Fatalf("fallback disabled: launched %v on %v, want %v", h.runs.launched, h.runs.accounts, account)
		}
	}
}
