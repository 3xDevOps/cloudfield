package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func newDailyEnv(t *testing.T, actions bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) { c.AssistantActions = actions })
}

// dailyCardCtx adds a card of the Assistant's in state for method and
// params and returns a context a running turn and that card vouch for.
func dailyCardCtx(t *testing.T, e *testEnv, id, state, method string, params json.RawMessage) context.Context {
	t.Helper()
	now := time.Now()
	if err := e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: method,
		Params: string(params), Card: "{}", Origin: "{}", State: state, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1", Card: id})
}

func dailyLaunch(t *testing.T, e *testEnv, change func(*protocol.RunLaunchParams)) json.RawMessage {
	t.Helper()
	p := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "fix the login flake", Mode: string(domain.LaunchHeadless)}
	change(&p)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestDailyLaunchPromptsNeedsApprovedCard: with assistant-actions on, an
// Assistant launch naming permission_prompts or branch runs only under a
// running card for that very launch, whether or not the member uses
// grants; it then records no client for the choice.
func TestDailyLaunchPromptsNeedsApprovedCard(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, field string
		change      func(*protocol.RunLaunchParams)
	}{
		{"allow", "permission_prompts allow", func(p *protocol.RunLaunchParams) { p.PermissionPrompts = protocol.PermissionPromptsAllow }},
		{"ask", "permission_prompts ask", func(p *protocol.RunLaunchParams) { p.PermissionPrompts = protocol.PermissionPromptsAsk }},
		{"branch", "branch", func(p *protocol.RunLaunchParams) { p.Branch = "fix/login-flake" }},
	} {
		for _, engaged := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				e := newDailyEnv(t, true)
				if engaged {
					if _, err := e.db.SetGrant(t.Context(), store.GrantChange{Member: e.member.ID, Workspace: e.ws.ID,
						Capabilities: []store.GrantCapability{store.CapObserve}, Writer: store.GrantWriter{By: e.member.ID, Via: "dashboard"}}); err != nil {
						t.Fatal(err)
					}
				}
				assistant := e.srv.AssistantLocal(e.member.ID)
				raw := dailyLaunch(t, e, tc.change)
				other := dailyLaunch(t, e, func(p *protocol.RunLaunchParams) { tc.change(p); p.Task = "another task" })
				want := "run.launch with " + tc.field + " runs only from a card you approve; no rule, grant or auto-approval passes it"
				for name, ctx := range map[string]context.Context{
					"no card":          grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}),
					"a pending card":   dailyCardCtx(t, e, "card-pending", protocol.AssistantCardPending, protocol.MethodRunLaunch, raw),
					"an approved card": dailyCardCtx(t, e, "card-approved", protocol.AssistantCardApproved, protocol.MethodRunLaunch, raw),
					"another launch":   dailyCardCtx(t, e, "card-other", protocol.AssistantCardRunning, protocol.MethodRunLaunch, other),
					"another method":   dailyCardCtx(t, e, "card-method", protocol.AssistantCardRunning, protocol.MethodRunRelaunch, raw),
					"an unknown card":  grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-missing", Turn: "entry-1"}),
				} {
					if _, perr := assistant.Call(ctx, protocol.MethodRunLaunch, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
						t.Fatalf("launch vouched by %s = %v; want %q", name, perr, want)
					}
				}
				if n := len(e.runs.LaunchOptions()); n != 0 {
					t.Fatalf("%d launches ran without their card", n)
				}
				ctx := dailyCardCtx(t, e, "card-running", protocol.AssistantCardRunning, protocol.MethodRunLaunch, raw)
				if _, perr := assistant.Call(ctx, protocol.MethodRunLaunch, raw); perr != nil {
					t.Fatalf("launch of its running card: %v", perr)
				}
				opts := e.runs.LaunchOptions()
				var p protocol.RunLaunchParams
				_ = json.Unmarshal(raw, &p)
				if len(opts) != 1 || string(opts[0].PermissionPrompts) != p.PermissionPrompts || opts[0].PermissionPromptsClient != "" {
					t.Fatalf("launch options = %+v; want permission_prompts %q from no client", opts, p.PermissionPrompts)
				}
			})
		}
	}
}

// TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant: with
// assistant-actions on, the server refuses an Assistant launch naming a
// login, limits or a cached base, even under its running card; a person's
// launch keeps them.
func TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	want := "run.launch: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them"
	for i, change := range []func(*protocol.RunLaunchParams){
		func(p *protocol.RunLaunchParams) { p.Login = "default" },
		func(p *protocol.RunLaunchParams) { p.Limits = &protocol.RunLimits{CPUs: 1} },
		func(p *protocol.RunLaunchParams) { p.CachedBase = "0123456789abcdef0123456789abcdef01234567" },
		func(p *protocol.RunLaunchParams) { p.Limits = &protocol.RunLimits{}; p.Branch = "b" },
	} {
		raw := dailyLaunch(t, e, change)
		ctx := dailyCardCtx(t, e, "card-"+string(rune('a'+i)), protocol.AssistantCardRunning, protocol.MethodRunLaunch, raw)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodRunLaunch, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Fatalf("Assistant launch %s = %v; want %q", raw, perr, want)
		}
	}
	if n := len(e.runs.LaunchOptions()); n != 0 {
		t.Fatalf("%d refused launches ran", n)
	}
	raw := dailyLaunch(t, e, func(p *protocol.RunLaunchParams) { p.Limits = &protocol.RunLimits{CPUs: 1} })
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunLaunch, raw); perr != nil {
		t.Fatalf("a person's launch with limits: %v", perr)
	}
}

// TestDailyLaunchSwitchOff: with assistant-actions off, an Assistant launch
// gets what it gets without the option: Always allow stays a person's,
// even under a running card, and the other fields follow the launch's own
// rules.
func TestDailyLaunchSwitchOff(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, false)
	assistant := e.srv.AssistantLocal(e.member.ID)
	for _, prompts := range []string{protocol.PermissionPromptsAllow, protocol.PermissionPromptsAsk} {
		raw := dailyLaunch(t, e, func(p *protocol.RunLaunchParams) { p.PermissionPrompts = prompts })
		ctx := dailyCardCtx(t, e, "card-"+prompts, protocol.AssistantCardRunning, protocol.MethodRunLaunch, raw)
		_, perr := assistant.Call(ctx, protocol.MethodRunLaunch, raw)
		if want := "run.launch: the assistant cannot turn Always allow on; a person does, on the permission card"; perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Fatalf("permission_prompts %s with the option off = %v; want %q", prompts, perr, want)
		}
	}
	for _, change := range []func(*protocol.RunLaunchParams){
		func(p *protocol.RunLaunchParams) { p.Branch = "fix/login-flake" },
		func(p *protocol.RunLaunchParams) { p.Effort = "high" },
		func(p *protocol.RunLaunchParams) { p.Limits = &protocol.RunLimits{CPUs: 1} },
	} {
		raw := dailyLaunch(t, e, change)
		if _, perr := assistant.Call(t.Context(), protocol.MethodRunLaunch, raw); perr != nil && strings.Contains(perr.Message, "Assistant") {
			t.Fatalf("launch %s with the option off = %v", raw, perr)
		}
	}
}
