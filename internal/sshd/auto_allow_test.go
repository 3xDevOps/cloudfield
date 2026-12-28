package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestSuspendedDefaultAsksUntilExplicitlyEnabled(t *testing.T) {
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, AccountMemberID: e.member.ID,
		Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, PromptPolicy: domain.PermissionPromptsAllow}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if a := autoAllowOf(t, e, run.ID); a.Source != domain.AutoAllowSourceDefault {
		t.Fatalf("expected a default choice, got %+v", a)
	}
	if got := e.srv.runSnapshot(t.Context(), e.member.ID, run); got.AutoAllow != nil || got.AutoAllowOff != "" {
		t.Fatal("a suspended default must show as asking with no session override")
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{
		RunID: string(run.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit}); perr != nil {
		t.Fatal(perr)
	}
	if got := e.srv.runSnapshot(t.Context(), e.member.ID, run); got.AutoAllow == nil || got.AutoAllow.From != domain.AutoAllowSession {
		t.Fatal("an explicit choice should still be visible")
	}
}

func pendingPermission(e *testEnv, run domain.RunID) {
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run: {
		{ID: "r1", Kind: acphost.RequestPermission, Title: "rm -rf *", ToolKind: "execute", Options: []acphost.Option{
			{ID: "allow", Name: "Yes", Kind: "allow_once"}, {ID: "forever", Name: "Always", Kind: "allow_always"}, {ID: "reject", Name: "No", Kind: "reject_once"}}},
		{ID: "q1", Kind: acphost.RequestQuestion, Title: "Which database?", Options: []acphost.Option{{ID: "accept", Name: "Submit"}}},
		{ID: "bare", Kind: acphost.RequestPermission, Title: "something", Options: []acphost.Option{{ID: "allow", Name: "Yes", Kind: "allow_once"}}},
		{ID: "plan", Kind: acphost.RequestPermission, Title: "Ready to code?", ToolKind: "switch_mode", Options: []acphost.Option{
			{ID: "allow", Name: "Yes, manually approve edits", Kind: "allow_once"}, {ID: "reject", Name: "No", Kind: "reject_once"}}},
	}}
}

// cliCall is a call over a member's own SSH connection: the CLI, and the
// dashboard `cloudfield gui` serves when client says so.
func cliCall(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return e.srv.dispatch(context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member}), member, method, raw)
}

func autoAllowOf(t *testing.T, e *testEnv, run domain.RunID) store.AutoAllow {
	t.Helper()
	a, err := e.store.RunAutoAllow(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAnswerWithAlwaysTurnsAutoAllowOnForTheSession(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	pendingPermission(e, run.ID)
	respond := func(request, option, always string) *protocol.Error {
		_, perr := cliCall(t, e, e.member.ID, protocol.MethodRunInputRespond, protocol.RunInputRespondParams{
			RunID: string(run.ID), RequestID: request, OptionID: option, Always: always})
		return perr
	}
	for name, tc := range map[string][3]string{
		"a reject":            {"r1", "reject", protocol.AlwaysSession},
		"the agent's always":  {"r1", "forever", protocol.AlwaysSession},
		"a question":          {"q1", "accept", protocol.AlwaysSession},
		"a plan approval":     {"plan", "allow", protocol.AlwaysSession},
		"an unknown scope":    {"r1", "allow", "everything"},
		"a tool of no kind":   {"bare", "allow", protocol.AlwaysSession},
		"a sudo request":      {"sudo-1", domain.SudoAllow, protocol.AlwaysSession},
		"all sessions by CLI": {"r1", "allow", protocol.AlwaysMember},
	} {
		if perr := respond(tc[0], tc[1], tc[2]); perr == nil {
			t.Errorf("always with %s was accepted", name)
		}
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "acp.answer:") }) {
		t.Fatalf("a refused always still answered: %v", calls)
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("a refused always turned it on: %+v", a)
	}

	for _, request := range []string{"r1", "gone"} {
		e.runs.setErr(acphost.ErrAlreadyAnswered)
		if perr := respond(request, "allow", protocol.AlwaysSession); perr != nil {
			t.Fatal(perr)
		}
		if a := autoAllowOf(t, e, run.ID); a.On {
			t.Fatalf("always went with an answer to %s someone else had already given: %+v", request, a)
		}
		e.runs.setErr(nil)
	}

	if perr := respond("r1", "allow", protocol.AlwaysSession); perr != nil {
		t.Fatal(perr)
	}
	entries, err := e.store.(store.AuditStore).ListAudit(t.Context(), store.AuditQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(entries, func(a *store.AuditEntry) bool {
		return a.Method == protocol.MethodRunInputRespond && a.Member == e.member.ID && a.Target == string(run.ID) && a.Via == ViaCLI
	}) {
		t.Fatalf("the answer with always is not in the audit history: %+v", entries)
	}
	a := autoAllowOf(t, e, run.ID)
	if !a.On || a.From != domain.AutoAllowSession || a.SetBy != e.member.ID || a.Source != domain.AutoAllowSourceCard || a.Client != domain.AutoAllowClientCLI {
		t.Fatalf("auto allow = %+v", a)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Run.AutoAllow == nil || got.Run.AutoAllow.SetBy != string(e.member.ID) || got.Run.AutoAllow.From != domain.AutoAllowSession || got.Run.AutoAllow.SetAt == "" {
		t.Fatalf("the session's record = %+v", got.Run.AutoAllow)
	}
}

func TestAlwaysRequiresARunningEnhancedSessionBeforeAnswering(t *testing.T) {
	for _, run := range []*domain.Run{
		{Mode: domain.LaunchHeadless, ACP: true, Status: domain.RunNeedsAttention, PromptPolicy: domain.PermissionPromptsAsk},
		{Mode: domain.LaunchACP, ACP: true, Status: domain.RunCompleted},
	} {
		t.Run(string(run.Mode), func(t *testing.T) {
			s, member := newAgentTestServer(t)
			s.cfg.Store = storetest.Unscoped{DB: testDB(s.cfg.Store)}
			e := &testEnv{srv: s, store: s.cfg.Store, runs: s.cfg.Runs.(*fakeRuns)}
			ws := &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
			if err := e.store.CreateWorkspace(t.Context(), ws); err != nil {
				t.Fatal(err)
			}
			run.WorkspaceID, run.MemberID, run.Task, run.Harness = ws.ID, member.ID, "test", "codex"
			if err := e.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			pendingPermission(e, run.ID)
			p := protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysMember}
			if _, perr := cliCall(t, e, member.ID, protocol.MethodRunInputRespond, p); perr == nil || perr.Code != protocol.CodeDenied {
				t.Errorf("CLI member choice = %v, want CodeDenied", perr)
			}
			for _, method := range []string{protocol.MethodRunInputRespond, protocol.MethodRunInputAnswer} {
				for _, scope := range []string{protocol.AlwaysSession, protocol.AlwaysMember} {
					p.Always = scope
					if _, perr := callJSON(t, e, member.ID, method, p); perr == nil || perr.Code != protocol.CodeInvalidState {
						t.Errorf("%s with always %s = %v, want CodeInvalidState", method, scope, perr)
					}
				}
			}
			if calls := e.runs.Calls(); len(calls) != 0 {
				t.Errorf("refused answers reached the agent: %v", calls)
			}
			if a := autoAllowOf(t, e, run.ID); a != (store.AutoAllow{}) {
				t.Errorf("refused answers changed the session choice: %+v", a)
			}
			if a, err := e.store.MemberAutoAllow(t.Context(), member.ID); err != nil || a != (store.AutoAllowRow{}) {
				t.Errorf("member setting after refusal = %+v, %v", a, err)
			}
			if run.Mode == domain.LaunchHeadless {
				p.Always = ""
				if _, perr := callJSON(t, e, member.ID, protocol.MethodRunInputRespond, p); perr != nil {
					t.Fatal(perr)
				}
				if calls := e.runs.Calls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "acp.answer:"+p.RunID+":r1:allow:") {
					t.Fatalf("one-time answer reached the agent as %v", calls)
				}
			}
			p.RequestID, p.Always = "gone", protocol.AlwaysSession
			e.runs.setErr(acphost.ErrAlreadyAnswered)
			raw, perr := callJSON(t, e, member.ID, protocol.MethodRunInputRespond, p)
			var got protocol.RunInputRespondResult
			if perr != nil || json.Unmarshal(raw, &got) != nil || got.Status != protocol.RunInputRespondAlreadyAnswered {
				t.Fatalf("replayed answer = %s, %v", raw, perr)
			}
		})
	}
}

