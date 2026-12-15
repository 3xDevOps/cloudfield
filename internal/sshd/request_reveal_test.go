package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/shadow"
)

func TestAnsweredRequestRevealsItsPick(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	ctx := t.Context()
	if err := e.db.Open(ctx, contextlevel.Ref{Member: e.member.ID, Kind: contextlevel.KindWake, Wake: "wb-1"},
		contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "event:input"}); err != nil {
		t.Fatal(err)
	}
	key := shadow.PermissionItem(run.ID, "r1")
	if err := e.db.RecordCall(ctx, shadow.Row{ID: "shc-r1", Hidden: true, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: e.member.ID, Key: key, Workspace: run.WorkspaceID, Run: run.ID}, Wake: "wb-1",
		Method: protocol.MethodRunInputRespond, Params: json.RawMessage(`{}`), Door: shadow.DoorRecorded, Pick: "allow",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond,
		protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow"}); perr != nil {
		t.Fatal(perr)
	}
	picks, err := e.db.Picks(ctx, e.member.ID, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	if p := picks[key]; p.ClosedAs != "answered" || p.Answer != "allow" || p.Actor != shadow.ActorPerson || p.Agreement != "same" {
		t.Fatalf("the owner's answer closed the pick as %q/%q by %q, agreement %q; want answered/allow by the person, same",
			p.ClosedAs, p.Answer, p.Actor, p.Agreement)
	}
}
