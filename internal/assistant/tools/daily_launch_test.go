package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// agentsCaller answers agent.list with one agent and the rest as
// fakeCaller does.
type agentsCaller struct{ fakeCaller }

func (c *agentsCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		_, _ = c.fakeCaller.Call(ctx, method, params)
		return json.RawMessage(`{"agents":[{"name":"claude","display_name":"Claude Code","effort_levels":["low","medium","high"]}]}`), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

// dailyLaunchCard dispatches an Assistant run.launch with p on a server whose
// assistant-actions option is actions, and returns the card it raised.
func dailyLaunchCard(t *testing.T, actions bool, p protocol.RunLaunchParams) (*protocol.AssistantConfirmation, *protocol.Error, *agentsCaller) {
	t.Helper()
	fc := &agentsCaller{}
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: fc, Member: "m1", Access: actions, Actions: actions, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = &c
		return nil
	}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunLaunch, Params: raw})
	return card, perr, fc
}

func ranLaunch(fc *agentsCaller) bool {
	for _, m := range fc.called() {
		if m == protocol.MethodRunLaunch {
			return true
		}
	}
	return false
}

// TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant: with
// assistant-actions on, a launch naming a login, limits or a cached base is
// refused before any card.
func TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant(t *testing.T) {
	want := "run.launch: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them"
	for _, p := range []protocol.RunLaunchParams{
		{Login: "default"},
		{Limits: &protocol.RunLimits{Pids: 10}},
		{CachedBase: "0123456789abcdef0123456789abcdef01234567"},
	} {
		p.WorkspaceID, p.Harness, p.Task = "ws-1", "claude", "t"
		card, perr, fc := dailyLaunchCard(t, true, p)
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want || card != nil || ranLaunch(fc) {
			t.Fatalf("launch %+v = %v, card %v; want %q before any card", p, perr, card, want)
		}
	}
}

// TestDailyLaunchCardRefusesUnknownEffort: an effort the agent does not
// list is refused before any card, naming its levels.
func TestDailyLaunchCardRefusesUnknownEffort(t *testing.T) {
	card, perr, fc := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Effort: "max"})
	want := "run.launch: effort max is not one of Claude Code's levels: low, medium, high"
	if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want || card != nil || ranLaunch(fc) {
		t.Fatalf("launch with effort max = %v, card %v; want %q", perr, card, want)
	}
	if card, perr, _ = dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Effort: "high"}); perr != nil || card == nil {
		t.Fatalf("launch with effort high = %v, card %v", perr, card)
	}
}

// TestDailyLaunchCardRefusesLongBranch: a branch over 200 bytes, or blank,
// is refused before any card.
func TestDailyLaunchCardRefusesLongBranch(t *testing.T) {
	for branch, want := range map[string]string{
		strings.Repeat("b", 201): "run.launch: branch is 201 bytes; a branch name takes at most 200 bytes",
		"   ":                    "run.launch: branch is blank; leave it out to let the session name its branch",
	} {
		card, perr, fc := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Branch: branch})
		if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want || card != nil || ranLaunch(fc) {
			t.Fatalf("launch with branch %q = %v, card %v; want %q", branch, perr, card, want)
		}
	}
	if card, perr, _ := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Branch: strings.Repeat("x", 200)}); perr != nil || card == nil {
		t.Fatalf("launch with a 200-byte branch = %v, card %v", perr, card)
	}
}

// TestDailyLaunchCardSwitchOff: with assistant-actions off a launch's card
// is the one it is without the option.
func TestDailyLaunchCardSwitchOff(t *testing.T) {
	p := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", Task: "fix it", Effort: "max", Limits: &protocol.RunLimits{Pids: 10}}
	card, perr, _ := dailyLaunchCard(t, false, p)
	if perr != nil || card == nil {
		t.Fatalf("launch with the option off = %v, card %v", perr, card)
	}
	if want := `Launch claude (acp, effort max) in shop: "fix it"`; card.Summary != want {
		t.Fatalf("card = %q, want %q", card.Summary, want)
	}
	if card.Daily != nil {
		t.Fatalf("card with the option off has a daily card: %+v", card.Daily)
	}
}