func TestAutoAllowNeedsTheAuthorityToAnswer(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	pendingPermission(e, run.ID)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	_, vic := addMember(t, e, "Vic", domain.RoleViewer, false)
	none := protocol.AutoAllowInherit
	set := func(member domain.MemberID, state, was string) *protocol.Error {
		_, perr := callJSON(t, e, member, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: state, Was: was})
		return perr
	}
	if perr := set(vic.ID, protocol.AutoAllowOn, none); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("a viewer turns it on = %v, want CodeDenied", perr)
	}
	if _, perr := callJSON(t, e, vic.ID, protocol.MethodRunInputRespond, protocol.RunInputRespondParams{
		RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysSession}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("a viewer answers with always = %v, want CodeDenied", perr)
	}

	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	for _, state := range []string{protocol.AutoAllowOn, protocol.AutoAllowInherit} {
		if perr := set(e.member.ID, state, none); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "controls session") {
			t.Fatalf("%s while Bob controls the session = %v, want CodeConflict", state, perr)
		}
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("refused callers turned it on: %+v", a)
	}
	if perr := set(bob.ID, protocol.AutoAllowInherit, none); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("a teammate makes the session follow its owner's setting = %v, want CodeDenied", perr)
	}
	if perr := set(bob.ID, protocol.AutoAllowOn, none); perr != nil {
		t.Fatal(perr)
	}
	if perr := set(e.member.ID, protocol.AutoAllowOff, protocol.AutoAllowOn); perr != nil {
		t.Fatalf("turning it off while another member controls the session = %v", perr)
	}
	if a := autoAllowOf(t, e, run.ID); a.On || a.From != domain.AutoAllowSession {
		t.Fatalf("after turning it off = %+v", a)
	}
	// Bob's "on" sent again, as a gateway that lost its reply would: the
	// session's choice is no longer what that call replaced.
	if perr := set(bob.ID, protocol.AutoAllowOn, none); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, `own choice is "off" now`) {
		t.Fatalf("an on replayed after someone turned it off = %v, want it refused", perr)
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("a replayed on undid an off: %+v", a)
	}
	if perr := set(e.member.ID, protocol.AutoAllowOn, ""); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("a set that does not say what it replaces = %v", perr)
	}
	if perr := set(e.member.ID, "sometimes", protocol.AutoAllowOff); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("an unknown state = %v", perr)
	}

	standard := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	closed := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunCompleted}
	for _, r := range []*domain.Run{standard, closed} {
		if err := e.store.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(r.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit}); perr == nil || perr.Code != protocol.CodeInvalidState {
			t.Fatalf("turning it on for a %s %s session = %v, want CodeInvalidState", r.Status, r.Mode, perr)
		}
		if a := autoAllowOf(t, e, r.ID); a.On {
			t.Fatalf("a %s %s session was turned on: %+v", r.Status, r.Mode, a)
		}
	}
}

func TestOnlyADashboardSetsAutoAllowForAllSessions(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	pendingPermission(e, run.ID)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	allow := protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	raw, _ := json.Marshal(allow)
	always, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysMember, Client: protocol.ClientDashboard})
	sessionAlways, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysSession})
	on, _ := json.Marshal(protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit})
	launch, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "t", Mode: string(domain.LaunchHeadless), PermissionPrompts: protocol.PermissionPromptsAllow})
	for name, call := range map[string]func() *protocol.Error{
		"a connector sets the member's setting": func() *protocol.Error {
			_, perr := connector.Call(t.Context(), protocol.MethodPermissionPromptsSet, raw)
			return perr
		},
		"a connector answers for all sessions": func() *protocol.Error {
			_, perr := connector.Call(t.Context(), protocol.MethodRunInputRespond, always)
			return perr
		},
		"a connector sets a session without answering": func() *protocol.Error {
			_, perr := connector.Call(t.Context(), protocol.MethodRunAutoAllowSet, on)
			return perr
		},
		"the assistant sets the member's setting": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodPermissionPromptsSet, raw)
			return perr
		},
		"the assistant answers with always": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodRunInputRespond, sessionAlways)
			return perr
		},
		"the assistant sets a session": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodRunAutoAllowSet, on)
			return perr
		},
		"the assistant launches with allow": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodRunLaunch, launch)
			return perr
		},
		"a connector without the control scope launches with allow": func() *protocol.Error {
			_, perr := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-w", "ChatGPT",
				[]string{ConnectorScopeRead, ConnectorScopeWrite}).Call(t.Context(), protocol.MethodRunLaunch, launch)
			return perr
		},
		"a connector without the control scope answers with always": func() *protocol.Error {
			_, perr := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-w", "ChatGPT",
				[]string{ConnectorScopeRead, ConnectorScopeWrite}).Call(t.Context(), protocol.MethodRunInputRespond, sessionAlways)
			return perr
		},
		"the CLI sets the member's setting": func() *protocol.Error {
			_, perr := cliCall(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow})
			return perr
		},
		"a teammate answers for all sessions on a session they did not launch": func() *protocol.Error {
			_, perr := e.srv.Local(bob.ID).Call(t.Context(), protocol.MethodRunInputRespond, always)
			return perr
		},
	} {
		if perr := call(); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s = %v, want CodeDenied", name, perr)
		}
	}
	if setting, err := e.store.MemberAutoAllow(t.Context(), e.member.ID); err != nil || setting.On {
		t.Fatalf("a refused caller turned the member's setting on (%+v, %v)", setting, err)
	}
	if setting, err := e.store.MemberAutoAllow(t.Context(), bob.ID); err != nil || setting.On {
		t.Fatalf("Bob's setting was turned on from a session he did not launch (%+v, %v)", setting, err)
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("a refused caller turned the session on: %+v", a)
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "acp.answer:") }) {
		t.Fatalf("a refused always still answered: %v", calls)
	}

	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunInputRespond, always); perr != nil {
		t.Fatal(perr)
	}
	a := autoAllowOf(t, e, run.ID)
	if !a.On || a.From != domain.AutoAllowMember || a.SetBy != e.member.ID || a.Source != domain.AutoAllowSourceCard {
		t.Fatalf("after the owner chose all sessions = %+v", a)
	}
	got, perr := callJSON(t, e, e.member.ID, protocol.MethodLaunchDefaultsGet, struct{}{})
	if perr != nil {
		t.Fatal(perr)
	}
	var defaults protocol.LaunchDefaultsResult
	if err := json.Unmarshal(got, &defaults); err != nil {
		t.Fatal(err)
	}
	if defaults.PermissionPrompts.State != protocol.PermissionPromptsAllow || defaults.PermissionPrompts.SetAt == "" || defaults.PermissionPrompts.Sessions != 1 {
		t.Fatalf("the member's setting reads %+v", defaults.PermissionPrompts)
	}

	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowOff, Was: protocol.AutoAllowInherit}); perr != nil {
		t.Fatal(perr)
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("one session set back to ask while the setting is on = %+v", a)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, allow); perr != nil {
		t.Fatal(perr)
	}
	if a := autoAllowOf(t, e, run.ID); a.On || a.From != domain.AutoAllowSession {
		t.Fatalf("repeated allow replaced a later session ask: %+v", a)
	}
	allow.Was = protocol.PermissionPromptsAsk
	ask := protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAsk, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, ask); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, allow); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, ask); perr != nil {
		t.Fatal(perr)
	}
	// The allow sent again after the member turned it off.
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, allow); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, ask); perr != nil {
		t.Fatal(perr)
	}
	stale := protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, stale); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("a set of the member's setting that expects another state = %v, want CodeConflict", perr)
	}
	if setting, err := e.store.MemberAutoAllow(t.Context(), e.member.ID); err != nil || setting.On {
		t.Fatalf("a refused set turned the member's setting on (%+v, %v)", setting, err)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowInherit, Was: protocol.AutoAllowInherit}); perr != nil {
		t.Fatal(perr)
	}
	if a := autoAllowOf(t, e, run.ID); a.On {
		t.Fatalf("after the setting was turned off = %+v", a)
	}
}

