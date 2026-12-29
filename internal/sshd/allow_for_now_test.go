package sshd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestAllowForNowMemberAndServerPolicy(t *testing.T) {
	e, r := newACPEnv(t)
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	_, root := addMember(t, e, "Root", domain.RoleSuperAdmin, false)
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	ada := e.member.ID
	if err := e.store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: r.ID, SetBy: ada, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	pendingPermission(e, r.ID)
	e.runs.sudo = map[domain.RunID][]domain.RunInputRequest{r.ID: {
		{ID: "sudo-1", SessionID: domain.SudoSessionID, Kind: "permission"},
		{ID: "carry-1", SessionID: domain.CarrySessionID, Kind: "permission", For: ada},
		{ID: "carry-2", SessionID: domain.CarrySessionID, Kind: "permission", For: bob.ID},
	}}
	call := func(m domain.MemberID, method string, p any, code int) protocol.AllowForNowResult {
		t.Helper()
		raw, perr := cliCall(t, e, m, method, p)
		if perr != nil {
			if perr.Code != code {
				t.Fatalf("%s %v: %v, want code %d", method, p, perr, code)
			}
			return protocol.AllowForNowResult{}
		}
		if code != 0 {
			t.Fatalf("%s %v accepted, want code %d", method, p, code)
		}
		var out protocol.AllowForNowResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const method = protocol.MethodMemberAllowForNow
	read := func(m domain.MemberID) protocol.AllowForNowResult { return call(m, method, struct{}{}, 0) }
	initial := read(ada)
	if initial.Active || initial.Denied || initial.Sessions != 1 || initial.Pending != 6 || initial.Revision == "" {
		t.Fatalf("initial %+v", initial)
	}
	p := protocol.MemberAllowForNowParams{State: "on", Was: initial.Revision}
	call(ada, method, p, protocol.CodeInvalidParams)
	p.Confirm = true
	for _, hours := range []int{-1, 0, 2, 25} {
		p.Hours = &hours
		call(ada, method, p, protocol.CodeInvalidParams)
	}
	p.Hours = nil
	call(viewer.ID, method, p, protocol.CodeDenied)
	on := call(ada, method, p, 0)
	if !on.Active || on.Hours != 8 || on.AllowForNow == nil || on.SetBy != string(ada) || on.Client != "cli" || on.Sessions != 1 || on.Pending != 6 || on.SetAt == "" || on.ExpiresAt == "" || on.Now == "" {
		t.Fatalf("on %+v", on)
	}
	if got := e.srv.runSnapshot(ctx, ada, r); got.AllowForNow == nil || *got.AllowForNow != *on.AllowForNow || got.AutoAllowOff != domain.AutoAllowSession {
		t.Fatalf("lost underlying choice or timer: %+v", got)
	}
	call(ada, method, p, protocol.CodeConflict)
	p.Was = on.Revision
	call(ada, method, p, protocol.CodeConflict)
	if other := read(bob.ID); other.Active || other.Pending != 0 || other.Sessions != 0 {
		t.Fatalf("other member: %+v", other)
	}
	off := call(ada, method, protocol.MemberAllowForNowParams{State: "off", Was: on.Revision}, 0)
	if off.Active || off.Pending != 6 || len(e.runs.ACPPending(r.ID)) != 4 {
		t.Fatalf("off %+v", off)
	}
	if got := e.srv.runSnapshot(ctx, ada, r); got.AllowForNow != nil || got.AutoAllowOff != domain.AutoAllowSession {
		t.Fatalf("lost underlying Ask: %+v", got)
	}
	background := func(policy domain.PermissionPrompts) *domain.Run {
		t.Helper()
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Task: "review", Harness: "opencode",
			Mode: domain.LaunchHeadless, ACP: true, Status: domain.RunRunning, PromptPolicy: policy}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	ask, allow, defaultAllow := background(domain.PermissionPromptsAsk), background(domain.PermissionPromptsAllow), background("")
	for _, m := range []domain.MemberID{ada, bob.ID} {
		p.Was = read(m).Revision
		p.Hours = new(24)
		p.Client = protocol.ClientDashboard
		if result := call(m, method, p, 0); !result.Active || result.Hours != 24 || result.Client != "dashboard" || result.Sessions != 1 {
			t.Fatalf("dashboard %+v", result)
		}
	}
	for _, run := range []*domain.Run{ask, allow, defaultAllow} {
		if got := e.srv.runSnapshot(ctx, bob.ID, run); (got.AllowForNow != nil) != (run == ask) {
			t.Fatalf("Background policy %q: timer %+v", run.PromptPolicy, got.AllowForNow)
		}
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close() //nolint:errcheck // test cleanup
	d := protocol.ServerAllowForNowParams{Was: read(root.ID).Revision, Denied: new(true), Confirm: true}
	call(ada, protocol.MethodServerAllowForNow, d, protocol.CodeDenied)
	denied := call(root.ID, protocol.MethodServerAllowForNow, d, 0)
	if !denied.Denied || denied.Active || denied.Sessions != 0 {
		t.Fatalf("admin denial: %+v", denied)
	}
	owed := map[domain.RunID]bool{r.ID: true, ask.ID: true}
	for len(owed) > 0 {
		select {
		case ev := <-sub.Events():
			note, ok := ev.Payload.(events.TimelinePayload)
			if !ok || !owed[ev.RunID] || ev.ActorID != root.ID || !strings.Contains(note.Message, "turned off temporary Always allow") {
				t.Fatalf("admin denial note: %+v", ev)
			}
			delete(owed, ev.RunID)
		case <-time.After(5 * time.Second):
			t.Fatalf("no denial note for %v", owed)
		}
	}
	for _, m := range []domain.MemberID{ada, bob.ID} {
		st := read(m)
		if st.Active || !st.Denied {
			t.Fatal("timer survived admin denial")
		}
		p.Was = st.Revision
		call(m, method, p, protocol.CodeConflict)
	}
	d.Denied = new(false)
	d.Was = denied.Revision
	call(root.ID, protocol.MethodServerAllowForNow, d, 0)
	for _, m := range []domain.MemberID{ada, bob.ID} {
		if st := read(m); st.Denied || st.Active {
			t.Fatal("permit revived a timer")
		}
	}
	entries, err := e.store.(store.AuditStore).ListAudit(ctx, store.AuditQuery{Limit: 100})
	if err != nil || !slices.ContainsFunc(entries, func(a *store.AuditEntry) bool {
		return a.Member == ada && a.Method == method && a.Target == "on 8h" && a.Security && a.Via == ViaCLI
	}) {
		t.Fatalf("missing member audit: %v, %v", entries, err)
	}
}

func TestAllowForNowInitialSessionCount(t *testing.T) {
	e := newSteerEnv(t)
	ctx := t.Context()
	bob := e.bob.ID
	closed := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob, Task: "review", Harness: "codex",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunInterrupted, PromptPolicy: domain.PermissionPromptsAsk,
		Extras: []domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(ctx, closed); err != nil {
		t.Fatal(err)
	}
	other := e.session(t, e.ws.ID, "")
	e.choose(t, other, bob)
	if err := e.db.RevokeWorkspaceGrant(ctx, e.lib.ID, bob, e.member.ID); err != nil {
		t.Fatal(err)
	}
	a, err := e.db.MemberAllowForNow(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	raw, perr := cliCall(t, e.testEnv, bob, protocol.MethodMemberAllowForNow,
		protocol.MemberAllowForNowParams{State: protocol.AutoAllowOn, Was: a.Revision, Confirm: true})
	if perr != nil {
		t.Fatal(perr)
	}
	var out protocol.AllowForNowResult
	if err = json.Unmarshal(raw, &out); err != nil || !out.Active || out.Sessions != 0 {
		t.Fatalf("initial count = %d, active = %t, %v", out.Sessions, out.Active, err)
	}
	if err = e.db.GrantWorkspace(ctx, e.lib.ID, bob, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.UpdateRunStatus(ctx, closed.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if choice, readErr := e.db.EffectiveAutoAllow(ctx, closed.ID); readErr != nil || choice.On || choice.Source != domain.AutoAllowSourceSteerLost || choice.SetBy != bob {
		t.Errorf("reopened session choice = %q, %v", choice.Source, readErr)
	}
	if choice := autoAllowOf(t, e.testEnv, other); !choice.On || choice.SetBy != bob {
		t.Error("another member's session changed")
	}
}

func TestAllowForNowOnlyConfirmedControlConnectorCanEnable(t *testing.T) {
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := t.Context()
	const method = protocol.MethodMemberAllowForNow
	st, err := e.store.MemberAllowForNow(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	connect := func(scopes ...string) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", append([]string{ConnectorScopeRead}, scopes...))
	}
	p := protocol.MemberAllowForNowParams{State: "on", Was: st.Revision, Hours: new(8), Confirm: true, Client: "dashboard"}
	for _, c := range []*Local{
		e.srv.AssistantLocal(e.member.ID), connect(), connect(ConnectorScopeWrite), connect(ConnectorScopeControl),
		connect(ConnectorScopeControl, protocol.ConnectorControlV2), connect(ConnectorScopeWrite, protocol.ConnectorControlV3),
	} {
		raw, _ := json.Marshal(p)
		if _, perr := c.Call(ctx, method, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("client enabled without current control permission: %v", perr)
		}
	}
	c := connect(ConnectorScopeControl, protocol.ConnectorControlV3)
	if _, perr := c.Call(ctx, protocol.MethodServerAllowForNow, json.RawMessage(`{"denied":true,"confirm":true}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("admin via connector: %v", perr)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodServerAllowForNow, json.RawMessage(`{"denied":true,"confirm":true}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("admin via assistant: %v", perr)
	}
	for _, null := range []bool{false, true} {
		activate := map[string]any{"state": "on", "was": st.Revision, "confirm": true}
		if null {
			activate["hours"] = nil
		}
		raw, _ := json.Marshal(activate)
		if _, perr := c.Call(ctx, method, raw); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("connector activation without explicit duration %s: %v", raw, perr)
		}
	}
	for _, hours := range []int{24, 1, 8} {
		p.Hours, p.Confirm = &hours, hours != 1
		raw, _ := json.Marshal(p)
		reply, perr := c.Call(ctx, method, raw)
		if hours != 8 {
			if perr == nil || perr.Code != protocol.CodeInvalidParams {
				t.Fatalf("accepted invalid connector change %v: %v", p, perr)
			}
			continue
		}
		var out protocol.AllowForNowResult
		if perr != nil || json.Unmarshal(reply, &out) != nil || !out.Active || out.Client != "connector" || out.Hours != 8 {
			t.Fatalf("connector: %v, %s", perr, reply)
		}
	}
}
