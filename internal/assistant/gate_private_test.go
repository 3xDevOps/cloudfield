package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// memStore's conversation never read a private note or its memory.
func (*memStore) PrivateRead(context.Context, domain.MemberID) (bool, error) { return false, nil }

func (*memStore) MemoryRead(context.Context, domain.MemberID) (bool, error) { return false, nil }

// privateMark is whether the member's conversation read a private note,
// or the error reading it.
type privateMark struct {
	marked bool
	err    error
}

// markedStore is memStore whose member owns run-1, with a private mark.
type markedStore struct {
	*memStore
	mark *privateMark
}

func (s markedStore) PrivateRead(context.Context, domain.MemberID) (bool, error) {
	return s.mark.marked, s.mark.err
}

func (markedStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	if id != "run-1" {
		return nil, store.ErrNotFound
	}
	return &domain.Run{ID: "run-1", WorkspaceID: "ws-shop", MemberID: "m1"}, nil
}

// markedGrantedStore is grantedStore with a private mark.
type markedGrantedStore struct {
	grantedStore
	mark *privateMark
}

func (s markedGrantedStore) PrivateRead(context.Context, domain.MemberID) (bool, error) {
	return s.mark.marked, s.mark.err
}

func newPrivateService(t *testing.T, st Store) (*Service, *member) {
	t.Helper()
	svc := New(Config{Dir: t.TempDir(), Store: st, Host: &fakeHost{}, Memory: true,
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, inTurn(svc.member("m1"))
}

// decideCall runs c through the approver; a call that waits on a card has
// that card declined. It returns the card, if any, and the call's result.
func decideCall(t *testing.T, svc *Service, m *member, c protocol.AssistantConfirmation) (*protocol.AssistantConfirmation, error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), c) }()
	select {
	case err := <-done:
		return nil, err
	case <-time.After(300 * time.Millisecond):
	}
	card := pendingCards(t, svc, m)[0]
	if err := svc.Confirm(t.Context(), m.id, card.ID, false); err != nil {
		t.Fatal(err)
	}
	return &card, wait(t, done)
}

func messageRun() protocol.AssistantConfirmation {
	return protocol.AssistantConfirmation{Method: protocol.MethodRunInject, Summary: "Message run-1: the thetaword appointment",
		Params: json.RawMessage(`{"run_id":"run-1","message":"the thetaword appointment is on friday"}`)}
}

func TestAssistantPrivateGateCardsFreeText(t *testing.T) {
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer session run-1's question q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	save := protocol.AssistantConfirmation{Method: protocol.MethodEnvSave, Summary: "Save the environment", Params: json.RawMessage(`{}`)}
	cases := map[string]func(*privateMark) (Store, protocol.AssistantConfirmation){
		"auto-approval": func(mark *privateMark) (Store, protocol.AssistantConfirmation) {
			st := newMemStore()
			st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
			return markedStore{st, mark}, messageRun()
		},
		"approval rule": func(mark *privateMark) (Store, protocol.AssistantConfirmation) {
			st := newMemStore()
			if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodEnvSave}, "w", "s"); err != nil {
				t.Fatal(err)
			}
			return markedStore{st, mark}, save
		},
		"grant": func(mark *privateMark) (Store, protocol.AssistantConfirmation) {
			granted := &store.Grant{ID: "grant-1", Version: 2, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}}
			return markedGrantedStore{grantedStore{engagedStore{newMemStore()}, granted}, mark}, answer
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			mark := &privateMark{}
			st, c := build(mark)
			svc, m := newPrivateService(t, st)
			if card, err := decideCall(t, svc, m, c); card != nil || err != nil {
				t.Fatalf("unmarked: card %+v, err %v; want it passed", card, err)
			}
			for _, mk := range []privateMark{{marked: true}, {err: errors.New("database is locked")}} {
				*mark = mk
				card, err := decideCall(t, svc, m, c)
				if card == nil || card.PrivateRead != privateReadReason || err == nil {
					t.Fatalf("mark %+v: card %+v, err %v; want a private-read card that only the member passes", mk, card, err)
				}
			}
		})
	}
}

