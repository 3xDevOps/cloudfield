package scheduler

import (
	"bytes"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const behindTurnTitle = "Message queued behind the turn"

// behindTurnRoom is roomSender's room with its overdue worker running on a
// clock QueuedBehindTurnAfter ahead, so a message queued now has waited that
// long for it.
func behindTurnRoom(t *testing.T, e *testEnv, run *domain.Run) func(string, bool) (collab.Result, error) {
	t.Helper()
	room, send := roomSender(t, e, run, func(cfg *collab.Config) {
		cfg.Now = func() time.Time { return time.Now().UTC().Add(collab.QueuedBehindTurnAfter + time.Second) }
		cfg.WorkerInterval = 5 * time.Millisecond
		cfg.BehindTurns, cfg.Notice = e.sched.QueuedBehindTurns, e.sched.RoomNotice
	})
	if err := room.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Close() })
	return send
}

func behindTurnNotices(t *testing.T, e *testEnv, run domain.RunID) []string {
	t.Helper()
	page, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	for _, it := range page.Items {
		if it.Kind == acphost.KindNotice && it.Notice.Title == behindTurnTitle {
			notices = append(notices, it.Notice.Description)
		}
	}
	return notices
}

// The notice offers Deliver now only when the agent can take the message
// into its turn.
func TestAMessageLongQueuedBehindARunningTurnIsToldOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		steerable bool
		next      string
	}{
		{"steerable", true, "Deliver now sends it into the turn."},
		{"without steering", false, "It is delivered when the turn ends."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t)
			if !tc.steerable {
				rt.fixture.Initialize = bytes.Replace(rt.fixture.Initialize, []byte(`"supported": true`), []byte(`"supported": false`), 1)
			}
			run := e.launchACP(t, acpmock.PromptWait)
			e.waitAgentWorking(t, run.ID)
			send := behindTurnRoom(t, e, run)
			r, err := send("behind the turn", false)
			if err != nil {
				t.Fatal(err)
			}
			// The worker's overdue sweep can claim the message between its
			// creation and the send's own claim, and deliver it in its place.
			waitFor(t, "the message queued", func() bool {
				m, err := e.db.GetRoomMessage(t.Context(), r.Message.ID)
				return err == nil && m.AgentDelivery == store.AgentQueued
			})
			started := e.sched.acp.session(run.ID).State().TurnStartedAt
			waitFor(t, "the notice", func() bool { return len(behindTurnNotices(t, e, run.ID)) > 0 })
			behind, ok := e.sched.QueuedBehindTurn(run.ID, r.Message.ID)
			if !ok || !behind.TurnStartedAt.Equal(started.UTC()) || behind.Steerable != tc.steerable {
				t.Fatalf("QueuedBehindTurn = %+v, %v; want the turn's start %v, steerable %v", behind, ok, started, tc.steerable)
			}
			want := "A message from Ada has been queued behind a turn running since " + started.UTC().Format("2006-01-02 15:04 UTC") + ". " + tc.next
			time.Sleep(100 * time.Millisecond)
			if notices := behindTurnNotices(t, e, run.ID); len(notices) != 1 || notices[0] != want {
				t.Fatalf("notices = %q, want once %q", notices, want)
			}
			if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the message taken at the turn's end", func() bool {
				m, err := e.db.GetRoomMessage(t.Context(), r.Message.ID)
				return err == nil && m.AgentDelivery == store.AgentDelivered
			})
			if _, ok := e.sched.QueuedBehindTurn(run.ID, r.Message.ID); ok {
				t.Fatal("a delivered message still reads as queued behind the turn")
			}
		})
	}
}

// A message marked queued that no running turn holds, as one left from a
// session that has since closed, is not told.
func TestNoBehindTurnNoticeWithoutARunningTurn(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the first turn's end", turnEnded("end_turn", 1))
	behindTurnRoom(t, e, run)
	msg := &store.RoomMessage{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
		Body: "no turn holds this", IdempotencyKey: "no turn",
	}
	if err := e.db.CreateRoomMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.ClaimRoomMessage(t.Context(), msg.ID, time.Now(), true, string(e.member.ID)); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if err := e.db.TransitionRoomMessage(t.Context(), msg.ID, store.RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.MarkRoomMessageAgentQueued(t.Context(), msg.ID); err != nil || !ok {
		t.Fatalf("mark queued = %v, %v", ok, err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, ok := e.sched.QueuedBehindTurn(run.ID, msg.ID); ok {
		t.Fatal("a message no turn holds reads as queued behind one")
	}
	if notices := behindTurnNotices(t, e, run.ID); len(notices) != 0 {
		t.Fatalf("notices = %q, want none", notices)
	}
}
