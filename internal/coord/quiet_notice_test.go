package coord

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// listedMail runs listed after each listing of unread mail, and fails the
// reading of which of it is quiet while failing is set.
type listedMail struct {
	store.MessageStore
	db      *store.DB
	listed  func()
	failing bool
}

func (m *listedMail) ListUnackedRunMessageIDs(ctx context.Context, run domain.RunID, limit int) ([]string, error) {
	ids, err := m.db.ListUnackedRunMessageIDs(ctx, run, limit)
	if m.listed != nil {
		m.listed()
	}
	return ids, err
}

func (m *listedMail) ListQuietRunMessageIDs(ctx context.Context, ids []string, successStands bool) (map[string]struct{}, error) {
	if m.failing {
		return nil, errors.New("the store is busy")
	}
	return m.db.ListQuietRunMessageIDs(ctx, ids, successStands)
}

// typedWaker types its wakes into run's terminal.
type typedWaker struct {
	*fakeWaker
	run domain.RunID
}

func (w *typedWaker) TypedWake(run domain.RunID) bool { return run == w.run }

// Which unread mail is quiet is read for the one listing a wake took: a
// failed reading, or a notice read just after the listing, prompts no idle
// session, and a notice arriving just after it holds back no typed line for
// other mail.
func TestAWakeReadsQuietMailForItsOwnListing(t *testing.T) {
	waker := &typedWaker{fakeWaker: newFakeWaker()}
	mail := &listedMail{}
	h := newHarness(t, 3, func(c *Config) {
		mail.MessageStore, mail.db = c.Mail, c.Mail.(*store.DB)
		c.Mail, c.WakeAdmission, c.Waker = mail, allowHookWake, waker
	})
	a, idle, typed := h.run(0), h.run(1), h.run(2)
	h.peers.pair(a, typed, "shared.go")
	waker.run = typed
	waker.endTurn(idle)
	ctx := context.Background()

	if _, err := h.svc.NotifyQuiet(ctx, idle, "a limit notice", "limit:1"); err != nil {
		t.Fatal(err)
	}
	// This harness never calls Start, so only the automatic wake is in
	// the wait group. Finish it before changing the next listing's behavior.
	h.svc.wg.Wait()
	mail.failing = true
	h.svc.wakeEnhanced(idle)
	if n := waker.count(); n != 0 {
		t.Fatalf("a wake that could not read which mail is quiet prompted the idle session %d times", n)
	}
	mail.failing = false
	mail.listed = func() {
		mail.listed = nil
		if _, token, _, err := mail.db.DeliverRunMessages(ctx, idle, "", protocol.CoordMaxUnread); err != nil {
			t.Error(err)
		} else if _, _, err = mail.db.AckRunMessages(ctx, idle, token); err != nil {
			t.Error(err)
		}
	}
	h.svc.wakeEnhanced(idle)
	if n := waker.count(); n != 0 {
		t.Fatalf("a quiet notice read after the wake's listing prompted the idle session %d times", n)
	}

	if _, err := h.svc.Send(ctx, a, sendParams(typed, "peer mail")); err != nil {
		t.Fatal(err)
	}
	h.svc.wg.Wait()
	mail.failing = true
	if _, err := h.svc.TypeHeldWake(ctx, typed); err == nil {
		t.Fatal("a typed wake that could not read which mail is quiet returned no error")
	}
	mail.failing = false
	mail.listed = func() {
		mail.listed = nil
		if _, err := h.svc.NotifyQuiet(ctx, typed, "a second notice", "limit:2"); err != nil {
			t.Error(err)
		}
		h.svc.wg.Wait()
		// Idle only now, so no other wake listed its mail first.
		waker.endTurn(typed)
	}
	line, err := h.svc.TypeHeldWake(ctx, typed)
	if err != nil || !line {
		t.Fatalf("the typed wake for peer mail = %t, %v, want a line typed", line, err)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(1); got != want {
		t.Fatalf("the typed line = %q, want %q", got, want)
	}
}