func TestAssistantPrivateGateTypedPasses(t *testing.T) {
	t.Skip("needs W-17's table of free-text parameters; until it lands every confirmed call counts as carrying free text")
}

func TestPrivateNeverConvertsRefusal(t *testing.T) {
	svc, m := newPrivateService(t, markedStore{newMemStore(), &privateMark{marked: true}})
	m.mu.Lock()
	m.running = ""
	m.mu.Unlock()
	c := messageRun()
	c.OtherMember = true
	err := svc.approver(m)(t.Context(), c)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || !strings.HasPrefix(pe.Message, protocol.MethodRunInject+" was not run: ") {
		t.Fatalf("a refused call from a marked conversation = %v; want the refusal", err)
	}
	if n := pendingCount(t, svc, m); n != 0 {
		t.Fatalf("a refusal raised %d cards", n)
	}
}

func TestConnectorCannotEchoPrivateRead(t *testing.T) {
	svc, _ := newPrivateService(t, markedStore{newMemStore(), &privateMark{marked: true}})
	c := Card{AssistantConfirmation: messageRun()}
	c.PrivateRead = privateReadReason
	got, err := svc.connectorCard(t.Context(), "m1", c)
	if err != nil || !got.CloudfieldOnly || got.Text != "" {
		t.Fatalf("connector card = %+v, %v; want it decided only in Cloudfield", got, err)
	}
}

func TestPrivateReadCardPushesAtOnce(t *testing.T) {
	t.Run("conversation", func(t *testing.T) {
		bus, err := events.NewInProc(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bus.Close() })
		sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeAssistantCards}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		st := newMemStore()
		st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
		svc, m := newPrivateService(t, markedStore{st, &privateMark{marked: true}})
		svc.cfg.Bus = bus
		done := make(chan error, 1)
		go func() { done <- svc.approver(m)(t.Context(), messageRun()) }()
		select {
		case e := <-sub.Events():
			if p, ok := e.Payload.(events.AssistantCardsPayload); !ok || p.MemberID != "m1" {
				t.Fatalf("event = %+v, want the member's cards changed", e)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the private-read card was not announced")
		}
		pending, err := svc.PendingCards(t.Context(), "m1")
		want := protocol.MethodRunInject + " waits for you: this conversation read a private note"
		if err != nil || len(pending) != 1 || pending[0].Summary != want || !pending[0].Private || !pending[0].SaysWhy {
			t.Fatalf("pushed cards = %+v, %v; want only what waits and why", pending, err)
		}
		if state, summary, serr := svc.CardState(t.Context(), "m1", pending[0].ID); serr != nil || state != protocol.AssistantCardPending || summary != want {
			t.Fatalf("card state = %q, %q, %v", state, summary, serr)
		}
		if err = svc.Confirm(t.Context(), "m1", pending[0].ID, false); err != nil {
			t.Fatal(err)
		}
		_ = wait(t, done)
		if pending, err = svc.PendingCards(t.Context(), "m1"); err != nil || len(pending) != 0 {
			t.Fatalf("pending after the decision = %+v, %v; want the push withdrawn", pending, err)
		}
	})
	t.Run("wake", func(t *testing.T) {
		t.Skip("a wake turn and its park push are W-12's and W-08's: a private-read park in a wake turn must push at once with the same text and open the card")
	})
}

