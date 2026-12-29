package sshd

import (
	"context"
	"encoding/json"
	"testing"

	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestAuditNamesTheGrantThatPassedAnAssistantCall(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	run := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	pass := grants.Passed{Origin: "phone", NeedKey: "question:q-1", GrantID: "grant-1", GrantVersion: 3}

	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(grants.WithPass(ctx, pass), protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("assistant run.pause: %v", perr)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodRunResume, run); perr != nil {
		t.Fatalf("assistant run.resume: %v", perr)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite})
	if _, perr := connector.Call(grants.WithPass(ctx, pass), protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("connector run.pause: %v", perr)
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		via, method, origin, need, approval, grant string
		version                                    int
	}
	var got []row
	for _, a := range entries {
		got = append(got, row{a.Via, a.Method, a.Origin, a.NeedKey, a.Approval, a.GrantID, a.GrantVersion})
	}
	want := []row{
		{ViaConnector, protocol.MethodRunPause, "", "", "", "", 0},
		{ViaAssistant, protocol.MethodRunResume, "", "", "", "", 0},
		{ViaAssistant, protocol.MethodRunPause, "phone", "question:q-1", store.ApprovalGrant, "grant-1", 3},
	}
	if len(got) != len(want) {
		t.Fatalf("audit = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("audit entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