// TestDailyLaunchCardShowsBranchEffortAndPromptsWhole: a launch naming
// branch or permission_prompts shows each whole beside its effort and its
// whole task, and says in plain words what Always allow does.
func TestDailyLaunchCardShowsBranchEffortAndPromptsWhole(t *testing.T) {
	task := "Fix the login flake\n\nSteps:\n1. reproduce " + strings.Repeat("x", 300)
	branch := "fix/" + strings.Repeat("login-flake-", 16)
	card, perr, _ := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", Task: task,
		Effort: "high", Branch: branch, PermissionPrompts: protocol.PermissionPromptsAllow})
	if perr != nil || card == nil || card.Daily == nil {
		t.Fatalf("card-only launch = %v, card %+v", perr, card)
	}
	d := card.Daily
	if d.Title != "Launch Claude Code in shop" || d.Body == nil || d.Body.Text != task || d.Body.Label != "Task" {
		t.Fatalf("daily card = %+v", d)
	}
	want := []protocol.DailyLine{{Label: "Launch", Value: "claude (acp, effort high) in shop"}, {Label: "Effort", Value: "high"}, {Label: "Branch", Value: branch},
		{Label: "Always allow", Value: "Cloudfield answers every tool request from this session and its subsessions with allow once, and does not ask you."}}
	if len(d.Lines) != len(want) {
		t.Fatalf("lines = %+v, want %+v", d.Lines, want)
	}
	for i := range want {
		if d.Lines[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i, d.Lines[i], want[i])
		}
	}
	if d.Warning != "This session will run tools without asking you." || d.Confirm != "Launch with Always allow" {
		t.Fatalf("warning %q, confirm %q", d.Warning, d.Confirm)
	}
	if !strings.Contains(card.Summary, branch) || !strings.Contains(card.Summary, "tool requests always allowed") {
		t.Fatalf("summary = %q", card.Summary)
	}
	card, perr, _ = dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", PermissionPrompts: protocol.PermissionPromptsAsk})
	if perr != nil || card.Daily == nil || card.Daily.Lines[len(card.Daily.Lines)-1].Value != "Ask me applies when Always allow for now is off." ||
		!strings.Contains(card.Summary, "Ask me applies when Always allow for now is off") {
		t.Fatalf("ask launch = %v, card %+v", perr, card)
	}
	if card, perr, _ = dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Effort: "high"}); perr != nil || card.Daily != nil {
		t.Fatalf("effort-only launch = %v, daily %+v", perr, card.Daily)
	}
}

// TestDailyLaunchShowsEveryRepoAndIssue: with assistant-actions on, a
// launch's card names every extra repository and its Linear issue whole,
// beside its branch or alone, and refuses a list no line holds whole.
func TestDailyLaunchShowsEveryRepoAndIssue(t *testing.T) {
	extras := []string{"ws-2", "ws-3", "ws-4", "ws-5", "ws-6", "ws-7", "ws-8"}
	issue := "https://linear.app/acme/issue/ENG-42/fix-login"
	for _, branch := range []string{"fix/login", ""} {
		card, perr, _ := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t",
			Branch: branch, ExtraWorkspaceIDs: extras, LinearIssueURL: issue})
		if perr != nil || card == nil || card.Daily == nil {
			t.Fatalf("launch with branch %q = %v, card %+v", branch, perr, card)
		}
		want := []protocol.DailyLine{{Label: "Repositories", Value: "\"web\", \"ws-3\", \"ws-4\", \"ws-5\", \"ws-6\", \"ws-7\", \"ws-8\""},
			{Label: "Linear issue", Value: issue}}
		for _, l := range want {
			if !slices.Contains(card.Daily.Lines, l) {
				t.Fatalf("lines = %+v; want %+v", card.Daily.Lines, l)
			}
		}
		for _, l := range card.Daily.Lines {
			if strings.Contains(l.Value, " more") {
				t.Fatalf("line %+v names a count, not every repository", l)
			}
		}
	}
	many := make([]string, 200)
	for i := range many {
		many[i] = fmt.Sprintf("ws-%03d-with-a-long-name", i)
	}
	card, perr, fc := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", ExtraWorkspaceIDs: many})
	if perr == nil || card != nil || ranLaunch(fc) || !strings.Contains(perr.Message, "Repositories") {
		t.Fatalf("launch with %d repositories = %v, card %v; want it refused whole", len(many), perr, card)
	}
}

func TestDailyLaunchShowsFullModel(t *testing.T) {
	model := "claude-" + strings.Repeat("m", 121)
	card, perr, _ := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "t", Branch: "fix", Model: model})
	if perr != nil || card == nil || card.Daily == nil {
		t.Fatalf("launch = %v, card %+v", perr, card)
	}
	for _, l := range []protocol.DailyLine{
		{Label: "Launch", Value: "claude (default mode) in shop"},
		{Label: "Model", Value: model},
	} {
		if !slices.Contains(card.Daily.Lines, l) {
			t.Errorf("lines = %+v; want %+v", card.Daily.Lines, l)
		}
	}
	for _, l := range card.Daily.Lines {
		if strings.Contains(l.Value, " more") || strings.Contains(l.Value, "…") {
			t.Errorf("line %+v is cut", l)
		}
	}
}

func TestPlainLaunchRequiresNoDailyCard(t *testing.T) {
	plain := protocol.AssistantConfirmation{Method: protocol.MethodRunLaunch, Params: json.RawMessage(`{"workspace_id":"ws-1","harness":"claude","task":"t"}`)}
	s := &Server{Caller: &agentsCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads}
	if rpcErr := s.Summarize(t.Context(), &plain); rpcErr != nil || plain.Daily != nil || Rechecks(plain) {
		t.Errorf("plain launch card = %+v, %v; want no daily card and no check again", plain.Daily, rpcErr)
	}
}

// TestDailyLaunchCardRefusesUnlistedAgent: a launch naming an effort or a
// branch for an agent the account does not list is refused before any
// card, so its effort is never left unchecked.
func TestDailyLaunchCardRefusesUnlistedAgent(t *testing.T) {
	for _, p := range []protocol.RunLaunchParams{{Effort: "high"}, {Branch: "fix/login"}} {
		p.WorkspaceID, p.Harness, p.Task = "ws-1", "codex", "t"
		card, perr, fc := dailyLaunchCard(t, true, p)
		want := "run.launch: agent codex is not one cloudfield_launch_options lists for this account"
		if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want || card != nil || ranLaunch(fc) {
			t.Fatalf("launch %+v = %v, card %v; want %q", p, perr, card, want)
		}
	}
}