// steerEnv is a server that reads workspace access, with Ada, its seeded
// super admin, and Bob, a collaborator granted its workspace and lib.
type steerEnv struct {
	*testEnv
	bob *domain.Member
	lib *domain.Workspace
}

func newSteerEnv(t *testing.T) *steerEnv {
	t.Helper()
	e := &steerEnv{testEnv: newScopedTestEnv(t, nil), lib: &domain.Workspace{Name: "lib", BaseBranch: "main"}}
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	if err := e.db.CreateWorkspace(t.Context(), e.lib); err != nil {
		t.Fatal(err)
	}
	_, e.bob = addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		if err := e.db.GrantWorkspace(t.Context(), ws, e.bob.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// session is a running Enhanced session of Ada's in ws with lib as an
// extra repository, under parent when it is not empty.
func (e *steerEnv) session(t *testing.T, ws domain.WorkspaceID, parent domain.RunID) domain.RunID {
	t.Helper()
	ctx := t.Context()
	r := &domain.Run{WorkspaceID: ws, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if parent == "" {
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	c, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent, RootRunID: parent, TreeKey: string(parent),
		WorkspaceID: ws, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "codex", Mode: domain.LaunchACP,
		Purpose: "help", Task: "help", IdempotencyKey: string(parent), RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	r.ID = c.RunID
	if err := e.db.CreateRunWithID(ctx, r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func (e *steerEnv) choose(t *testing.T, run domain.RunID, by domain.MemberID) {
	t.Helper()
	if err := e.db.SetRunAutoAllow(t.Context(), store.AutoAllowRow{RunID: run, On: true, SetBy: by, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
}

// shown is run's record in run.get, which run.list shows the same.
func (e *steerEnv) shown(t *testing.T, run domain.RunID) protocol.Run {
	t.Helper()
	raw, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run)})
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if raw, perr = callJSON(t, e.testEnv, e.member.ID, protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(r.WorkspaceID)}); perr != nil {
		t.Fatal(perr)
	}
	var list protocol.RunListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Runs, func(r protocol.Run) bool { return r.ID == string(run) })
	if i < 0 || !reflect.DeepEqual(list.Runs[i].AutoAllow, got.Run.AutoAllow) || list.Runs[i].AutoAllowOff != got.Run.AutoAllowOff ||
		list.Runs[i].AutoAllowLostBy != got.Run.AutoAllowLostBy {
		t.Fatalf("run.list does not show what run.get shows: %+v, %q, %q", got.Run.AutoAllow, got.Run.AutoAllowOff, got.Run.AutoAllowLostBy)
	}
	return got.Run
}

// ended fails unless run asks because by's choice ended there: the record
// says so, and the choice the scheduler's automatic answer reads is off.
func (e *steerEnv) ended(t *testing.T, run domain.RunID, by domain.MemberID, when string) {
	t.Helper()
	if r := e.shown(t, run); r.AutoAllow != nil || r.AutoAllowOff != domain.AutoAllowSession || r.AutoAllowLostBy != string(by) {
		t.Fatalf("%s: auto_allow %+v, auto_allow_off %q, auto_allow_lost_by %q; want none, session, %s", when, r.AutoAllow, r.AutoAllowOff, r.AutoAllowLostBy, by)
	}
	if a := autoAllowOf(t, e.testEnv, run); a.On {
		t.Fatalf("%s: a request would be answered on %+v", when, a)
	}
}

// chooseAgain turns run on as Ada, who may steer it, against the off she
// read, and fails unless that answers and clears auto_allow_lost_by.
func (e *steerEnv) chooseAgain(t *testing.T, run domain.RunID, when string) {
	t.Helper()
	if _, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{
		RunID: string(run), State: protocol.AutoAllowOn, Was: protocol.AutoAllowOff}); perr != nil {
		t.Fatalf("%s: %v", when, perr)
	}
	if a := autoAllowOf(t, e.testEnv, run); !a.On || a.SetBy != e.member.ID {
		t.Fatalf("%s: Ada's new choice is not what answers: %+v", when, a)
	}
	if r := e.shown(t, run); r.AutoAllow == nil || r.AutoAllow.SetBy != string(e.member.ID) || r.AutoAllowLostBy != "" {
		t.Fatalf("%s: after Ada chose again, auto_allow %+v, auto_allow_lost_by %q", when, r.AutoAllow, r.AutoAllowLostBy)
	}
}

// Reading a session's record while the member whose choice covers it may
// not steer it ends that choice there for good, in run.get and run.list
// alike: the right given back, with no change through the server to sweep
// for it, the session still asks until a person chooses again.
func TestAReadWhileTheChooserMayNotSteerEndsTheChoice(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	bob := e.bob.ID
	role := func(r domain.Role) func(domain.RunID) error {
		return func(domain.RunID) error { _, err := e.db.SetMemberRole(ctx, bob, r, e.member.ID); return err }
	}
	grant := func(ws domain.WorkspaceID) func(domain.RunID) error {
		return func(domain.RunID) error { return e.db.GrantWorkspace(ctx, ws, bob, e.member.ID) }
	}
	revoke := func(ws domain.WorkspaceID) func(domain.RunID) error {
		return func(domain.RunID) error { return e.db.RevokeWorkspaceGrant(ctx, ws, bob, e.member.ID) }
	}
	protect := func(on bool) func(domain.RunID) error {
		return func(r domain.RunID) error { return e.db.SetRunProtected(ctx, r, on) }
	}
	steerOthers := func(v string) func(domain.RunID) error {
		return func(domain.RunID) error { return e.db.SetWorkspaceSteerOthers(ctx, e.ws.ID, v) }
	}
	for _, c := range []struct {
		lost          string
		lose, restore func(domain.RunID) error
	}{
		{"the session is protected", protect(true), protect(false)},
		{"the workspace keeps steering to admins", steerOthers(domain.SteerOthersAdminsOnly), steerOthers("")},
		{"Bob is a viewer", role(domain.RoleViewer), role(domain.RoleCollaborator)},
		{"Bob's access to the workspace is revoked", revoke(e.ws.ID), grant(e.ws.ID)},
		{"Bob's access to an extra repository's workspace is revoked", revoke(e.lib.ID), grant(e.lib.ID)},
	} {
		run := e.session(t, e.ws.ID, "")
		e.choose(t, run, bob)
		if r := e.shown(t, run); r.AutoAllow == nil || r.AutoAllow.SetBy != string(bob) || r.AutoAllowLostBy != "" {
			t.Fatalf("before %s = %+v, want Bob's choice", c.lost, r.AutoAllow)
		}
		if err := c.lose(run); err != nil {
			t.Fatal(err)
		}
		e.ended(t, run, bob, "read while "+c.lost)
		if err := c.restore(run); err != nil {
			t.Fatal(err)
		}
		e.ended(t, run, bob, "after "+c.lost+" and the right came back")
		e.chooseAgain(t, run, c.lost)
	}

	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	e.choose(t, parent, bob)
	if err := e.db.SetRunProtected(ctx, child, true); err != nil {
		t.Fatal(err)
	}
	e.ended(t, child, bob, "a child protected from Bob read under his choice on its parent")
	if r := e.shown(t, parent); r.AutoAllow == nil || r.AutoAllow.SetBy != string(bob) {
		t.Fatalf("Bob's choice on the parent, which he may steer = %+v", r.AutoAllow)
	}
	if err := e.db.SetRunProtected(ctx, child, false); err != nil {
		t.Fatal(err)
	}
	e.ended(t, child, bob, "the child unprotected")
	e.chooseAgain(t, child, "the child")
}

// noNoteBus is a bus that cannot publish a timeline note that starts with
// prefix.
type noNoteBus struct {
	events.Bus
	prefix string
}

func (b noNoteBus) Publish(ctx context.Context, ev events.Event) (events.Event, error) {
	if note, ok := ev.Payload.(events.TimelinePayload); ok && strings.HasPrefix(note.Message, b.prefix) {
		return events.Event{}, errors.New("event log unavailable")
	}
	return b.Bus.Publish(ctx, ev)
}

// A read that cannot publish the note of the choice it ended still shows
// the session asking and whose choice ended; only the note waits for a
// later look.
func TestAReadShowsAnEndedChoiceWhoseNoteFailed(t *testing.T) {
	e := newSteerEnv(t)
	run := e.session(t, e.ws.ID, "")
	e.choose(t, run, e.bob.ID)
	if err := e.db.SetRunProtected(t.Context(), run, true); err != nil {
		t.Fatal(err)
	}
	bus := e.srv.cfg.Bus
	e.srv.cfg.Bus = noNoteBus{Bus: bus, prefix: "Always allow was turned off: "}
	e.ended(t, run, e.bob.ID, "read while the note cannot be published")
	e.srv.cfg.Bus = bus
	e.ended(t, run, e.bob.ID, "read once it can")
}

// A turn-on whose own note cannot be published still judges the sessions
// it covers at once, and says it was turned on: Alice's setting ends on her
// session that checks out lib, which she may not reach, and Bob's choice on
// a parent on its child protected from him.
func TestATurnOnWhoseNoteFailedStillJudgesWhatItCovers(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	_, alice := addMember(t, e.testEnv, "Alice", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, alice.ID, ada); err != nil {
		t.Fatal(err)
	}
	withLib := &domain.Run{WorkspaceID: e.ws.ID, MemberID: alice.ID, HomeMemberID: alice.ID, Task: "t", Harness: "codex",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(ctx, withLib); err != nil {
		t.Fatal(err)
	}
	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	if err := e.db.SetRunProtected(ctx, child, true); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Bus = noNoteBus{Bus: e.srv.cfg.Bus, prefix: "turned Always allow on"}
	for _, c := range []struct {
		who    domain.MemberID
		method string
		params any
		run    domain.RunID
	}{
		{alice.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
			State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard}, withLib.ID},
		{bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(parent), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit}, child},
	} {
		if _, perr := callJSON(t, e.testEnv, c.who, c.method, c.params); perr == nil || !strings.Contains(perr.Message, "turned Always allow on for") ||
			!strings.Contains(perr.Message, "but record the Always allow change on the timeline") {
			t.Fatalf("%s with its note failing = %v", c.method, perr)
		}
		if a := autoAllowOf(t, e.testEnv, c.run); a.On || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != c.who {
			t.Fatalf("%s: a session its chooser may not steer, before any read: %+v", c.method, a)
		}
	}
}

// A choice `cloudfield-server member role` ended, with no server to note it,
// is on the timeline before the turn-on that replaces it, though no read or
// request came between.
func TestATurnOnNotesTheEndItReplaces(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	run := e.session(t, e.ws.ID, "")
	e.choose(t, run, e.bob.ID)
	for _, r := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if _, err := e.db.SetMemberRole(ctx, e.bob.ID, r, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if err := scheduler.EndLostAutoAllow(ctx, e.db, nil); err != nil {
			t.Fatal(err)
		}
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run, Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close() //nolint:errcheck // test cleanup
	e.chooseAgain(t, run, "after Bob's role went and came back through cloudfield-server")
	for _, want := range []string{"Always allow was turned off: Bob may no longer steer this session", "turned Always allow on"} {
		select {
		case ev := <-sub.Events():
			if note, ok := ev.Payload.(events.TimelinePayload); !ok || !strings.HasPrefix(note.Message, want) {
				t.Fatalf("timeline entry = %+v, want %q", ev.Payload, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no timeline entry %q", want)
		}
	}
}

// inherit on a session judges the choice it then follows at once, whatever
// the session's status: Ada's closed subsession, protected from Bob, follows
// Bob's choice on its live parent once its own off is removed, and asks
// when unprotected and reopened.
func TestInheritJudgesTheChoiceItExposes(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	e.choose(t, parent, bob)
	if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: child, SetBy: ada, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunProtected(ctx, child, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, child, domain.RunCompleted, "done", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, perr := callJSON(t, e.testEnv, ada, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{
		RunID: string(child), State: protocol.AutoAllowInherit, Was: protocol.AutoAllowOff}); perr != nil {
		t.Fatal(perr)
	}
	if a := autoAllowOf(t, e.testEnv, child); a.On || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob {
		t.Fatalf("a closed subsession protected from Bob, after inherit, before any read: %+v", a)
	}
	if err := e.db.SetRunProtected(ctx, child, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, child, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	e.ended(t, child, bob, "the subsession unprotected and reopened")
}

// A read of a session that is not running publishes the note of an end no
// look published yet, here one cloudfield-server member role wrote.
func TestAReadOfAClosedSessionNotesItsEnd(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	run := e.session(t, e.ws.ID, "")
	e.choose(t, run, e.bob.ID)
	if _, err := e.db.UpdateRunStatus(ctx, run, domain.RunInterrupted, "server restarted", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SetMemberRole(ctx, e.bob.ID, domain.RoleViewer, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.EndLostAutoAllow(ctx, e.db, nil); err != nil {
		t.Fatal(err)
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run, Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close() //nolint:errcheck // test cleanup
	if _, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run)}); perr != nil {
		t.Fatal(perr)
	}
	select {
	case ev := <-sub.Events():
		if note, ok := ev.Payload.(events.TimelinePayload); !ok || note.Message != "Always allow was turned off: Bob may no longer steer this session" {
			t.Fatalf("timeline entry = %+v", ev.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading the interrupted session did not note the end")
	}
}

// unreadableRun is a store that cannot read one session.
type unreadableRun struct {
	store.Store
	run domain.RunID
}

func (u unreadableRun) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == u.run {
		return nil, errors.New("disk I/O error at page 7")
	}
	return u.Store.GetRun(ctx, id)
}

// The sweep after a change runs over every workspace. When it fails on a
// session in one the caller may not see, the caller is told their change
// was made and the sweep failed, with neither that session nor the store's
// words.
func TestASweepErrorNamesNothingTheCallerMayNotSee(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	_, cy := addMember(t, e.testEnv, "Cy", domain.RoleAdmin, false)
	cyws := &domain.Workspace{Name: "cy", BaseBranch: "main", OwnerID: cy.ID}
	if err := e.db.CreateWorkspace(ctx, cyws); err != nil {
		t.Fatal(err)
	}
	run := e.session(t, e.ws.ID, "")
	e.choose(t, run, e.bob.ID)
	e.srv.cfg.Store = unreadableRun{Store: e.srv.cfg.Store, run: run}
	_, perr := callJSON(t, e.testEnv, cy.ID, protocol.MethodWorkspaceSettings, protocol.WorkspaceSettingsParams{
		WorkspaceID: string(cyws.ID), SteerOthers: new(domain.SteerOthersAdminsOnly)})
	if perr == nil || !strings.Contains(perr.Message, "steer_others is changed, but") || !strings.Contains(perr.Message, "server log") ||
		!strings.Contains(perr.Message, "a closed one only at a later sweep while the right is still lost") ||
		strings.Contains(perr.Message, string(run)) || strings.Contains(perr.Message, "page 7") {
		t.Fatalf("workspace.settings with the sweep failing on a session Cy may not see = %v", perr)
	}
	if ws, err := e.db.GetWorkspace(ctx, cyws.ID); err != nil || ws.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("steer_others = %q, %v", ws.SteerOthers, err)
	}
}

// Every change through the server that takes the right to steer a session
// from the member whose choice covers it ends that choice before the call
// returns. Then the right comes back through the server too, with no read
// or request between, and finds no choice to bring back: the session asks
// until a person who may steer it chooses again. A handoff's own off stands
// in for it, and a closed session that is reopened asks too.
func TestEveryLostRightToSteerEndsTheChoice(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	_, cy := addMember(t, e.testEnv, "Cy", domain.RoleAdmin, false)
	cyws := &domain.Workspace{Name: "cy", BaseBranch: "main", OwnerID: cy.ID}
	if err := e.db.CreateWorkspace(ctx, cyws); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(ctx, e.lib.ID, cy.ID, ada); err != nil {
		t.Fatal(err)
	}
	call := func(method string, params any) func(domain.RunID) error {
		return func(domain.RunID) error {
			if _, perr := callJSON(t, e.testEnv, ada, method, params); perr != nil {
				return perr
			}
			return nil
		}
	}
	protect := func(on bool) func(domain.RunID) error {
		return func(run domain.RunID) error {
			return call(protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(run), Protected: on})(run)
		}
	}
	role := func(id domain.MemberID, r domain.Role) func(domain.RunID) error {
		return call(protocol.MethodMemberRole, protocol.MemberRoleParams{MemberID: string(id), Role: string(r)})
	}
	access := func(method string, ws domain.WorkspaceID) func(domain.RunID) error {
		if method == protocol.MethodWorkspaceAccessGrant {
			return call(method, protocol.WorkspaceAccessGrantParams{WorkspaceID: string(ws), MemberIDs: []string{string(bob)}})
		}
		return call(method, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(ws), MemberID: string(bob)})
	}
	steerOthers := func(v string) func(domain.RunID) error {
		return call(protocol.MethodWorkspaceSettings, protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), SteerOthers: &v})
	}
	owner := func(id domain.MemberID) func(domain.RunID) error {
		return call(protocol.MethodWorkspaceOwnerSet, protocol.WorkspaceOwnerSetParams{WorkspaceID: string(cyws.ID), MemberID: string(id)})
	}
	handoff := func(to domain.MemberID) func(domain.RunID) error {
		return func(run domain.RunID) error { return e.db.TransferRun(ctx, run, to) }
	}
	for _, c := range []struct {
		lost          string
		ws            domain.WorkspaceID
		protected     bool
		chooser       domain.MemberID
		lose, restore func(domain.RunID) error
		// endedBy is whom the session's off names: the chooser, or nobody
		// after a handoff, whose off it is.
		endedBy domain.MemberID
	}{
		{"Bob is a viewer", e.ws.ID, false, bob, role(bob, domain.RoleViewer), role(bob, domain.RoleCollaborator), bob},
		{"the owner protects the session", e.ws.ID, false, bob, protect(true), protect(false), bob},
		{"the workspace keeps steering to admins", e.ws.ID, false, bob, steerOthers(domain.SteerOthersAdminsOnly), steerOthers(""), bob},
		{"Bob's access to the workspace is revoked", e.ws.ID, false, bob,
			access(protocol.MethodWorkspaceAccessRevoke, e.ws.ID), access(protocol.MethodWorkspaceAccessGrant, e.ws.ID), bob},
		{"Bob's access to an extra repository's workspace is revoked", e.ws.ID, false, bob,
			access(protocol.MethodWorkspaceAccessRevoke, e.lib.ID), access(protocol.MethodWorkspaceAccessGrant, e.lib.ID), bob},
		{"Cy no longer owns the workspace of a protected session", cyws.ID, true, cy.ID, owner(ada), owner(cy.ID), cy.ID},
		{"the session is handed to Bob and back", e.ws.ID, false, bob, handoff(bob), handoff(ada), ""},
	} {
		run := e.session(t, c.ws, "")
		if err := e.db.SetRunProtected(ctx, run, c.protected); err != nil {
			t.Fatal(err)
		}
		e.choose(t, run, c.chooser)
		if err := c.lose(run); err != nil {
			t.Fatalf("%s: %v", c.lost, err)
		}
		if err := c.restore(run); err != nil {
			t.Fatalf("%s: %v", c.lost, err)
		}
		source := domain.AutoAllowSourceSteerLost
		if c.endedBy == "" {
			source = domain.AutoAllowSourceHandoff
		}
		if a := autoAllowOf(t, e.testEnv, run); a.On || a.From != domain.AutoAllowSession || a.SetBy != c.endedBy || a.Source != source {
			t.Fatalf("after %s and back, before any read: %+v", c.lost, a)
		}
		e.ended(t, run, c.endedBy, "after "+c.lost+" and back")
		e.chooseAgain(t, run, c.lost)
	}

	closed := e.session(t, e.ws.ID, "")
	e.choose(t, closed, bob)
	if _, err := e.db.UpdateRunStatus(ctx, closed, domain.RunInterrupted, "server restarted", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if err := role(bob, r)(closed); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.UpdateRunStatus(ctx, closed, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a := autoAllowOf(t, e.testEnv, closed); a.On || a.SetBy != bob || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("an interrupted session reopened after Bob's role went and came back, before any read: %+v", a)
	}
	e.ended(t, closed, bob, "an interrupted session reopened after Bob's role went and came back")
	e.chooseAgain(t, closed, "the reopened session")

	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	e.choose(t, parent, bob)
	if err := protect(true)(child); err != nil {
		t.Fatal(err)
	}
	if err := protect(false)(child); err != nil {
		t.Fatal(err)
	}
	e.ended(t, child, bob, "a child protected from Bob and unprotected under his choice on its parent")
	if r := e.shown(t, parent); r.AutoAllow == nil || r.AutoAllow.SetBy != string(bob) {
		t.Fatalf("Bob's choice on the parent, which he may steer = %+v", r.AutoAllow)
	}
	e.chooseAgain(t, child, "the child")

	// Bob's setting covers his own session. Turning it on again after his
	// role came back does not bring back what his lost role ended.
	setting := func(state, was string) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, bob, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
			State: state, Was: was, Client: protocol.ClientDashboard}); perr != nil {
			t.Fatal(perr)
		}
	}
	own := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob, HomeMemberID: bob, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, own); err != nil {
		t.Fatal(err)
	}
	setting(protocol.PermissionPromptsAllow, protocol.PermissionPromptsAllow)
	if a := autoAllowOf(t, e.testEnv, own.ID); !a.On || a.From != domain.AutoAllowMember {
		t.Fatalf("Bob's setting on his session = %+v", a)
	}
	for _, r := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if err := role(bob, r)(own.ID); err != nil {
			t.Fatal(err)
		}
	}
	setting(protocol.PermissionPromptsAsk, protocol.PermissionPromptsAllow)
	setting(protocol.PermissionPromptsAllow, protocol.PermissionPromptsAsk)
	e.ended(t, own.ID, bob, "Bob's own session after his role came back and he turned his setting on again")
	e.chooseAgain(t, own.ID, "Bob's own session")

	_, dee := addMember(t, e.testEnv, "Dee", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, dee.ID, ada); err != nil {
			t.Fatal(err)
		}
	}
	run := e.session(t, e.ws.ID, "")
	e.choose(t, run, dee.ID)
	if err := call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(dee.ID)})(run); err != nil {
		t.Fatal(err)
	}
	if a := autoAllowOf(t, e.testEnv, run); a.On || a.SetBy != dee.ID {
		t.Fatalf("after Dee was removed, before any read: %+v", a)
	}
	e.ended(t, run, dee.ID, "after Dee was removed")
	e.chooseAgain(t, run, "after Dee was removed")
}

