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
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestAnsweredRequestRevealsItsPick(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	ctx := t.Context()
	ev := &store.MemberEvent{MemberID: e.member.ID, NeedKey: domain.InputNeed(run.ID, "r1"), Kind: "input", Priority: 1, RunID: run.ID,
		State: store.MemberEventOpen}
	if err := e.db.GrantWorkspace(ctx, run.WorkspaceID, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	if created, err := e.db.RecordMemberEvent(ctx, ev); err != nil || !created {
		t.Fatalf("record the request's need = %v, %v", created, err)
	}
	if err := e.db.PlaceUnplacedEvents(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	batches, err := e.db.WakeBatches(ctx, e.member.ID)
	if err != nil || len(batches) != 1 {
		t.Fatalf("wake batches = %+v, %v; want one", batches, err)
	}
	if _, err = e.db.CloseWakeBatches(ctx, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.ClaimWake(ctx, batches[0].ID, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Open(ctx, contextlevel.Ref{Member: e.member.ID, Kind: contextlevel.KindWake, Wake: batches[0].ID},
		contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "event:input"}); err != nil {
		t.Fatal(err)
	}
	key := shadow.PermissionItem(run.ID, "r1")
	if err := e.db.RecordCall(ctx, shadow.Row{ID: "shc-r1", Hidden: true, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: e.member.ID, Key: key, Workspace: run.WorkspaceID, Run: run.ID}, Wake: batches[0].ID,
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
