package coord

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Mail to a session its model provider keeps refusing wakes nothing and
// says so to its sender; who wrote before is told once, and the mail wakes
// the session once its turns start again.
func TestMailToASessionItsProviderRefuses(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 3, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b, c := h.run(0), h.run(1), h.run(2)
	h.peers.pair(a, b, "shared.go")
	h.peers.pair(c, b, "shared.go")
	ctx := t.Context()
	asked, rpcErr := h.svc.Ask(ctx, b, protocol.CoordAskParams{ToRunID: string(a), Body: "which port", IdempotencyKey: "ask-1"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	healthy, rpcErr := h.svc.Reply(ctx, a, protocol.CoordReplyParams{QuestionID: asked.QuestionID, Body: "8080", IdempotencyKey: "reply-0"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if got, err := json.Marshal(healthy); err != nil || string(got) != `{"message_id":"`+healthy.MessageID+`"}` {
		t.Fatalf("a reply to a healthy session returns %s, %v, want its message_id alone", got, err)
	}
	waker.endTurn(b)
	if _, rpcErr = h.svc.Send(ctx, a, sendParams(b, "first")); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	waker.next(t)

	waker.mu.Lock()
	waker.refused, waker.idle[b] = 3, false
	waker.mu.Unlock()
	since := time.Now()
	for range 2 {
		if err := h.svc.TellRefusedSenders(ctx, b, 3, since); err != nil {
			t.Fatal(err)
		}
	}
	notice := fmt.Sprintf("Session %s could not read your message: the model provider refused its last 3 turns.", b)
	count := func(run domain.RunID) (n int) {
		t.Helper()
		inbox, inboxErr := h.svc.Inbox(ctx, run, protocol.CoordInboxParams{})
		if inboxErr != nil {
			t.Fatal(inboxErr)
		}
		for _, m := range inbox.Messages {
			if m.Body == notice {
				n++
			}
		}
		return n
	}
	if got := count(a); got != 1 {
		t.Fatalf("the sender of unread mail got %d notices, want 1", got)
	}
	if got := count(c); got != 0 {
		t.Fatalf("a session that wrote nothing got %d notices", got)
	}

	owner, err := h.db.GetRun(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("needs-attention: the model provider refused its last 3 turns, and this message starts no turn. It is read once its owner %s starts a new conversation or changes the model.", owner.MemberID)
	sent, rpcErr := h.svc.Send(ctx, c, sendParams(b, "second"))
	if rpcErr != nil || sent.RecipientStatus != want {
		t.Fatalf("send receipt %q, %v, want %q", sent.RecipientStatus, rpcErr, want)
	}
	question, rpcErr := h.svc.Ask(ctx, c, protocol.CoordAskParams{ToRunID: string(b), Body: "why", IdempotencyKey: "ask-2"})
	if rpcErr != nil || question.RecipientStatus != want {
		t.Fatalf("ask receipt %q, %v, want %q", question.RecipientStatus, rpcErr, want)
	}
	reply, rpcErr := h.svc.Reply(ctx, a, protocol.CoordReplyParams{QuestionID: asked.QuestionID, Body: "8080", IdempotencyKey: "reply-1"})
	if rpcErr != nil || reply.RecipientStatus != want {
		t.Fatalf("reply receipt %q, %v, want %q", reply.RecipientStatus, rpcErr, want)
	}
	if n := waker.count(); n != 1 {
		t.Fatalf("%d wakes, want only the one before the refusals", n)
	}
}

// Mail a refused turn was woken for is prompted for again once the refusals
// ended, though nothing new arrived.
func TestMailOfRefusedTurnsWakesTheSessionAgain(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	if _, rpcErr := h.svc.Send(t.Context(), a, sendParams(b, "first")); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	first := waker.next(t)
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 1 {
		t.Fatalf("%d wakes for one message, want 1", n)
	}
	h.svc.MailOwedAgain(b)
	h.svc.WakeIdle(b)
	if again := waker.next(t); again != first {
		t.Fatalf("the wake after the refusals is %q, want %q", again, first)
	}
}