// cancelAtCommit cancels the request it serves once the write that takes
// a right to steer away has committed, as a caller whose connection closes
// right then does.
// With reports, SetWorkspaceSteerOthers, one statement, then returns the
// cancelled request's error though it saved the row.
type cancelAtCommit struct {
	store.Store
	cancel  context.CancelFunc
	reports bool
}

func (c cancelAtCommit) SetMemberRole(ctx context.Context, id domain.MemberID, role domain.Role, by domain.MemberID) (domain.Role, error) {
	defer c.cancel()
	return c.Store.SetMemberRole(ctx, id, role, by)
}

func (c cancelAtCommit) SetWorkspaceSteerOthers(ctx context.Context, id domain.WorkspaceID, steerOthers string) error {
	if err := c.Store.SetWorkspaceSteerOthers(ctx, id, steerOthers); err != nil {
		return err
	}
	c.cancel()
	if c.reports {
		return ctx.Err()
	}
	return nil
}

func (c cancelAtCommit) RevokeWorkspaceGrant(ctx context.Context, ws domain.WorkspaceID, member, by domain.MemberID) error {
	defer c.cancel()
	return c.Store.RevokeWorkspaceGrant(ctx, ws, member, by)
}

func (c cancelAtCommit) SetWorkspaceOwner(ctx context.Context, ws domain.WorkspaceID, owner, by domain.MemberID) (domain.MemberID, error) {
	defer c.cancel()
	return c.Store.SetWorkspaceOwner(ctx, ws, owner, by)
}

