package assistant

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A call the context's level asks first for raises its card although an
// approval rule and auto-approval cover it; without the level's note the
// rule passes it.
func TestLevelGateRunsBeforeEveryPass(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true}
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	if err := svc.approver(m)(t.Context(), kill); err != nil {
		t.Fatalf("a call the rule covers: %v", err)
	}
	if cards, err := svc.openCards(t.Context(), m.id); err != nil || len(cards) != 0 {
		t.Fatalf("a call the rule covers raised %+v, %v", cards, err)
	}

	kill.LevelNote = "Asked because this conversation has read a teammate's words."
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), kill) }()
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || cards[0].LevelNote != kill.LevelNote {
		t.Fatalf("cards %+v; want one that says why the level asks", cards)
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A call asked again after its earlier card's turn ended, once an error
// lowered the conversation further, raises and announces a card that says
// the current reason instead of waiting on the earlier one.
func TestARetriedCallShowsTheConversationsCurrentLevel(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	ref := contextlevel.Ref{Member: "m1", Kind: contextlevel.KindConversation, Generation: 1}
	svc.cfg.Actions, svc.cfg.Sandbox, svc.cfg.Levels = true, true, &contextlevel.Resolver{}
	svc.cfg.Contexts = &memContexts{st: map[contextlevel.Ref]contextlevel.State{ref: contextlevel.Start(contextlevel.Seen{Level: contextlevel.Team})},
		drops: map[contextlevel.Ref][]contextlevel.Drop{}}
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
	svc.cfg.Bus = bus
	srv := svc.toolServer(inTurn(m))
	svc.levelTools(srv, ref)
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	})
	kill := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			done <- coordtransport.Call(t.Context(), sock, protocol.MethodRunKill, protocol.RunIDParams{RunID: "run-1"}, nil)
		}()
		return done
	}
	announced := func() bool {
		select {
		case <-sub.Events():
			return true
		case <-time.After(2 * time.Second):
			return false
		}
	}

	first := kill()
	if cards := pendingCards(t, svc, m); len(cards) != 1 || cards[0].LevelNote == "" || !announced() {
		t.Fatalf("cards %+v; want one announced card that says why the level asks", cards)
	}
	m.confirms.release(m.turnNow())
	if err := wait(t, first); err == nil {
		t.Fatal("call whose turn ended returned no error")
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodRunPause, protocol.RunIDParams{RunID: "run-gone"}, nil); err == nil {
		t.Fatal("pause of a session that cannot be read returned no error")
	}

	const note = "Asked because this conversation has read text from outside your team."
	retry := kill()
	if !announced() {
		t.Fatal("the retried call's card was not announced")
	}
	cards := pendingCards(t, svc, m)
	if !slices.ContainsFunc(cards, func(c protocol.AssistantConfirmation) bool { return c.LevelNote == note }) {
		t.Fatalf("cards %+v; want one that says %q", cards, note)
	}
	for _, c := range cards {
		if err := svc.Confirm(t.Context(), m.id, c.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	<-retry
}

// A card the level gate raises because the conversation read text from
// outside the team, as after an error reply, is raised and announced as
// every card is, although a rule covers the call.
func TestAnOutsideLevelCardIsAnnounced(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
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
	svc.cfg.Bus = bus
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	const note = "Asked because this conversation has read text from outside your team."
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`), LevelNote: note}
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), kill) }()
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || cards[0].LevelNote != note {
		t.Fatalf("cards %+v; want one that says %q", cards, note)
	}
	select {
	case e := <-sub.Events():
		if p, ok := e.Payload.(events.AssistantCardsPayload); !ok || p.MemberID != "m1" {
			t.Fatalf("event = %+v, want the member's cards changed", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the card was not announced")
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A call the grant gate refuses, as a memory write no running turn vouches
// for, lowers the conversation with the general line: its error is the
// socket's own words, not a served call's.
func TestAGrantRefusalLowersWithTheGeneralLine(t *testing.T) {
	svc, m, _ := newUnattendedService(t)
	ref := contextlevel.Ref{Member: "m1", Kind: contextlevel.KindConversation, Generation: 1}
	contexts := &memContexts{st: map[contextlevel.Ref]contextlevel.State{ref: contextlevel.Start(contextlevel.Seen{Level: contextlevel.Person})},
		drops: map[contextlevel.Ref][]contextlevel.Drop{}}
	svc.cfg.Actions, svc.cfg.Sandbox, svc.cfg.Levels, svc.cfg.Contexts = true, true, &contextlevel.Resolver{}, contexts
	srv := svc.toolServer(m)
	svc.levelTools(srv, ref)
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	})

	write := protocol.AssistantMyMemoryWriteParams{Path: "notes/late.md", Kind: "note", Body: "late"}
	err = coordtransport.Call(t.Context(), sock, protocol.MethodAssistantMyMemoryWrite, write, nil)
	if err == nil || !strings.Contains(err.Error(), "was not run") {
		t.Fatalf("memory write with no turn = %v; want the grant gate's refusal", err)
	}
	if got := contexts.st[ref]; got.Level != contextlevel.Outside || got.Cause != "" {
		t.Fatalf("context after a grant refusal = %+v; want outside with no cause", got)
	}
}
