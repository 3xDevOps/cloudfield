package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// A call parked from a turn whose batch holds two needs of the session it
// names is refused with no card, and each need stays open with the person.
func TestARefusedParkLeavesEveryNeedWithThePerson(t *testing.T) {
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	m := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.test", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err = db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err = db.MarkAssistantFirstPrompt(ctx, m.ID, now); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: m.ID, Task: "Pat's session", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	rec := &memberevent.Recorder{Store: db, Now: func() time.Time { return now }, Wake: true}
	var asked []*store.Question
	for _, text := range []string{"Merge #12 now?", "Delete the old branch?"} {
		q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "k-" + text, Text: text,
			Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait",
			Urgency: protocol.QuestionUrgencyBlocking}
		if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		if err = rec.Record(ctx, memberevent.QuestionEvent(q)); err != nil {
			t.Fatal(err)
		}
		asked = append(asked, q)
	}
	now = now.Add(store.BlockingBatchWindow + time.Second)
	if err = rec.CloseBatches(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := db.OpenMemberEvents(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 || before[0].BatchID == "" || before[0].BatchID != before[1].BatchID {
		t.Fatalf("member events = %+v, want both needs in one batch", before)
	}
	batch := before[0].BatchID

	log, server := &pickLog{}, &actionServer{}
	svc := New(Config{Dir: t.TempDir(), Store: db, Wake: true,
		Caller: func(domain.MemberID) tools.Caller { return server }, WakeReads: db, Picks: log,
		NoteWakeCall: func(_ context.Context, _ string, tr store.WakeTry, card string) (bool, error) {
			log.mu.Lock()
			defer log.mu.Unlock()
			log.tries, log.cards = append(log.tries, tr), append(log.cards, card)
			return false, nil
		}})
	svc.doors.Facts = doorFacts{}
	t.Cleanup(func() { _ = svc.Close() })
	callCtx := context.WithValue(ctx, oneOffKey{}, oneOffBinding{Kind: OneOffWake, Ref: batch, Origin: WakeOrigin(batch)})
	svcMember := svc.member(m.ID)
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session " + string(run.ID),
		Params: json.RawMessage(`{"run_id":"` + string(run.ID) + `"}`)}
	err = svc.approver(svcMember)(callCtx, kill)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied ||
		pe.Message != "run.kill was not run: a turn your Assistant started on its own raises a card only for the one need of a session it prepares for" {
		t.Fatalf("park with two needs of the session = %v, want it refused at the door", err)
	}
	if cards := pendingNow(t, svc, svcMember); len(cards) != 0 {
		t.Fatalf("cards %+v, want none", cards)
	}
	if len(log.calls) != 0 || len(log.tries) != 1 || log.tries[0].Outcome != store.WakeCallRefused || log.cards[0] != "" {
		t.Fatalf("recorded picks %+v, counted calls %+v with cards %v; want one refusal and no card", log.calls, log.tries, log.cards)
	}
	after, err := db.OpenMemberEvents(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	open, err := db.OpenQuestionsOwnedBy(ctx, ws.ID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range asked {
		need := domain.QuestionNeed(q.ID)
		i := slices.IndexFunc(after, func(e *store.MemberEvent) bool { return e.NeedKey == need })
		if i < 0 || after[i].State != before[slices.IndexFunc(before, func(e *store.MemberEvent) bool { return e.NeedKey == need })].State ||
			after[i].HandledAt != nil {
			t.Fatalf("need %s after the refusal: %+v, want it open as before %+v", need, after, before)
		}
		if !slices.ContainsFunc(open, func(o *store.Question) bool { return o.ID == q.ID }) {
			t.Fatalf("question %s is not open among the person's questions: %+v", q.ID, open)
		}
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.calls) != 0 {
		t.Fatalf("server calls %v, want none", server.calls)
	}
}