// cancelAtProtect is cancelAtCommit for protecting a session. With
// reports, Protect then fails as its publications on the cancelled
// request do.
type cancelAtProtect struct {
	RoomService
	cancel  context.CancelFunc
	reports bool
}

func (c cancelAtProtect) Protect(ctx context.Context, run domain.RunID, by domain.MemberID) error {
	if err := c.RoomService.Protect(ctx, run, by); err != nil {
		return err
	}
	c.cancel()
	if c.reports {
		return ctx.Err()
	}
	return nil
}

// A request that takes a right to steer away runs its steps after the
// commit to the end, even when the caller's connection closes right after
// the change is committed.
func TestAnAccessChangesPostCommitStepsRunAfterTheCallerDisconnects(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	_, cy := addMember(t, e.testEnv, "Cy", domain.RoleAdmin, false)
	cyws := &domain.Workspace{Name: "cy", BaseBranch: "main", OwnerID: cy.ID}
	if err := e.db.CreateWorkspace(ctx, cyws); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(ctx, e.lib.ID, cy.ID, ada); err != nil {
		t.Fatal(err)
	}
	st, rooms := e.srv.cfg.Store, e.srv.cfg.Services.Rooms
	for _, c := range []struct {
		lost      string
		ws        domain.WorkspaceID
		protected bool
		chooser   domain.MemberID
		method    string
		params    any
		// reports is whether the change returns the cancelled request's
		// error after its commit.
		reports bool
	}{
		{"Bob is a viewer", e.ws.ID, false, bob, protocol.MethodMemberRole,
			protocol.MemberRoleParams{MemberID: string(bob), Role: string(domain.RoleViewer)}, false},
		{"the workspace keeps steering to admins", e.ws.ID, false, bob, protocol.MethodWorkspaceSettings,
			protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), SteerOthers: new(domain.SteerOthersAdminsOnly)}, false},
		{"the workspace keeps steering to admins, its write reporting an error", e.ws.ID, false, bob, protocol.MethodWorkspaceSettings,
			protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), SteerOthers: new(domain.SteerOthersAdminsOnly)}, true},
		{"Bob's access to the workspace is revoked", e.ws.ID, false, bob, protocol.MethodWorkspaceAccessRevoke,
			protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(bob)}, false},
		{"Cy no longer owns the workspace of a protected session", cyws.ID, true, cy.ID, protocol.MethodWorkspaceOwnerSet,
			protocol.WorkspaceOwnerSetParams{WorkspaceID: string(cyws.ID), MemberID: string(ada)}, false},
		{"the owner protects the session", e.ws.ID, false, bob, protocol.MethodRunProtect, nil, false},
		{"the owner protects the session, which publishes after the commit", e.ws.ID, false, bob, protocol.MethodRunProtect, nil, true},
	} {
		t.Run(c.lost, func(t *testing.T) {
			if _, err := e.db.SetMemberRole(ctx, bob, domain.RoleCollaborator, ada); err != nil {
				t.Fatal(err)
			}
			for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
				if err := e.db.GrantWorkspace(ctx, ws, bob, ada); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.db.SetWorkspaceSteerOthers(ctx, e.ws.ID, ""); err != nil {
				t.Fatal(err)
			}
			run := e.session(t, c.ws, "")
			if err := e.db.SetRunProtected(ctx, run, c.protected); err != nil {
				t.Fatal(err)
			}
			if err := scheduler.ChooserMaySteer(ctx, e.db, c.chooser, run); err != nil {
				t.Fatalf("before the change, %s may not steer the session: %v", c.chooser, err)
			}
			e.choose(t, run, c.chooser)
			params := c.params
			if params == nil {
				params = protocol.RunProtectParams{RunID: string(run), Protected: true}
			}
			raw, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			reqCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			e.srv.cfg.Store = cancelAtCommit{Store: st, cancel: cancel, reports: c.reports}
			e.srv.cfg.Services.Rooms = cancelAtProtect{RoomService: rooms, cancel: cancel, reports: c.reports}
			_, _ = e.srv.Local(ada).Call(reqCtx, c.method, raw)
			e.srv.cfg.Store, e.srv.cfg.Services.Rooms = st, rooms
			if reqCtx.Err() == nil {
				t.Fatal("the change did not commit")
			}
			if a := autoAllowOf(t, e.testEnv, run); a.On || a.SetBy != c.chooser || a.Source != domain.AutoAllowSourceSteerLost {
				t.Fatalf("after %s, the caller gone at the commit, before any read: %+v", c.lost, a)
			}
		})
	}
}

