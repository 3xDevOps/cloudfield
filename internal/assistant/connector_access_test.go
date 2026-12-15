package assistant

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// newAccessQueueWorld is a queueWorld whose server has assistant-access on
// and whose tool socket serves testRead and run.review.
func newAccessQueueWorld(t *testing.T) *queueWorld {
	t.Helper()
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title"}}))
	w := newIdleWorld(t)
	w.access = true
	w.start()
	return w
}

func chatGPT() Origin {
	return ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})
}

// call calls method on the member's live tool socket.
func (w *queueWorld) call(method string) error {
	w.t.Helper()
	sock := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), socketName)
	ctx, cancel := context.WithTimeout(w.t.Context(), 5*time.Second)
	defer cancel()
	return coordtransport.Call(ctx, sock, method, struct{}{}, nil)
}

// running sends a prompt that waits from origin, and waits until its turn
// runs.
func (w *queueWorld) running(key string, origin Origin) Entry {
	w.t.Helper()
	e, err := w.svc.Prompt(w.t.Context(), w.member, acpmock.PromptWait, key, nil, origin)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.until(e.ID, protocol.AssistantQueueRunning)
}

func wantRefused(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("call = %v, want refused: %s", err, want)
	}
}

// TestAConversationThisServerStartedIsUnmarked: an agent this server
// started with no earlier session to resume begins unmarked.
func TestAConversationThisServerStartedIsUnmarked(t *testing.T) {
	w := newAccessQueueWorld(t)
	if w.svc.outsideRead(t.Context(), w.svc.member(w.member)) {
		t.Fatal("a conversation this server started counts as marked")
	}
}

