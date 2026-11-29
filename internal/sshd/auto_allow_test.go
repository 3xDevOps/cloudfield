package sshd

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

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
	background, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "t", Mode: string(domain.LaunchHeadless), PermissionPrompts: protocol.PermissionPromptsAsk})
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunLaunch, background); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("a background launch with permission_prompts = %v, want CodeInvalidParams", perr)
	}
	terminal, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "t", Mode: string(domain.LaunchTUI), PermissionPrompts: protocol.PermissionPromptsAllow})
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunLaunch, terminal); perr == nil || perr.Code != protocol.CodeInvalidParams ||
		!strings.Contains(perr.Message, "needs an Enhanced session") {
		t.Fatalf("a standard launch with permission_prompts allow = %v, want it refused", perr)
	}
}

func TestOnlyADashboardSetsAutoAllowForAllSessions(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	pendingPermission(e, run.ID)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	allow := protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAsk, Client: protocol.ClientDashboard}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	raw, _ := json.Marshal(allow)
	always, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysMember, Client: protocol.ClientDashboard})
	sessionAlways, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysSession})
	on, _ := json.Marshal(protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit})
	launch, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "t", PermissionPrompts: protocol.PermissionPromptsAllow})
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
			_, perr := cliCall(t, e, e.member.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAllow, Was: protocol.PermissionPromptsAsk})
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

// A choice whose member may not steer the session now is shown, marked
// suspended, with who made it: a session that answers again the moment
// they may must not read as one that asks.
func TestASuspendedChoiceIsShownNotHidden(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowOn, Was: protocol.AutoAllowInherit}); perr != nil {
		t.Fatal(perr)
	}
	shown := func() *protocol.AutoAllow {
		t.Helper()
		raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatal(perr)
		}
		var got protocol.RunResult
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got.Run.AutoAllow
	}
	if a := shown(); a == nil || a.Suspended || a.SetBy != string(bob.ID) {
		t.Fatalf("while Bob may steer = %+v", a)
	}
	if err := e.store.SetRunProtected(t.Context(), run.ID, true); err != nil {
		t.Fatal(err)
	}
	if a := shown(); a == nil || !a.Suspended || a.SetBy != string(bob.ID) || a.From != domain.AutoAllowSession {
		t.Fatalf("while the session is protected from Bob = %+v, want his choice shown as suspended", a)
	}
	// The owner turns it off against what the record shows.
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunAutoAllowSet, protocol.RunAutoAllowSetParams{RunID: string(run.ID), State: protocol.AutoAllowOff, Was: protocol.AutoAllowOn}); perr != nil {
		t.Fatal(perr)
	}
	if a := shown(); a != nil {
		t.Fatalf("after the owner turned it off = %+v", a)
	}
}

// Every way the member who chose loses the right to steer the session
// shows the choice suspended, in run.get and run.list alike, and giving
// that right back shows it answering again. The automatic answer reads the
// same check, scheduler.ChooserMaySteer, so it answers nothing exactly
// while the record says suspended. A handoff, even one that gives the
// right back, and a removal leave nothing that answers again.
func TestEveryLostRightToSteerSuspendsTheChoice(t *testing.T) {
	e := newScopedTestEnv(t, nil)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lib := &domain.Workspace{Name: "lib", BaseBranch: "main"}
	must(e.db.CreateWorkspace(ctx, lib))
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	grant := func(ws domain.WorkspaceID) func() error {
		return func() error { return e.db.GrantWorkspace(ctx, ws, bob.ID, e.member.ID) }
	}
	revoke := func(ws domain.WorkspaceID) func() error {
		return func() error { return e.db.RevokeWorkspaceGrant(ctx, ws, bob.ID, e.member.ID) }
	}
	role := func(r domain.Role) func() error {
		return func() error { _, err := e.db.SetMemberRole(ctx, bob.ID, r, e.member.ID); return err }
	}
	must(grant(e.ws.ID)())
	must(grant(lib.ID)())
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	must(e.db.CreateRun(ctx, run))
	choose := func() {
		t.Helper()
		must(e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: bob.ID, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}))
	}
	shown := func() (*protocol.AutoAllow, string) {
		t.Helper()
		raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatal(perr)
		}
		var got protocol.RunResult
		must(json.Unmarshal(raw, &got))
		if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID)}); perr != nil {
			t.Fatal(perr)
		}
		var list protocol.RunListResult
		must(json.Unmarshal(raw, &list))
		i := slices.IndexFunc(list.Runs, func(r protocol.Run) bool { return r.ID == string(run.ID) })
		if i < 0 || !reflect.DeepEqual(list.Runs[i].AutoAllow, got.Run.AutoAllow) || list.Runs[i].AutoAllowOff != got.Run.AutoAllowOff {
			t.Fatalf("run.list does not show what run.get shows: %+v", got.Run.AutoAllow)
		}
		return got.Run.AutoAllow, got.Run.AutoAllowOff
	}
	choose()
	for _, c := range []struct {
		lost          string
		lose, restore func() error
	}{
		{"the session is protected", func() error { return e.db.SetRunProtected(ctx, run.ID, true) }, func() error { return e.db.SetRunProtected(ctx, run.ID, false) }},
		{"the workspace keeps steering to admins", func() error { return e.db.SetWorkspaceSteerOthers(ctx, e.ws.ID, domain.SteerOthersAdminsOnly) },
			func() error { return e.db.SetWorkspaceSteerOthers(ctx, e.ws.ID, "") }},
		{"Bob is a viewer", role(domain.RoleViewer), role(domain.RoleCollaborator)},
		{"Bob's access to the workspace is revoked", revoke(e.ws.ID), grant(e.ws.ID)},
		{"Bob's access to an extra repository's workspace is revoked", revoke(lib.ID), grant(lib.ID)},
	} {
		if a, _ := shown(); a == nil || a.Suspended || a.SetBy != string(bob.ID) {
			t.Fatalf("before %s = %+v, want Bob's choice answering", c.lost, a)
		}
		must(c.lose())
		if a, _ := shown(); a == nil || !a.Suspended || a.SetBy != string(bob.ID) || a.From != domain.AutoAllowSession {
			t.Errorf("while %s = %+v, want Bob's choice suspended", c.lost, a)
		}
		must(c.restore())
	}
	if a, _ := shown(); a == nil || a.Suspended {
		t.Fatalf("with every right given back = %+v, want Bob's choice answering", a)
	}

	must(e.db.SetRunProtected(ctx, run.ID, true))
	must(e.db.TransferRun(ctx, run.ID, bob.ID))
	if a, off := shown(); a != nil || off != domain.AutoAllowSession {
		t.Fatalf("after a handoff to Bob = %+v, %q; want the handoff's off", a, off)
	}
	must(e.db.TransferRun(ctx, run.ID, e.member.ID))
	if a, off := shown(); a != nil || off != domain.AutoAllowSession {
		t.Fatalf("after a handoff back = %+v, %q; want the handoff's off", a, off)
	}

	must(e.db.SetRunProtected(ctx, run.ID, false))
	choose()
	must(e.db.DeleteMember(ctx, bob.ID, e.member.ID))
	if a, _ := shown(); a == nil || !a.Suspended || a.SetBy != string(bob.ID) {
		t.Fatalf("after Bob was removed = %+v, want his choice suspended", a)
	}
}
