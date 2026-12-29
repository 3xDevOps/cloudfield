package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type revealFailsStore struct{ storetest.Unscoped }

func (revealFailsStore) RevealPick(context.Context, domain.MemberID, string, shadow.Close) error {
	return errors.New("disk full")
}

func TestAnswerStandsWhenItsPickIsNotRevealed(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.Store = revealFailsStore{cfg.Store.(storetest.Unscoped)}
	})
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	got, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond,
		protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow"})
	if perr != nil {
		t.Fatalf("an answer the agent took was reported as %v", perr)
	}
	var res protocol.RunInputRespondResult
	if err := json.Unmarshal(got, &res); err != nil || res.Status != protocol.RunInputRespondAnswered {
		t.Fatalf("answer = %s, %v; want answered", got, err)
	}
}

// claimedTurn records needs of run for e's member, all in one wake batch,
// claims that batch and opens its context; it returns the batch.
func claimedTurn(t *testing.T, e *testEnv, run *domain.Run, needs ...string) string {
	t.Helper()
	ctx := t.Context()
	if err := e.db.GrantWorkspace(ctx, run.WorkspaceID, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, need := range needs {
		kind, _, _ := strings.Cut(need, ":")
		ev := &store.MemberEvent{MemberID: e.member.ID, NeedKey: need, Kind: kind, Priority: 1, RunID: run.ID, State: store.MemberEventOpen}
		if created, err := e.db.RecordMemberEvent(ctx, ev); err != nil || !created {
			t.Fatalf("record need %s = %v, %v", need, created, err)
		}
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
	if err = e.db.Open(ctx, contextlevel.Ref{Member: e.member.ID, Kind: contextlevel.KindWake, Wake: batches[0].ID},
		contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "event:input"}); err != nil {
		t.Fatal(err)
	}
	return batches[0].ID
}

func TestAnsweredRequestRevealsItsPick(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	ctx := t.Context()
	wake := claimedTurn(t, e, run, domain.InputNeed(run.ID, "r1"))
	key := shadow.PermissionItem(run.ID, "r1")
	if err := e.db.RecordCall(ctx, shadow.Row{ID: "shc-r1", Hidden: true, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: e.member.ID, Key: key, Workspace: run.WorkspaceID, Run: run.ID}, Wake: wake,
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

func TestAnswerThroughTheAssistantOrAConnectorIsNotThePersons(t *testing.T) {
	e, svc := newQuestionEnv(t)
	ctx := t.Context()
	asked := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	wake := claimedTurn(t, e, e.run, domain.QuestionNeed(asked),
		domain.InputNeed(e.run.ID, "req-"+shadow.ActorAssistant), domain.InputNeed(e.run.ID, "req-"+shadow.ActorConnector))
	pick := func(key string, version int) {
		t.Helper()
		if err := e.db.RecordCall(ctx, shadow.Row{ID: "shc-" + key, Hidden: true, CreatedAt: time.Now().UTC(), Call: shadow.Call{
			Item: shadow.Item{Member: e.member.ID, Key: key, Workspace: e.ws.ID, Run: e.run.ID, Version: version}, Wake: wake,
			Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{}`), Door: shadow.DoorRecorded, Pick: "merge",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	closed := func(key string) shadow.PickRow {
		t.Helper()
		picks, err := e.db.Picks(ctx, e.member.ID, []string{key})
		if err != nil {
			t.Fatal(err)
		}
		return picks[key]
	}

	key := shadow.QuestionItem(asked)
	pick(key, 1)
	turn := grants.WithVoucher(ctx, grants.Voucher{Turn: "entry-1"})
	pass := grants.WithPass(turn, grants.Passed{Origin: "person", NeedKey: "question:" + asked, GrantID: "grant-1", GrantVersion: 1})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"})
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(pass, protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatal(perr)
	}
	if p := closed(key); p.ClosedAs != "answered" || p.Actor != shadow.ActorAssistant || p.Agreement != "none" {
		t.Fatalf("the Assistant's answer closed the pick as %q by %q, agreement %q; want answered by the assistant, none", p.ClosedAs, p.Actor, p.Agreement)
	}

	for actor, via := range map[string]context.Context{
		shadow.ActorAssistant: context.WithValue(ctx, assistantCallKey{}, true),
		shadow.ActorConnector: context.WithValue(ctx, connIdentityKey{}, connIdentity{connector: "conn-1"}),
	} {
		key := shadow.PermissionItem(e.run.ID, "req-"+actor)
		pick(key, 0)
		e.srv.revealRequest(via, e.member.ID, e.run.ID, "req-"+actor, "merge", false)
		if p := closed(key); p.ClosedAs != "answered" || p.Actor != actor || p.Agreement != "none" {
			t.Fatalf("an answer through the %s closed the pick as %q by %q, agreement %q; want answered by the %s, none", actor, p.ClosedAs, p.Actor, p.Agreement, actor)
		}
	}
}

type alwaysFailsStore struct{ storetest.Unscoped }

func (alwaysFailsStore) SetRunAutoAllow(context.Context, store.AutoAllowRow) error {
	return errors.New("disk full")
}

type answeredRuns struct{ *fakeRuns }

func (answeredRuns) ACPAnswer(domain.RunID, string, string, map[string]any) error {
	return acphost.ErrAlreadyAnswered
}

// pickedRequest records a hidden pick of allow on run's request.
func pickedRequest(t *testing.T, e *testEnv, run *domain.Run, request string) string {
	t.Helper()
	wake := claimedTurn(t, e, run, domain.InputNeed(run.ID, request))
	key := shadow.PermissionItem(run.ID, request)
	if err := e.db.RecordCall(t.Context(), shadow.Row{ID: "shc-" + request, Hidden: true, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: e.member.ID, Key: key, Workspace: run.WorkspaceID, Run: run.ID}, Wake: wake,
		Method: protocol.MethodRunInputRespond, Params: json.RawMessage(`{}`), Door: shadow.DoorRecorded, Pick: "allow",
	}}); err != nil {
		t.Fatal(err)
	}
	return key
}

func pickOf(t *testing.T, e *testEnv, key string) shadow.PickRow {
	t.Helper()
	picks, err := e.db.Picks(t.Context(), e.member.ID, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	return picks[key]
}

func TestAnswerRevealsItsPickWhenAlwaysAllowIsNotSaved(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.Store = alwaysFailsStore{cfg.Store.(storetest.Unscoped)}
	})
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	pendingPermission(e, run.ID)
	key := pickedRequest(t, e, run, "r1")
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond, protocol.RunInputRespondParams{
		RunID: string(run.ID), RequestID: "r1", OptionID: "allow", Always: protocol.AlwaysSession}); perr == nil {
		t.Fatal("an Always allow that was not saved was reported as saved")
	}
	if p := pickOf(t, e, key); p.ClosedAs != "answered" || p.Answer != "allow" || p.Agreement != "none" {
		t.Fatalf("the answer the agent took left its pick %q/%q, agreement %q; want answered/allow, none", p.ClosedAs, p.Answer, p.Agreement)
	}
}

func TestRetryOfAnAnsweredRequestRevealsItsPick(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.Runs = answeredRuns{cfg.Runs.(*fakeRuns)}
	})
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.runs.acpStream = scheduler.ACPStream{Replay: []acphost.Item{
		{Seq: 1, Kind: acphost.KindRequest, Request: &acphost.Request{ID: "r1", Kind: acphost.RequestPermission, Status: acphost.RequestPending}},
		{Seq: 2, Kind: acphost.KindRequest, Request: &acphost.Request{ID: "r1", Kind: acphost.RequestPermission, Status: acphost.RequestAnswered, Answer: "reject"}},
	}}
	key := pickedRequest(t, e, run, "r1")
	got, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInputRespond,
		protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "r1", OptionID: "allow"})
	var res protocol.RunInputRespondResult
	if perr != nil || json.Unmarshal(got, &res) != nil || res.Status != protocol.RunInputRespondAlreadyAnswered {
		t.Fatalf("retry = %s, %v; want already answered", got, perr)
	}
	if p := pickOf(t, e, key); p.ClosedAs != "answered" || p.Answer != "reject" || p.Actor == shadow.ActorPerson || p.Agreement != "none" {
		t.Fatalf("the retry left the pick %q/%q by %q, agreement %q; want answered/reject, not the person's, none", p.ClosedAs, p.Answer, p.Actor, p.Agreement)
	}
}
