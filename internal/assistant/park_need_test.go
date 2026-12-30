package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// parkFixture is a real store whose member Pat has one session asking the
// given questions, batched, claimed and started as one wake, and a
// service bound to that wake.
type parkFixture struct {
	db     *store.DB
	ws     *domain.Workspace
	m      *domain.Member
	run    *domain.Run
	asked  []*store.Question
	before []*store.MemberEvent
	svc    *Service
	log    *pickLog
	server *actionServer
	ctx    context.Context
}

func newParkFixture(t *testing.T, texts ...string) *parkFixture {
	t.Helper()
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &parkFixture{db: db, ws: &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch},
		m: &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.test", Role: domain.RoleCollaborator}}
	if err = db.CreateWorkspace(ctx, f.ws); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateMember(ctx, f.m); err != nil {
		t.Fatal(err)
	}
	if err = db.GrantWorkspace(ctx, f.ws.ID, f.m.ID, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err = db.MarkAssistantFirstPrompt(ctx, f.m.ID, now); err != nil {
		t.Fatal(err)
	}
	f.run = &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.m.ID, Task: "Pat's session", Harness: "claude", Mode: domain.LaunchACP, ACP: true,
		Status: domain.RunRunning}
	if err = db.CreateRun(ctx, f.run); err != nil {
		t.Fatal(err)
	}
	rec := &memberevent.Recorder{Store: db, Now: func() time.Time { return now }, Wake: true}
	for _, text := range texts {
		q := &store.Question{RunID: f.run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "k-" + text, Text: text,
			Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait",
			Urgency: protocol.QuestionUrgencyBlocking}
		if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		if err = rec.Record(ctx, memberevent.QuestionEvent(q)); err != nil {
			t.Fatal(err)
		}
		f.asked = append(f.asked, q)
	}
	now = now.Add(store.BlockingBatchWindow + time.Second)
	if err = rec.CloseBatches(ctx); err != nil {
		t.Fatal(err)
	}
	batches, err := db.WakeBatches(ctx, f.m.ID)
	if err != nil || len(batches) != 1 {
		t.Fatalf("wake batches = %+v, %v; want one", batches, err)
	}
	batch := batches[0].ID
	if _, err = db.ClaimWake(ctx, batch, now); err != nil {
		t.Fatal(err)
	}
	if started, err := db.StartWake(ctx, batch, now, 100); err != nil || started.State != store.WakeStarting {
		t.Fatalf("start wake = %+v, %v; want it starting", started, err)
	}
	f.before = f.events(t)

	f.log, f.server = &pickLog{}, &actionServer{}
	f.svc = New(Config{Dir: t.TempDir(), Store: db, Wake: true,
		Caller: func(domain.MemberID) tools.Caller { return f.server }, WakeReads: db, Picks: f.log,
		NoteWakeCall: func(_ context.Context, _ string, tr store.WakeTry, card string) (bool, error) {
			f.log.mu.Lock()
			defer f.log.mu.Unlock()
			f.log.tries, f.log.cards = append(f.log.tries, tr), append(f.log.cards, card)
			return false, nil
		}})
	f.svc.doors.Facts = doorFacts{}
	t.Cleanup(func() { _ = f.svc.Close() })
	f.ctx = context.WithValue(ctx, oneOffKey{}, oneOffBinding{Kind: OneOffWake, Ref: batch, Origin: WakeOrigin(batch)})
	return f
}

func (f *parkFixture) events(t *testing.T) []*store.MemberEvent {
	t.Helper()
	var out []*store.MemberEvent
	for _, q := range f.asked {
		e, err := f.db.GetMemberEvent(t.Context(), f.m.ID, domain.QuestionNeed(q.ID))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func (f *parkFixture) kill() protocol.AssistantConfirmation {
	return protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session " + string(f.run.ID),
		Params: json.RawMessage(`{"run_id":"` + string(f.run.ID) + `"}`)}
}

// A call parked from a started turn whose batch holds the one need of the
// session it names raises its card, recorded with that need.
func TestAStartedTurnParksOnItsOneNeed(t *testing.T) {
	f := newParkFixture(t, "Merge #12 now?")
	m := f.svc.member(f.m.ID)
	err := f.svc.approver(m)(f.ctx, f.kill())
	cards := pendingNow(t, f.svc, m)
	var pe *protocol.Error
	if !errors.As(err, &pe) || len(cards) != 1 || pe.Message != fmt.Sprintf(parkedText, cards[0].ID) {
		t.Fatalf("park on the one need of the session = %v with cards %+v, want it parked", err, cards)
	}
	if len(f.log.calls) != 1 || f.log.calls[0].Need != domain.QuestionNeed(f.asked[0].ID) {
		t.Fatalf("recorded picks %+v, want the park with need %s", f.log.calls, domain.QuestionNeed(f.asked[0].ID))
	}
}

// A call parked from a started turn whose batch holds two needs of the
// session it names is refused with no card, and each need stays with the
// person.
func TestARefusedParkLeavesEveryNeedWithThePerson(t *testing.T) {
	f := newParkFixture(t, "Merge #12 now?", "Delete the old branch?")
	m := f.svc.member(f.m.ID)
	err := f.svc.approver(m)(f.ctx, f.kill())
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied ||
		pe.Message != "run.kill was not run: a turn your Assistant started on its own raises a card only for the one need of a session it prepares for" {
		t.Fatalf("park with two needs of the session = %v, want it refused at the door", err)
	}
	if cards := pendingNow(t, f.svc, m); len(cards) != 0 {
		t.Fatalf("cards %+v, want none", cards)
	}
	if len(f.log.calls) != 0 || len(f.log.tries) != 1 || f.log.tries[0].Outcome != store.WakeCallRefused || f.log.cards[0] != "" {
		t.Fatalf("recorded picks %+v, counted calls %+v with cards %v; want one refusal and no card", f.log.calls, f.log.tries, f.log.cards)
	}
	after := f.events(t)
	open, err := f.db.OpenQuestionsOwnedBy(t.Context(), f.ws.ID, f.m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, q := range f.asked {
		if after[i].State != f.before[i].State || after[i].HandledAt != nil {
			t.Fatalf("need of %s after the refusal: %+v, want it as before %+v", q.ID, after[i], f.before[i])
		}
		if !slices.ContainsFunc(open, func(o *store.Question) bool { return o.ID == q.ID }) {
			t.Fatalf("question %s is not open among the person's questions: %+v", q.ID, open)
		}
	}
	f.server.mu.Lock()
	defer f.server.mu.Unlock()
	if len(f.server.calls) != 0 {
		t.Fatalf("server calls %v, want none", f.server.calls)
	}
}

func TestWakeCardsAreSharedOnlyWithinABatch(t *testing.T) {
	f := newParkFixture(t, "Merge #12 now?")
	m := f.svc.member(f.m.ID)
	raise := func(batch string) string {
		c := f.kill()
		if _, _, err := f.svc.raise(t.Context(), m, &c, WakeOrigin(batch), true); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	first := raise("wkb-1")
	if raise("wkb-1") != first || raise("wkb-2") == first {
		t.Fatal("expected one card per wake batch")
	}
}
