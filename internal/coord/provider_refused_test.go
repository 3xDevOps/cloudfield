package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	// Read, though no later inbox call acknowledged it.
	if _, rpcErr := h.svc.Send(ctx, c, sendParams(b, "read before")); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if inbox, rpcErr := h.svc.Inbox(ctx, b, protocol.CoordInboxParams{}); rpcErr != nil || len(inbox.Messages) != 1 {
		t.Fatalf("inbox = %+v, %v, want the message", inbox, rpcErr)
	}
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
		t.Fatalf("a session whose mail was read got %d notices", got)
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
	h.svc.cfg.Children = parentOf{child: b, parent: c}
	h.svc.cfg.Controlled = func(run domain.RunID) bool { return run == b }
	want = "held" + strings.TrimPrefix(want, "needs-attention")
	if sent, rpcErr = h.svc.Send(ctx, c, sendParams(b, "third")); rpcErr != nil || sent.RecipientStatus != want {
		t.Fatalf("send receipt while a member is in control %q, %v, want %q", sent.RecipientStatus, rpcErr, want)
	}
	if n := waker.count(); n != 1 {
		t.Fatalf("%d wakes, want only the one before the refusals", n)
	}
	if _, err = h.db.UpdateRunStatus(ctx, b, domain.RunMerged, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	reply, rpcErr = h.svc.Reply(ctx, a, protocol.CoordReplyParams{QuestionID: asked.QuestionID, Body: "8080", IdempotencyKey: "reply-1"})
	if rpcErr != nil || reply.RecipientStatus != "" {
		t.Fatalf("a retried reply to the ended session has the status %q, %v, want none", reply.RecipientStatus, rpcErr)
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

// A session whose owner no longer reaches the refused session's workspace
// is told nothing of its state, by a reply's receipt or a notice.
func TestARefusedSessionsStateIsToldOnlyWithinReach(t *testing.T) {
	waker := newFakeWaker()
	h := newHarness(t, 1, func(c *Config) {
		c.Store = c.Mail.(*store.DB)
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	ctx := t.Context()
	home := &domain.Workspace{Name: "home", BaseBranch: domain.DefaultBaseBranch}
	if err := h.db.CreateWorkspace(ctx, home); err != nil {
		t.Fatal(err)
	}
	owner := h.runs[0].MemberID
	other := h.member(domain.RoleCollaborator)
	for _, grant := range []struct {
		ws domain.WorkspaceID
		m  domain.MemberID
	}{{h.workspace, owner}, {home.ID, owner}, {home.ID, other.ID}, {h.workspace, other.ID}} {
		if err := h.db.GrantWorkspace(ctx, grant.ws, grant.m, ""); err != nil {
			t.Fatal(err)
		}
	}
	peer := &domain.Run{WorkspaceID: home.ID, MemberID: other.ID, Task: "peer", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := h.db.CreateRun(ctx, peer); err != nil {
		t.Fatal(err)
	}
	refused := h.run(0)
	asked, rpcErr := h.svc.Ask(ctx, refused, protocol.CoordAskParams{ToRunID: string(peer.ID), Body: "why", IdempotencyKey: "ask"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if _, rpcErr = h.svc.Send(ctx, peer.ID, sendParams(refused, "hello")); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if err := h.db.RevokeWorkspaceGrant(ctx, h.workspace, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	waker.mu.Lock()
	waker.refused = 3
	waker.mu.Unlock()
	reply, rpcErr := h.svc.Reply(ctx, peer.ID, protocol.CoordReplyParams{QuestionID: asked.QuestionID, Body: "because", IdempotencyKey: "reply"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if got, err := json.Marshal(reply); err != nil || string(got) != `{"message_id":"`+reply.MessageID+`"}` {
		t.Fatalf("the reply returns %s, %v, want its message_id alone", got, err)
	}
	if err := h.svc.TellRefusedSenders(ctx, refused, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	inbox, rpcErr := h.svc.Inbox(ctx, peer.ID, protocol.CoordInboxParams{})
	if rpcErr != nil || len(inbox.Messages) != 1 || inbox.Messages[0].Kind != protocol.CoordMessageKindQuestion {
		t.Fatalf("the sender's inbox = %+v, %v, want only the question", inbox.Messages, rpcErr)
	}
}

// clearingWaker ends the refusals after it handed over its first prompt,
// before the wake marks the mail.
type clearingWaker struct {
	*fakeWaker
	clear func(domain.RunID)
}

func (w *clearingWaker) Wake(ctx context.Context, run domain.RunID, prompt string) error {
	err := w.fakeWaker.Wake(ctx, run, prompt)
	if w.clear != nil {
		w.clear(run)
		w.clear = nil
	}
	return err
}

// Refusals that end between a wake's prompt and its mark leave the mail
// owed: the turn that prompt started may have been refused.
func TestMailStaysOwedWhenRefusalsEndBeforeItsWakeMarksIt(t *testing.T) {
	waker := &clearingWaker{fakeWaker: newFakeWaker()}
	h := newHarness(t, 2, func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.clear = func(run domain.RunID) {
		h.svc.MailOwedAgain(run)
		waker.endTurn(run)
	}
	waker.endTurn(b)
	if _, rpcErr := h.svc.Send(t.Context(), a, sendParams(b, "first")); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	first := waker.next(t)
	h.svc.WakeIdle(b)
	if again := waker.next(t); again != first {
		t.Fatalf("the wake after the refusals is %q, want %q", again, first)
	}
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 2 {
		t.Fatalf("%d wakes, want 2: the second one marked the mail", n)
	}
}
