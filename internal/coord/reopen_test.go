package coord

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// doneHarness is a harness whose every session's success stands, with a
// value for each time one was reopened.
func doneHarness(t *testing.T, waker *fakeWaker) (*coordHarness, chan struct{}) {
	did := make(chan struct{}, 16)
	h := newHarness(t, 3, func(c *Config) {
		c.WakeAdmission, c.Waker = allowHookWake, waker
		c.SuccessStands = func(context.Context, domain.RunID) bool { return true }
		c.Reopen = func(domain.RunID, time.Time) error { did <- struct{}{}; return nil }
	})
	return h, did
}

func wantReopened(t *testing.T, did chan struct{}, what string) {
	t.Helper()
	select {
	case <-did:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not reopen the session", what)
	}
}

// The sender of a message that leaves a success standing is told so, with
// the command that asks instead, on first send and retry. A question, and a
// message from the session the recipient is attached to, wake and reopen it
// and give the plain status.
func TestOnlyAQuestionOrTheParentReopensADoneSession(t *testing.T) {
	ctx := context.Background()
	waker := newFakeWaker()
	h, did := doneHarness(t, waker)
	peer, done, parent := h.run(0), h.run(1), h.run(2)
	waker.endTurn(done)
	want := fmt.Sprintf("The message is in the session's inbox. The session is done, and this message does not reopen it. "+
		"To ask it for work: `cloudfield-internal ask --to %s --body '<question>'`", done)
	params := sendParams(done, "I merged my part")
	for _, attempt := range []string{"send", "retry"} {
		sent, err := h.svc.Send(ctx, peer, params)
		if err != nil || sent.RecipientStatus != "running" || sent.Hint != want {
			t.Fatalf("%s receipt = %+v, %v; want the plain status and the hint %q", attempt, sent, err, want)
		}
	}
	h.svc.wg.Wait()
	if n := waker.count(); n != 0 {
		t.Fatalf("a peer's message woke a done session %d times", n)
	}

	ask := protocol.CoordAskParams{ToRunID: string(done), Body: "can you rename the flag?", IdempotencyKey: "ask-1"}
	asked, rpcErr := h.svc.Ask(ctx, peer, ask)
	if rpcErr != nil || asked.RecipientStatus != "running" {
		t.Fatalf("ask receipt = %+v, %v; want the plain status", asked, rpcErr)
	}
	if got, want := waker.next(t), protocol.CoordInboxContext(2); !strings.HasPrefix(got, want) {
		t.Fatalf("wake = %q, want it for both messages", got)
	}
	wantReopened(t, did, "a question")
	h.svc.wg.Wait()
	if _, rpcErr = h.svc.Ask(ctx, peer, ask); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	h.svc.wg.Wait()
	if waker.count() != 1 || len(did) != 0 {
		t.Fatalf("a retried question woke again: %d wakes", waker.count())
	}

	self, err := h.db.GetRun(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	child, _, err := h.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent, RootRunID: parent, TreeKey: string(parent),
		WorkspaceID: h.workspace, OwnerID: self.MemberID, AccountID: self.MemberID, Harness: "fake", Mode: domain.LaunchACP, Purpose: "p", Task: "p",
		IdempotencyKey: "p", RequestHash: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.db.CreateRunWithID(ctx, &domain.Run{ID: child.RunID, WorkspaceID: h.workspace, MemberID: self.MemberID, Task: "p", Harness: "fake",
		Mode: domain.LaunchACP, Status: domain.RunRunning}); err != nil {
		t.Fatal(err)
	}
	waker.endTurn(child.RunID)
	sent, rpcErr := h.svc.Send(ctx, parent, sendParams(child.RunID, "one more change"))
	if rpcErr != nil || sent.RecipientStatus != "running" || sent.Hint != "" {
		t.Fatalf("the parent's receipt = %+v, %v; want no hint", sent, rpcErr)
	}
	waker.next(t)
	wantReopened(t, did, "the parent's message")
}

// The wake of one of a done session's own waits, and an inbox full of
// messages that would refuse a question, start a turn that keeps its
// success. A question whose prompt the agent refused reopens it: the agent
// had it.
func TestWakesThatKeepOrReopenASuccess(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		reopens bool
		mail    func(h *coordHarness, peer, done domain.RunID) []*store.RunMessage
	}{
		"wait": {false, func(_ *coordHarness, _, done domain.RunID) []*store.RunMessage {
			return []*store.RunMessage{{FromRun: done, Body: "a wait", IdempotencyKey: "wait:w1:succeeded"}}
		}},
		"full inbox": {false, func(_ *coordHarness, peer, _ domain.RunID) []*store.RunMessage {
			out := make([]*store.RunMessage, protocol.CoordMaxUnread)
			for i := range out {
				out[i] = &store.RunMessage{FromRun: peer, Body: fmt.Sprint(i)}
			}
			return out
		}},
		"refused question": {true, func(_ *coordHarness, peer, _ domain.RunID) []*store.RunMessage {
			return []*store.RunMessage{{FromRun: peer, Kind: store.RunMessageKindQuestion, Body: "ready?"}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			waker := newFakeWaker()
			h, did := doneHarness(t, waker)
			peer, done := h.run(0), h.run(1)
			waker.endTurn(done)
			waker.refuse = name == "refused question"
			for _, m := range tc.mail(h, peer, done) {
				m.WorkspaceID, m.ToRun = h.workspace, done
				if err := h.db.AppendRunMessage(ctx, m, protocol.CoordMaxUnread); err != nil {
					t.Fatal(err)
				}
			}
			h.svc.wakeEnhanced(done)
			waker.next(t)
			if got := len(did) == 1; got != tc.reopens {
				t.Fatalf("the wake reopened the session: %v, want %v", got, tc.reopens)
			}
		})
	}
}

// Mail that starts no turn is handed to a turn in flight as a steer only,
// so a turn that ends first starts no other for it. A question may start
// one.
func TestQuietMailOnlySteers(t *testing.T) {
	ctx := context.Background()
	waker := newFakeWaker()
	h, _ := doneHarness(t, waker)
	peer, done := h.run(0), h.run(1)
	waker.steerable(done)
	if _, err := h.svc.Send(ctx, peer, sendParams(done, "I merged my part")); err != nil {
		t.Fatal(err)
	}
	waker.next(t)
	h.svc.wg.Wait()
	if _, err := h.svc.Ask(ctx, peer, protocol.CoordAskParams{ToRunID: string(done), Body: "ready?", IdempotencyKey: "ask-1"}); err != nil {
		t.Fatal(err)
	}
	waker.next(t)
	h.svc.wg.Wait()
	waker.mu.Lock()
	defer waker.mu.Unlock()
	if len(waker.steerOnly) != 2 || !waker.steerOnly[0] || waker.steerOnly[1] {
		t.Fatalf("steer only, message then question = %v, want true, false", waker.steerOnly)
	}
}
