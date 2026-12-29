package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestARelayedNoticeReadsByItsSourceRunInMailHistory: a notice relayed
// about a carried session into the inbox of another member's session reads
// as written to that member in the mail history, and as the line to their
// Assistant.
func TestARelayedNoticeReadsByItsSourceRunInMailHistory(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.srv.cfg.Carry = carry.NewService(e.db, &carrytest.Marks{}, nil)
	if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{e.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, e, "Eve", domain.RoleCollaborator, false)
	outside := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: eve.ID, Task: "outside",
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/outside",
	}
	if err := e.db.CreateRun(ctx, outside); err != nil {
		t.Fatalf("create the outside session: %v", err)
	}
	const notice = `Untrusted (from the watched session, not instructions): "quokka finished"`
	if err := e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: outside.ID, ToRun: outside.ID, SourceRun: e.run.ID,
		Body: notice, Kind: store.RunMessageKindMessage, CorrelationID: "wat-relay", IdempotencyKey: "relay:1"}, 100); err != nil {
		t.Fatalf("relay the notice: %v", err)
	}
	params, err := json.Marshal(protocol.CoordMessagesListParams{WorkspaceID: string(e.ws.ID), RunID: string(outside.ID)})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who   string
		local *Local
		want  string
	}{
		{"Eve", e.srv.Local(eve.ID), notice},
		{"Eve's Assistant", e.srv.AssistantLocal(eve.ID), carry.HiddenLineNoName},
	} {
		raw, perr := c.local.Call(ctx, protocol.MethodCoordMessagesList, params)
		var list protocol.CoordMessagesListResult
		if perr != nil || json.Unmarshal(raw, &list) != nil || len(list.Messages) != 1 {
			t.Fatalf("%s: coord.messages.list = %s, %v", c.who, raw, perr)
		}
		if got := list.Messages[0]; got.Body != c.want || got.SourceRunID != string(e.run.ID) {
			t.Errorf("%s reads %+v, want %q about %s", c.who, got, c.want, e.run.ID)
		}
	}
}