// TestConnectorTurnCannotCallAccessReads: a read behind assistant-access
// is served in a turn the member started, and refused in a connector's.
func TestConnectorTurnCannotCallAccessReads(t *testing.T) {
	w := newAccessQueueWorld(t)
	member := w.running("k0", Door(protocol.AssistantDoorPhone))
	if err := w.call(testRead); err != nil {
		t.Fatalf("%s in the member's turn = %v", testRead, err)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(member.ID, protocol.AssistantQueueFailed)
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.running("k1", chatGPT())
	wantRefused(t, w.call(testRead), testRead+" is not available to connector turns")
}

// TestConnectorTurnRaisesNoMarkReviewedCard: run.review, a card method
// behind assistant-access, is refused in a connector turn before any
// card.
func TestConnectorTurnRaisesNoMarkReviewedCard(t *testing.T) {
	w := newAccessQueueWorld(t)
	w.running("k0", chatGPT())
	wantRefused(t, w.call(protocol.MethodRunReview), protocol.MethodRunReview+" is not available to connector turns")
	if cards, err := w.svc.openCards(t.Context(), w.member); err != nil || len(cards) != 0 {
		t.Fatalf("cards = %+v, %v; want none", cards, err)
	}
}

// TestReadWithNoTurnRunningIsRefused: with no turn running, a read behind
// assistant-access is refused.
func TestReadWithNoTurnRunningIsRefused(t *testing.T) {
	w := newAccessQueueWorld(t)
	wantRefused(t, w.call(testRead), testRead+" needs a turn the member started")
}

// TestConnectorPromptIsRefusedOnAMarkedConversation: a connector cannot
// ask in a conversation that read outside text; a new one lets it.
func TestConnectorPromptIsRefusedOnAMarkedConversation(t *testing.T) {
	w := newAccessQueueWorld(t)
	member := w.running("k0", Door(protocol.AssistantDoorPhone))
	if err := w.call(testRead); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(member.ID, protocol.AssistantQueueFailed)
	_, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT())
	if !errors.Is(err, ErrConversationRead) ||
		err.Error() != "assistant.ask: this conversation has read session content; start a new conversation in Cloudfield to ask from ChatGPT" {
		t.Fatalf("connector prompt on a marked conversation = %v", err)
	}
	if _, err = w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k2", nil, chatGPT())
	if err != nil {
		t.Fatalf("connector prompt in a new conversation = %v", err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
}

// TestConnectorStaysRefusedWithAccessTurnedOff: a conversation that read
// outside text keeps refusing a connector's prompt after the server
// restarts with assistant-access off; a new one lets it.
func TestConnectorStaysRefusedWithAccessTurnedOff(t *testing.T) {
	w := newAccessQueueWorld(t)
	member := w.running("k0", Door(protocol.AssistantDoorPhone))
	if err := w.call(testRead); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(member.ID, protocol.AssistantQueueFailed)
	w.crash()
	w.access = false
	w.start()
	if _, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT()); !errors.Is(err, ErrConversationRead) {
		t.Fatalf("connector prompt on a marked conversation with access off = %v, want refused", err)
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k2", nil, chatGPT())
	if err != nil {
		t.Fatalf("connector prompt in a new conversation = %v", err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
}

// TestNoConversationRecordAdmitsTheConnector: a member with no
// conversation record, so no read ever admitted, takes a connector's
// prompt as their first.
func TestNoConversationRecordAdmitsTheConnector(t *testing.T) {
	w := newIdleWorld(t)
	w.access = true
	w.boot()
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT())
	if err != nil {
		t.Fatalf("first connector prompt of a member with no conversation record = %v", err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
}

// TestNoReadThenRestartAdmitsTheConnector: with assistant-access on, a
// conversation whose turns called no read takes a connector's prompt
// after the server restarts.
func TestNoReadThenRestartAdmitsTheConnector(t *testing.T) {
	w := newAccessQueueWorld(t)
	member := w.running("k0", Door(protocol.AssistantDoorPhone))
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(member.ID, protocol.AssistantQueueFailed)
	w.crash()
	w.start()
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT())
	if err != nil {
		t.Fatalf("connector prompt after a restart in a conversation that read nothing = %v", err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
}

// TestReadThenRestartRefusesTheConnector: with assistant-access on, a
// conversation that read outside text keeps refusing a connector's prompt
// after the server restarts.
func TestReadThenRestartRefusesTheConnector(t *testing.T) {
	w := newAccessQueueWorld(t)
	member := w.running("k0", Door(protocol.AssistantDoorPhone))
	if err := w.call(testRead); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(member.ID, protocol.AssistantQueueFailed)
	w.crash()
	w.start()
	if _, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT()); !errors.Is(err, ErrConversationRead) {
		t.Fatalf("connector prompt on a marked conversation after a restart = %v, want refused", err)
	}
}

// TestConnectorPromptQueuedBeforeAReadIsRefusedWhenSent: a connector's
// prompt queued behind the member's turn fails when its turn would start,
// once that member turn read outside text.
func TestConnectorPromptQueuedBeforeAReadIsRefusedWhenSent(t *testing.T) {
	w := newAccessQueueWorld(t)
	w.running("k0", Door(protocol.AssistantDoorPhone))
	queued, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k1", nil, chatGPT())
	if err != nil || queued.State != protocol.AssistantQueueQueued {
		t.Fatalf("connector prompt behind the member's turn = %+v, %v; want it queued", queued, err)
	}
	if err = w.call(testRead); err != nil {
		t.Fatal(err)
	}
	if err = w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if e := w.until(queued.ID, protocol.AssistantQueueFailed); !strings.Contains(e.Error, "this conversation has read session content") {
		t.Fatalf("queued connector prompt = %+v, want it refused", e)
	}
	for _, sent := range w.sent() {
		if sent == "run echo hi" {
			t.Fatal("the connector's prompt reached the agent")
		}
	}
}

// TestConnectorTurnsShellCannotReadAfterTheTurnEnds: from a connector
// prompt's send until its adapter is stopped, no read behind
// assistant-access is served, whatever turn runs: between the entry's end
// and its adapter's stop, and after a stop that failed, until the next
// start stops that adapter.
func TestConnectorTurnsShellCannotReadAfterTheTurnEnds(t *testing.T) {
	w := newAccessQueueWorld(t)
	m := w.svc.member(w.member)
	turn := w.running("k0", chatGPT())
	adapter := w.host.started()[w.from]
	adapter.stopErr = errors.New("stop refused")
	asMember := func() {
		m.mu.Lock()
		m.running, m.origin = "entry-member", Door(protocol.AssistantDoorPhone)
		m.mu.Unlock()
	}
	noTurn := func() {
		m.mu.Lock()
		m.running, m.origin = "", Origin{}
		m.mu.Unlock()
	}
	betweenEndEntryAndEndTurn := func() error {
		m.op.Lock()
		defer m.op.Unlock()
		if err := w.svc.Cancel(t.Context(), w.member); err != nil {
			return err
		}
		w.until(turn.ID, protocol.AssistantQueueFailed)
		asMember()
		defer noTurn()
		return w.call(testRead)
	}
	wantRefused(t, betweenEndEntryAndEndTurn(), testRead+" is not available to connector turns")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if m.live() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session whose adapter would not stop did not end")
		}
	}
	// The old adapter's shell can reach the next socket.
	sock := filepath.Join(w.dir, "next.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = w.svc.toolServer(m).Serve(ctx, ln) }()
	asMember()
	err = coordtransport.Call(t.Context(), sock, testRead, struct{}{}, nil)
	noTurn()
	wantRefused(t, err, testRead+" is not available to connector turns")
	next := w.running("k1", Door(protocol.AssistantDoorPhone))
	if err := w.call(testRead); err != nil {
		t.Fatalf("%s in the member's turn after the next start stopped the adapter = %v", testRead, err)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.until(next.ID, protocol.AssistantQueueFailed)
}
