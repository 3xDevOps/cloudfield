package children

import (
	"cmp"
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
		{"the parent's login first", "sonnet", work, true, work, ""},
		{"the parent's login out of it", "sonnet", work, false, "", ""},
		{"no login can serve", "claude-opus-5-5", "", false, "", "No login has claude-opus-5-5 usage left; choose another model"},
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