// A connector granted only the write scope may unprotect a session, as the
// session lifecycle tool does, but that gives back nothing a person chose:
// Bob's choice, ended when Ada protected her session, stays off until Bob
// turns it on again.
func TestAConnectorUnprotectingASessionDoesNotBringBackAChoice(t *testing.T) {
	e := newSteerEnv(t)
	ada, bob := e.member.ID, e.bob.ID
	run := e.session(t, e.ws.ID, "")
	set := func(by domain.MemberID, was string) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, by, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{
			RunID: string(run), State: protocol.AutoAllowOn, Was: was}); perr != nil {
			t.Fatal(perr)
		}
	}
	set(bob, protocol.AutoAllowInherit)
	if _, perr := callJSON(t, e.testEnv, ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(run), Protected: true}); perr != nil {
		t.Fatal(perr)
	}
	e.ended(t, run, bob, "Ada protected her session")
	raw, err := json.Marshal(protocol.RunProtectParams{RunID: string(run)})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.ConnectorLocal(ConnectorGrant{Member: ada}, "con-test", "ChatGPT", []string{ConnectorScopeWrite}).
		Call(t.Context(), protocol.MethodRunProtect, raw); perr != nil {
		t.Fatalf("a write-scope connector unprotecting the session = %v", perr)
	}
	if r, err := e.db.GetRun(t.Context(), run); err != nil || r.Protected {
		t.Fatalf("after the connector's call: protected %v, %v", r.Protected, err)
	}
	e.ended(t, run, bob, "a connector unprotected the session")
	set(bob, protocol.AutoAllowOff)
	if a := autoAllowOf(t, e.testEnv, run); !a.On || a.SetBy != bob {
		t.Fatalf("Bob's new choice is not what answers: %+v", a)
	}
	if r := e.shown(t, run); r.AutoAllow == nil || r.AutoAllow.SetBy != string(bob) || r.AutoAllowLostBy != "" {
		t.Fatalf("after Bob chose again: auto_allow %+v, auto_allow_lost_by %q", r.AutoAllow, r.AutoAllowLostBy)
	}
}

