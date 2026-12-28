package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A handed-off session waits for its new owner's run.adopt, which only
// that owner makes in person; every call, refused or not, is audited.
func TestRunAdopt(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff,
		protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(bob.ID)}, nil); err != nil {
		t.Fatalf("run.handoff: %v", err)
	}
	marked := func(step string, want bool) {
		t.Helper()
		r, err := e.db.GetRun(ctx, e.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if r.AdoptionNeeded != want {
			t.Fatalf("%s: adoption needed = %v; want %v", step, r.AdoptionNeeded, want)
		}
	}
	marked("handed to bob", true)
	params := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	for _, c := range []struct {
		name   string
		caller *Local
		want   string
	}{
		{"its former owner, an admin", e.srv.Local(e.member.ID), "is not yours"},
		{"bob's assistant", e.srv.AssistantLocal(bob.ID), "the assistant cannot"},
		{"bob's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: bob.ID}, "con-1", "ChatGPT",
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}), "no connector can"},
	} {
		_, perr := c.caller.Call(ctx, protocol.MethodRunAdopt, params)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, c.want) {
			t.Fatalf("run.adopt by %s = %v; want denied with %q", c.name, perr, c.want)
		}
	}
	marked("after the refusals", true)
	if _, perr := e.srv.Local(bob.ID).Call(ctx, protocol.MethodRunAdopt, params); perr != nil {
		t.Fatalf("run.adopt by bob: %v", perr)
	}
	marked("adopted by bob", false)

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		member  domain.MemberID
		via     string
		target  string
		code    int
		changed bool
	}
	var got []row
	for _, a := range entries {
		if a.Method == protocol.MethodRunAdopt {
			got = append(got, row{a.Member, a.Via, a.Target, a.Code, a.Security})
		}
	}
	target := string(e.run.ID)
	want := []row{
		{bob.ID, ViaDashboard, target, 0, true},
		{bob.ID, ViaConnector, target, protocol.CodeDenied, false},
		{bob.ID, ViaAssistant, target, protocol.CodeDenied, false},
		{e.member.ID, ViaDashboard, target, protocol.CodeDenied, false},
	}
	if len(got) != len(want) {
		t.Fatalf("run.adopt audit = %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("run.adopt audit entry %d = %+v; want %+v", i, got[i], want[i])
		}
	}
}
