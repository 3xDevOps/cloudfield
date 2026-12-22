package sshd

import (
	"cmp"
	"context"
	"encoding/json"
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

// account.usage names the model a window is the limit of, for the dashboard
// to judge a login as a launch does.
func TestAccountUsageNamesAWindowsModel(t *testing.T) {
	e := newTestEnv(t, nil)
	installUsageStub(e, &usageReaderStub{providers: []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{{ID: "seven_day"}, {ID: "seven_day_opus", Model: "Opus"}}}}})
	got, perr := dispatchUsage(t, e, e.member.ID, nil)
	if perr != nil {
		t.Fatal(perr)
	}
	if windows := got.Providers[0].Windows; windows[0].Model != "" || windows[1].Model != "Opus" {
		t.Fatalf("windows = %+v; want the second one Opus's", windows)
	}
}

// run.launch goes down the login order to the first login that can serve the
// model it asks for, and refuses a launch none can serve.
func TestALaunchGoesByTheUsageOfItsModel(t *testing.T) {
	const work = domain.LoginID("lgn-work000000")
	for _, tc := range []struct {
		name, model string
		work        map[string]float64
		credits     bool
		pays        bool
		noFallback  bool
		want        domain.LoginID
		refused     string
	}{
		{name: "opus used up", model: "opus", work: map[string]float64{"": 97}, credits: true, want: work},
		{name: "sonnet left", model: "sonnet", work: map[string]float64{"": 97}, credits: true},
		{name: "no model", work: map[string]float64{"": 97}, credits: true},
		{name: "unreadable, as one billed per use", model: "opus", want: work},
		{name: "no login can serve", model: "opus", work: map[string]float64{"": 97}, refused: "No login has Opus usage left; choose another model"},
		{name: "a variable pays", model: "opus", work: map[string]float64{"": 97}, pays: true},
		{name: "no fallback", model: "opus", work: map[string]float64{"": 97}, noFallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newLoginEnv(t)
			e.seed(t, e.member.ID, work, "work", "ada@work.example.test")
			installUsageStub(e.testEnv, modelUsage{
				domain.AccountOf(e.member.ID):      {"": 10, "Opus": 100, "Sonnet": 20},
				{Member: e.member.ID, Login: work}: tc.work,
			})
			if tc.credits {
				if err := e.store.SetAgentLoginUsageCredits(t.Context(), e.member.ID, "claude", work, true); err != nil {
					t.Fatal(err)
				}
			}
			e.runs.mu.Lock()
			e.runs.environmentPays = tc.pays
			e.runs.mu.Unlock()
			_, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude", Model: tc.model, NoFallback: tc.noFallback})
			launches := e.runs.LaunchOptions()
			if tc.refused != "" {
				if perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != tc.refused || len(launches) != 0 {
					t.Fatalf("run.launch = %v with launches %+v; want invalid state %q and none", perr, launches, tc.refused)
				}
				return
			}
			if perr != nil || len(launches) != 1 || launches[0].AccountLogin != tc.want || launches[0].Model != tc.model {
				t.Fatalf("run.launch = %v with launches %+v; want one on login %q for model %q", perr, launches, tc.want, tc.model)
			}
		})
	}
}

// agent.login.list says what pays instead of the logins in a workspace the
// caller names and may launch in, so New session names no login that would.
func TestAgentLoginListSaysWhatPaysInAWorkspace(t *testing.T) {
	e := newLoginEnv(t)
	list := func(member domain.MemberID, params string) (json.RawMessage, *protocol.Error) {
		t.Helper()
		raw, perr := e.srv.dispatch(t.Context(), member, protocol.MethodAgentLoginList, json.RawMessage(params))
		if perr != nil {
			return nil, perr
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		return fields["paid_by"], nil
	}
	in := `{"agent":"claude","workspace_id":"` + string(e.ws.ID) + `"}`
	if got, perr := list(e.member.ID, `{"agent":"claude"}`); perr != nil || got != nil {
		t.Errorf("paid_by with no workspace = %s, %v; want it left out", got, perr)
	}
	if got, perr := list(e.member.ID, in); perr != nil || string(got) != `""` {
		t.Errorf("paid_by where nothing pays = %s, %v; want an empty one", got, perr)
	}
	e.runs.mu.Lock()
	e.runs.environmentPays = true
	e.runs.mu.Unlock()
	if got, perr := list(e.member.ID, in); perr != nil || string(got) != `"a workspace or server variable signs the agent in"` {
		t.Errorf("paid_by where a variable pays = %s, %v; want what does", got, perr)
	}
	_, outsider := addKeyMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	// The test store lets every member reach every workspace; the real one does not.
	e.srv.cfg.Store = e.db
	if got, perr := list(outsider.ID, in); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Errorf("paid_by of a workspace the caller cannot reach = %s, %v; want not found", got, perr)
	}
}
