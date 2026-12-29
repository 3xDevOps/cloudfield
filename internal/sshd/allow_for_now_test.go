package sshd

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	if initial.Active || initial.Denied || initial.Sessions != 1 || initial.Pending != 4 || initial.Revision == "" {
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
	if !on.Active || on.Hours != 8 || on.AllowForNow == nil || on.SetBy != string(ada) || on.Client != "cli" || on.Sessions != 1 || on.Pending != 4 || on.SetAt == "" || on.ExpiresAt == "" || on.Now == "" {
		t.Fatalf("on %+v", on)
	}
	if got := e.srv.runSnapshot(ctx, ada, r); got.AllowForNow == nil || *got.AllowForNow != *on.AllowForNow || got.AutoAllowOff != domain.AutoAllowSession {
		t.Fatalf("lost underlying choice or timer: %+v", got)
	}
	call(ada, method, p, protocol.CodeConflict)
	p.Was = on.Revision
	call(ada, method, p, protocol.CodeConflict)
	if read(bob.ID).Active {
		t.Fatal("other member activated")
	}
	off := call(ada, method, protocol.MemberAllowForNowParams{State: "off", Was: on.Revision}, 0)
	if off.Active || off.Pending != 4 || len(e.runs.ACPPending(r.ID)) != 4 {
		t.Fatalf("off %+v", off)
	}
	if got := e.srv.runSnapshot(ctx, ada, r); got.AllowForNow != nil || got.AutoAllowOff != domain.AutoAllowSession {
		t.Fatalf("lost underlying Ask: %+v", got)
	}
	for _, m := range []domain.MemberID{ada, bob.ID} {
		p.Was = read(m).Revision
		p.Hours = new(24)
		p.Client = protocol.ClientDashboard
		if result := call(m, method, p, 0); !result.Active || result.Hours != 24 || result.Client != "dashboard" {
			t.Fatalf("dashboard %+v", result)
		}
	}
	d := protocol.ServerAllowForNowParams{Was: read(root.ID).Revision, Denied: new(true), Confirm: true}
	call(ada, protocol.MethodServerAllowForNow, d, protocol.CodeDenied)
	denied := call(root.ID, protocol.MethodServerAllowForNow, d, 0)
	if !denied.Denied || denied.Active {
		t.Fatal("admin denial not applied")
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

func TestAllowForNowOnlyConfirmedControlConnectorCanEnable(t *testing.T) {
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := t.Context()
	const method = protocol.MethodMemberAllowForNow
	st, err := e.store.MemberAllowForNow(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	connect := func(scope string) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, scope})
	}
	p := protocol.MemberAllowForNowParams{State: "on", Was: st.Revision, Hours: new(8), Confirm: true, Client: "dashboard"}
	for _, c := range []*Local{e.srv.AssistantLocal(e.member.ID), connect(ConnectorScopeWrite), connect(ConnectorScopeRead)} {
		raw, _ := json.Marshal(p)
		if _, perr := c.Call(ctx, method, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("client enabled without control: %v", perr)
		}
	}
	c := connect(ConnectorScopeControl)
	if _, perr := c.Call(ctx, protocol.MethodServerAllowForNow, json.RawMessage(`{"denied":true,"confirm":true}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("admin via connector: %v", perr)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodServerAllowForNow, json.RawMessage(`{"denied":true,"confirm":true}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("admin via assistant: %v", perr)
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