// TestPrivateReadNoWaitWithoutItem walks the gate's outcomes: every call
// that waits is listed as a card a push announces, until it is decided.
func TestPrivateReadNoWaitWithoutItem(t *testing.T) {
	for _, marked := range []bool{false, true} {
		for _, running := range []bool{true, false} {
			for _, other := range []bool{false, true} {
				t.Run(fmt.Sprintf("marked=%t/running=%t/other=%t", marked, running, other), func(t *testing.T) {
					svc, m := newPrivateService(t, markedStore{newMemStore(), &privateMark{marked: marked}})
					if !running {
						m.mu.Lock()
						m.running = ""
						m.mu.Unlock()
					}
					c := messageRun()
					c.OtherMember = other
					done := make(chan error, 1)
					go func() { done <- svc.approver(m)(t.Context(), c) }()
					var err error
					returned := false
					select {
					case err = <-done:
						returned = true
					case <-time.After(300 * time.Millisecond):
					}
					pending, perr := svc.PendingCards(t.Context(), "m1")
					if perr != nil {
						t.Fatal(perr)
					}
					var pe *protocol.Error
					parked := errors.As(err, &pe) && strings.HasPrefix(pe.Message, "Waiting for approval as card ")
					waits := !returned || parked
					if waits != (len(pending) == 1) {
						t.Fatalf("result %v with %d pushed cards; every wait needs its card", err, len(pending))
					}
					if !waits {
						return
					}
					if marked && running && !strings.Contains(pending[0].Summary, "this conversation read a private note") {
						t.Fatalf("pushed card = %+v; want it to say why it waits", pending[0])
					}
					if cerr := svc.Confirm(t.Context(), "m1", pending[0].ID, false); cerr != nil {
						t.Fatal(cerr)
					}
					if !returned {
						_ = wait(t, done)
					}
					if pending, perr = svc.PendingCards(t.Context(), "m1"); perr != nil || len(pending) != 0 {
						t.Fatalf("after the decision %d cards are still pushed, %v", len(pending), perr)
					}
				})
			}
		}
	}
}

// After the switch is turned off, a conversation that read a private note
// while it was on still gets a card, hidden from connectors, for a call
// auto-approval would pass.
func TestPrivateReadGateHoldsAfterSwitchOff(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	a := f.a.m.id
	if _, err := f.db.PutMemoryEntry(ctx, a, memstore.Write{Kind: memstore.KindPrivate, Slug: "review-talk",
		Body: "# Review talk\nthe thetaword appointment is on friday", WrittenBy: memstore.ByPerson,
		SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson}); err != nil {
		t.Fatal(err)
	}
	if _, perr := f.a.read("private/review-talk.md"); perr != nil {
		t.Fatal(perr)
	}
	if err := f.db.PutAssistantSettings(ctx, a, store.AssistantSettings{AutoApprove: true}); err != nil {
		t.Fatal(err)
	}
	off := New(Config{Dir: t.TempDir(), Store: f.db, Host: &fakeHost{}, MemoryIndex: StoreMemory{DB: f.db}, Rules: f.db,
		Caller: func(domain.MemberID) tools.Caller { return f.next }})
	t.Cleanup(func() { _ = off.Close() })
	card, err := decideCall(t, off, inTurn(off.member(a)), messageRun())
	if card == nil || card.PrivateRead != privateReadReason || !card.ConnectorHidden || err == nil {
		t.Fatalf("switch off after on: card %+v, err %v; want a private-read card hidden from connectors", card, err)
	}
}

// A connector turn's card from a conversation that read the member's
// memory, or one showing a rule's words, is decided only in Cloudfield,
// also once the conversation's mark is gone; any other card is shown.
func TestConnectorCardHiddenAfterMemoryReadOrRuleWords(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	a, b := f.a.m.id, f.b.m.id
	if _, err := f.db.PutMemoryEntry(ctx, a, memstore.Write{Kind: memstore.KindProcedure, Slug: "release",
		Body: "# Release steps\ntag, wait for CI, promote", WrittenBy: memstore.ByPerson,
		SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson}); err != nil {
		t.Fatal(err)
	}
	if _, perr := f.a.read("procedures/release.md"); perr != nil {
		t.Fatal(perr)
	}
	if _, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: b, Words: "keep every summary under five lines", Source: "settings",
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	svc := New(Config{Dir: t.TempDir(), Store: f.db, Host: &fakeHost{}, Memory: true, MemoryStore: StoreMemory{DB: f.db}, Rules: f.db,
		Caller: func(domain.MemberID) tools.Caller { return f.next }})
	t.Cleanup(func() { _ = svc.Close() })
	card := func(member domain.MemberID, message string) ConnectorCard {
		t.Helper()
		m := inTurn(svc.member(member))
		m.mu.Lock()
		m.origin = ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})
		m.mu.Unlock()
		params, _ := json.Marshal(map[string]string{"run_id": "run-1", "message": message})
		_ = svc.approver(m)(ctx, protocol.AssistantConfirmation{Method: protocol.MethodRunInject, Summary: "Message run-1", Params: params})
		var raised protocol.AssistantConfirmation
		for _, c := range pendingCards(t, svc, m) {
			if strings.Contains(string(c.Params), message) {
				raised = c
			}
		}
		// The member's next conversation session holds no mark.
		if err := f.db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: member, Agent: "claude", HarnessSessionID: "sess-next-" + string(member)}); err != nil {
			t.Fatal(err)
		}
		c, err := svc.Card(ctx, member, raised.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := svc.connectorCard(ctx, member, c)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := card(a, "tag, wait for CI, promote"); !got.CloudfieldOnly || got.Text != "" {
		t.Fatalf("card after a memory read = %+v; want it decided only in Cloudfield", got)
	}
	if got := card(b, "I will keep every summary under five lines"); !got.CloudfieldOnly || got.Text != "" {
		t.Fatalf("card showing a rule's words = %+v; want it decided only in Cloudfield", got)
	}
	if got := card(b, "the build is green"); got.CloudfieldOnly || got.Text == "" {
		t.Fatalf("card with nothing remembered = %+v; want its text shown", got)
	}
}