// Alice's setting covers two of her sessions. Losing the right to steer
// one, through the extra repository only it checks out, ends the setting
// there alone. Her right given back, and her setting turned off and on
// again, that session still asks until she chooses on it.
// workspace.access.revoke refuses this revocation while her session there
// is open, so it is made in the store, as a server that was down or
// `cloudfield-server` could, and a read finds it.
func TestLosingTheRightToSteerOneSessionEndsTheSettingThereAlone(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	_, alice := addMember(t, e.testEnv, "Alice", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, alice.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	session := func(extras []domain.RunRepo) domain.RunID {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: alice.ID, HomeMemberID: alice.ID, Task: "t", Harness: "codex",
			Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Extras: extras}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	withLib := session([]domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}})
	plain := session(nil)
	setting := func(state, was string) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, alice.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
			State: state, Was: was, Client: protocol.ClientDashboard}); perr != nil {
			t.Fatal(perr)
		}
	}
	covered := func(run domain.RunID, when string) {
		t.Helper()
		if r := e.shown(t, run); r.AutoAllow == nil || r.AutoAllow.From != domain.AutoAllowMember || r.AutoAllow.SetBy != string(alice.ID) {
			t.Fatalf("%s: auto_allow %+v, want Alice's setting", when, r.AutoAllow)
		}
	}
	setting(protocol.PermissionPromptsAllow, protocol.PermissionPromptsAllow)
	covered(withLib, "before")
	covered(plain, "before")
	if err := e.db.RevokeWorkspaceGrant(ctx, e.lib.ID, alice.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.ended(t, withLib, alice.ID, "Alice lost lib")
	covered(plain, "the session without lib, after Alice lost lib")
	if _, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodWorkspaceAccessGrant, protocol.WorkspaceAccessGrantParams{
		WorkspaceID: string(e.lib.ID), MemberIDs: []string{string(alice.ID)}}); perr != nil {
		t.Fatal(perr)
	}
	e.ended(t, withLib, alice.ID, "Alice was granted lib again")
	setting(protocol.PermissionPromptsAsk, protocol.PermissionPromptsAllow)
	setting(protocol.PermissionPromptsAllow, protocol.PermissionPromptsAsk)
	e.ended(t, withLib, alice.ID, "Alice turned her setting off and on again")
	covered(plain, "the session without lib, after the setting was turned on again")
	if _, perr := callJSON(t, e.testEnv, alice.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{
		RunID: string(withLib), State: protocol.AutoAllowOn, Was: protocol.AutoAllowOff}); perr != nil {
		t.Fatal(perr)
	}
	if r := e.shown(t, withLib); r.AutoAllow == nil || r.AutoAllow.From != domain.AutoAllowSession || r.AutoAllow.SetBy != string(alice.ID) || r.AutoAllowLostBy != "" {
		t.Fatalf("after Alice chose on the session: auto_allow %+v, auto_allow_lost_by %q", r.AutoAllow, r.AutoAllowLostBy)
	}
	if a := autoAllowOf(t, e.testEnv, withLib); !a.On {
		t.Fatalf("Alice's new choice does not answer: %+v", a)
	}
}

// A session switched to Standard is judged like any other: a choice whose
// member lost the right to steer it while it was Standard, by a protection
// its owner lifted again or a role given back, is ended, and the session
// switched back to Enhanced asks.
func TestAStandardSessionsChoiceEndsWhenItsMemberMayNotSteer(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	mode := func(run domain.RunID, m domain.LaunchMode) {
		t.Helper()
		if err := e.db.SetRunMode(ctx, run, m, m == domain.LaunchACP); err != nil {
			t.Fatal(err)
		}
	}
	call := func(by domain.MemberID, method string, params any) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, by, method, params); perr != nil {
			t.Fatalf("%s: %v", method, perr)
		}
	}
	lost := func(run domain.RunID, when string) {
		t.Helper()
		if a := autoAllowOf(t, e.testEnv, run); a.On || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob {
			t.Fatalf("%s, before any read: %+v", when, a)
		}
		e.ended(t, run, bob, when)
	}

	run := e.session(t, e.ws.ID, "")
	call(bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit})
	mode(run, domain.LaunchTUI)
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(run), Protected: true})
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(run)})
	mode(run, domain.LaunchACP)
	lost(run, "protected and unprotected while Standard, then switched back")

	call(bob, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
		State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard})
	own := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob, HomeMemberID: bob, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, own); err != nil {
		t.Fatal(err)
	}
	for _, r := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		call(ada, protocol.MethodMemberRole, protocol.MemberRoleParams{MemberID: string(bob), Role: string(r)})
	}
	mode(own.ID, domain.LaunchACP)
	lost(own.ID, "Bob's Standard session under his setting, after his role went and came back, switched to Enhanced")
}

