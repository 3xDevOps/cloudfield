package coord

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A quiet notice to an idle session the server prompts starts no turn, also
// after a server restart, and is counted in the prompt other mail starts.
func TestAQuietNoticeStartsNoTurnInAnIdleSession(t *testing.T) {
	waker := newFakeWaker()
	wakes := func(c *Config) {
		c.WakeAdmission = allowHookWake
		c.Waker = waker
	}
	h := newHarness(t, 2, wakes)
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	waker.endTurn(b)
	ctx := context.Background()

	id, err := h.svc.NotifyQuiet(ctx, b, "a limit notice", "limit:1")
	if err != nil || id == "" {
		t.Fatalf("NotifyQuiet = %q, %v", id, err)
	}
	if again, err := h.svc.NotifyQuiet(ctx, b, "a limit notice", "limit:1"); err != nil || again != id {
		t.Fatalf("the retry = %q, %v, want the first message %q", again, err, id)
	}
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("a quiet notice prompted the idle session %d times", n)
	}
	status, rpcErr := h.svc.Status(ctx, b)
	if rpcErr != nil || status.Unread != 1 {
		t.Fatalf("status = %+v, %v, want the notice unread", status, rpcErr)
	}

	h.restart(t, false, wakes)
	h.svc.wakeEnhanced(b)
	if n := waker.count(); n != 0 {
		t.Fatalf("a quiet notice prompted the idle session %d times after a restart", n)
	}

	if _, err := h.svc.Send(ctx, a, sendParams(b, "peer mail")); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(2)+protocol.CoordReportReminder; got != want {
		t.Fatalf("the prompt for other mail = %q, want %q", got, want)
	}
	inbox, rpcErr := h.svc.Inbox(ctx, b, protocol.CoordInboxParams{})
	if rpcErr != nil || len(inbox.Messages) != 2 || inbox.Messages[0].ID != id || inbox.Messages[0].Body != "a limit notice" {
		t.Fatalf("the inbox = %+v, %v, want the notice first", inbox, rpcErr)
	}
}

// A session that takes a prompt mid-turn is steered with a quiet notice once.
// When its turn ends before the steer is written, nothing is written, and
// the next turn takes it.
func TestAQuietNoticeSteersATurnInFlightAndNeverStartsOne(t *testing.T) {
	waker := newFakeWaker()
	var run domain.RunID
	endsFirst := false
	h := newHarness(t, 1, func(c *Config) {
		c.Waker = waker
		c.WakeAdmission = func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			if endsFirst {
				waker.mu.Lock()
				waker.inTurn[run], waker.idle[run] = false, true
				waker.mu.Unlock()
			}
			return dispatch()
		}
	})
	run = h.run(0)
	ctx := context.Background()
	waker.steerable(run)

	if _, err := h.svc.NotifyQuiet(ctx, run, "first notice", "limit:1"); err != nil {
		t.Fatal(err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1); got != want {
		t.Fatalf("the steer = %q, want %q", got, want)
	}
	h.svc.wakeEnhanced(run)
	if n := waker.count(); n != 1 {
		t.Fatalf("one quiet notice steered %d times", n)
	}

	endsFirst = true
	if _, err := h.svc.NotifyQuiet(ctx, run, "second notice", "limit:2"); err != nil {
		t.Fatal(err)
	}
	h.svc.wakeEnhanced(run)
	h.svc.wakeEnhanced(run)
	if n := waker.count(); n != 1 {
		t.Fatalf("a quiet notice whose turn ended first started a turn: %d prompts", n)
	}
	endsFirst = false
	waker.steerable(run)
	h.svc.wakeEnhanced(run)
	if got, want := waker.next(t), protocol.CoordInboxContext(2); got != want {
		t.Fatalf("the next turn's steer = %q, want %q", got, want)
	}
}

// An idle-wake hook is not answered for a quiet notice and admits no wake
// for it; a command hook, which runs at a tool call, lists it.
func TestAQuietNoticeAdmitsNoIdleHookWake(t *testing.T) {
	h := newHarness(t, 2, func(c *Config) { c.WakeAdmission = allowHookWake })
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	provisionHookRun(t, h, b)
	ctx := context.Background()

	done := startHookCall(t, h, b, protocol.CoordHookStatusParams{WaitSeconds: 1})
	waitHookRegistration(t, h, b, false)
	id, err := h.svc.NotifyQuiet(ctx, b, "a limit notice", "limit:1")
	if err != nil {
		t.Fatal(err)
	}
	if reply := awaitHookReply(t, done); reply.status.WakeAdmitted || len(reply.status.UnreadMessageIDs) != 0 || reply.status.Unread != 0 {
		t.Fatalf("the idle hook = %+v, want no wake and no mail to wake for", reply.status)
	}
	command, rpcErr := h.svc.commandHookStatus(ctx, b, false)
	if rpcErr != nil || command.Unread != 1 || len(command.UnreadMessageIDs) != 1 || command.UnreadMessageIDs[0] != id {
		t.Fatalf("the command hook = %+v, %v, want the notice to announce", command, rpcErr)
	}

	done = startHookCall(t, h, b, protocol.CoordHookStatusParams{WaitSeconds: 30})
	waitHookRegistration(t, h, b, false)
	sent, rpcErr := h.svc.Send(ctx, a, sendParams(b, "peer mail"))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if reply := awaitHookReply(t, done); !reply.status.WakeAdmitted || len(reply.status.UnreadMessageIDs) != 1 || reply.status.UnreadMessageIDs[0] != sent.MessageID {
		t.Fatalf("the idle hook = %+v, want a wake for the peer's mail alone", reply.status)
	}
}

// An agent waiting in inbox --wait is handed a quiet notice by that call.
func TestAQuietNoticeReachesAnInboxWait(t *testing.T) {
	h := newHarness(t, 1)
	run := h.run(0)
	ctx := context.Background()
	type result struct {
		inbox protocol.CoordInboxResult
		err   *protocol.Error
	}
	done := make(chan result, 1)
	go func() {
		inbox, rpcErr := h.svc.Inbox(ctx, run, protocol.CoordInboxParams{WaitSeconds: 30})
		done <- result{inbox, rpcErr}
	}()
	waitHookRegistration(t, h, run, true)
	if _, err := h.svc.NotifyQuiet(ctx, run, "a limit notice", "limit:1"); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || len(got.inbox.Messages) != 1 || got.inbox.Messages[0].Body != "a limit notice" {
		t.Fatalf("the waiting read = %+v, %v, want the notice", got.inbox, got.err)
	}
}