// A card showing a saved rule's words is pushed, and listed as Needs you,
// as a private card is, with the switch on and after it is switched off.
func TestCardShowingRuleWordsPushesPrivate(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	b := f.b.m.id
	const words = "always run the billing migration tests first"
	if _, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: b, Words: words, Source: "settings",
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	on := New(Config{Dir: t.TempDir(), Store: f.db, Host: &fakeHost{}, Memory: true, MemoryStore: StoreMemory{DB: f.db}, Rules: f.db,
		Caller: func(domain.MemberID) tools.Caller { return f.next }})
	t.Cleanup(func() { _ = on.Close() })
	m := inTurn(on.member(b))
	m.mu.Lock()
	m.origin = ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})
	m.mu.Unlock()
	_ = on.approver(m)(ctx, protocol.AssistantConfirmation{Method: protocol.MethodRunInject, Summary: "Message run-1: Reminder: " + words,
		Params: json.RawMessage(`{"run_id":"run-1","message":"Reminder: ` + words + `"}`)})
	id := pendingCards(t, on, m)[0].ID
	off := New(Config{Dir: t.TempDir(), Store: f.db, Host: &fakeHost{}, MemoryIndex: StoreMemory{DB: f.db}, Rules: f.db,
		Caller: func(domain.MemberID) tools.Caller { return f.next }})
	t.Cleanup(func() { _ = off.Close() })
	want := privateSummary(protocol.MethodRunInject)
	for name, svc := range map[string]*Service{"on": on, "off after on": off} {
		pending, err := svc.PendingCards(ctx, b)
		if err != nil || len(pending) != 1 || pending[0].Summary != want || !pending[0].Private {
			t.Fatalf("%s: pushed cards = %+v, %v; want the card without the rule's words", name, pending, err)
		}
		if _, summary, serr := svc.CardState(ctx, b, id); serr != nil || summary != want {
			t.Fatalf("%s: card state summary = %q, %v; want %q", name, summary, serr, want)
		}
	}
}

// Rule words and the text shown are compared in one normal form, NFKC,
// so a card or reply quoting a rule in another form of the same letters
// shows the rule's words.
func TestRuleWordsCompareInOneNormalForm(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	b := f.b.m.id
	for _, words := range []string{"Ask before ＡＰＩ releases", "keep the café menu short"} {
		if _, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: b, Words: words, Source: "settings",
			SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
			t.Fatal(err)
		}
	}
	svc := New(Config{Dir: t.TempDir(), Store: f.db, Host: &fakeHost{}, Memory: true, MemoryStore: StoreMemory{DB: f.db}, Rules: f.db})
	t.Cleanup(func() { _ = svc.Close() })
	for _, text := range []string{"I will ask before API releases", "I will keep the café menu short"} {
		if hidden, err := svc.hiddenFromConnector(ctx, b, text); err != nil || !hidden {
			t.Fatalf("card showing %q: hidden = %v, %v; want hidden", text, hidden, err)
		}
		if got, err := svc.ConnectorReply(ctx, b, text); err != nil || got != "I will [memory withheld]" {
			t.Fatalf("reply %q = %q, %v; want the rule withheld", text, got, err)
		}
	}
}