// Turning a session on again does not erase the end of a choice on a
// session under it: Bob's choice ended on a child protected from him, and
// his new choice on the parent leaves the child asking once it is
// unprotected.
func TestTurningAParentOnKeepsAChildsEndedChoice(t *testing.T) {
	e := newSteerEnv(t)
	ada, bob := e.member.ID, e.bob.ID
	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	call := func(by domain.MemberID, method string, params any) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, by, method, params); perr != nil {
			t.Fatalf("%s: %v", method, perr)
		}
	}
	call(bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(parent), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit})
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(child), Protected: true})
	call(bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(parent), State: protocol.AutoAllowOn, Was: protocol.AutoAllowOn})
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(child)})
	if a := autoAllowOf(t, e.testEnv, child); a.On || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob {
		t.Fatalf("the child after Bob turned its parent on again and it was unprotected, before any read: %+v", a)
	}
}

// Only a turn-on of the session removes the off that ended a lost choice:
// an off sent on it changes nothing, inherit is refused, and so the owner
// turning their own setting on later does not cover it.
func TestOnlyATurnOnRemovesAnEndedChoice(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	bob := e.bob.ID
	_, alice := addMember(t, e.testEnv, "Alice", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, alice.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	call := func(by domain.MemberID, method string, params any) *protocol.Error {
		t.Helper()
		_, perr := callJSON(t, e.testEnv, by, method, params)
		return perr
	}
	must := func(perr *protocol.Error) {
		t.Helper()
		if perr != nil {
			t.Fatal(perr)
		}
	}
	session := func() domain.RunID {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: alice.ID, HomeMemberID: alice.ID, Task: "t", Harness: "codex",
			Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		must(call(bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(r.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit}))
		must(call(alice.ID, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(r.ID), Protected: true}))
		must(call(alice.ID, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(r.ID)}))
		return r.ID
	}
	offed, inherited := session(), session()
	must(call(alice.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(offed), State: protocol.AutoAllowOff, Was: protocol.AutoAllowOff}))
	perr := call(alice.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(inherited), State: protocol.AutoAllowInherit, Was: protocol.AutoAllowOff})
	if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "turn Always allow on for it, or leave it asking") {
		t.Fatalf("inherit on a session whose choice ended = %v", perr)
	}
	must(call(alice.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
		State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard}))
	for _, run := range []domain.RunID{offed, inherited} {
		if a := autoAllowOf(t, e.testEnv, run); a.On || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob {
			t.Fatalf("after Alice turned her setting on: %+v", a)
		}
	}
}

// A turn-on judges at once every session it covers: one its chooser may
// not steer then ends there, so a right given back later arms nothing.
// Alice turns her setting on while she cannot reach lib, which her closed
// session checks out; Bob turns a parent on while its child is protected
// from him.
func TestATurnOnEndsItAtOnceWhereItsChooserMayNotSteer(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	_, alice := addMember(t, e.testEnv, "Alice", domain.RoleCollaborator, false)
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		if err := e.db.GrantWorkspace(ctx, ws, alice.ID, ada); err != nil {
			t.Fatal(err)
		}
	}
	call := func(by domain.MemberID, method string, params any) {
		t.Helper()
		if _, perr := callJSON(t, e.testEnv, by, method, params); perr != nil {
			t.Fatalf("%s: %v", method, perr)
		}
	}
	ended := func(run domain.RunID, by domain.MemberID, when string) {
		t.Helper()
		if a := autoAllowOf(t, e.testEnv, run); a.On || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != by {
			t.Fatalf("%s, before any read: %+v", when, a)
		}
	}

	closed := &domain.Run{WorkspaceID: e.ws.ID, MemberID: alice.ID, HomeMemberID: alice.ID, Task: "t", Harness: "codex",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunInterrupted,
		Extras: []domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(ctx, closed); err != nil {
		t.Fatal(err)
	}
	call(ada, protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.lib.ID), MemberID: string(alice.ID)})
	call(alice.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
		State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard})
	call(ada, protocol.MethodWorkspaceAccessGrant, protocol.WorkspaceAccessGrantParams{WorkspaceID: string(e.lib.ID), MemberIDs: []string{string(alice.ID)}})
	if _, err := e.db.UpdateRunStatus(ctx, closed.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	ended(closed.ID, alice.ID, "Alice's closed session, regranted and reopened after she turned her setting on without lib")

	parent := e.session(t, e.ws.ID, "")
	child := e.session(t, e.ws.ID, parent)
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(child), Protected: true})
	call(bob, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(parent), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit})
	call(ada, protocol.MethodRunProtect, protocol.RunProtectParams{RunID: string(child)})
	ended(child, bob, "a child protected from Bob when he turned its parent on, then unprotected")
}

// An answer with always for all my sessions on the card of a session that
// the setting does not then decide for turns that session on too: its owner
// chose there, and may answer it. Here its own choice ended, or another
// person turned its parent off or on.
func TestAnAlwaysMemberAnswerTurnsOnTheSessionItWasGivenOn(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	ctx := t.Context()
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	set := func(run domain.RunID, on bool, by domain.MemberID) {
		t.Helper()
		if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run, On: on, SetBy: by, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	child := func(parent domain.RunID) domain.RunID {
		t.Helper()
		c, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent, RootRunID: parent, TreeKey: string(parent),
			WorkspaceID: e.ws.ID, OwnerID: ada, AccountID: ada, Harness: "codex", Mode: domain.LaunchACP,
			Purpose: "help", Task: "help", IdempotencyKey: string(parent), RequestHash: "h"})
		if err != nil {
			t.Fatal(err)
		}
		r := &domain.Run{ID: c.RunID, WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.db.CreateRunWithID(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	answer := func(run domain.RunID, when string) {
		t.Helper()
		pendingPermission(e, run)
		always, err := json.Marshal(protocol.RunInputRespondParams{RunID: string(run), RequestID: "r1", OptionID: "allow",
			Always: protocol.AlwaysMember, Client: protocol.ClientDashboard})
		if err != nil {
			t.Fatal(err)
		}
		if _, perr := e.srv.Local(ada).Call(ctx, protocol.MethodRunInputRespond, always); perr != nil {
			t.Fatalf("%s: %v", when, perr)
		}
		if a := autoAllowOf(t, e, run); !a.On || a.From != domain.AutoAllowSession || a.SetBy != ada {
			t.Fatalf("%s, after its owner answered with always for all their sessions on its card: %+v", when, a)
		}
	}

	set(run.ID, true, bob.ID)
	if err := e.db.EndRunAutoAllow(ctx, run.ID, autoAllowOf(t, e, run.ID), time.Now()); err != nil {
		t.Fatal(err)
	}
	answer(run.ID, "a session whose choice ended")

	off := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, off); err != nil {
		t.Fatal(err)
	}
	set(off.ID, false, bob.ID)
	answer(child(off.ID), "a subsession of a session Bob turned off")

	bobs := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, bobs); err != nil {
		t.Fatal(err)
	}
	set(bobs.ID, true, bob.ID)
	answer(child(bobs.ID), "a subsession of a session Bob turned on")
}
