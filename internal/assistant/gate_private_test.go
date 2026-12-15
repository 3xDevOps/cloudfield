package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// memStore's conversation never read a private note.
func (*memStore) PrivateRead(context.Context, domain.MemberID) (bool, error) { return false, nil }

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
	if err != nil || !got.AetherOnly || got.Text != "" {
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
