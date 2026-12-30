package scheduler

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const behindTurnTitle = "Message queued behind the turn"

// behindTurnRoom is roomSender's room with its overdue worker running every
// few milliseconds on a clock that skip moves QueuedBehindTurnAfter ahead, so
// a message queued before has then waited that long for it.
func behindTurnRoom(t *testing.T, e *testEnv, run *domain.Run) (send func(string, bool) (collab.Result, error), skip func()) {
	t.Helper()
	var ahead atomic.Int64
	var passes atomic.Uint64
	room, send := roomSender(t, e, run, func(cfg *collab.Config) {
		cfg.Now = func() time.Time { return time.Now().UTC().Add(time.Duration(ahead.Load())) }
		cfg.WorkerInterval = 5 * time.Millisecond
		cfg.BehindTurns = func(before time.Time) map[domain.RunID][]acphost.Behind {
			passes.Add(1)
			return e.sched.QueuedBehindTurns(before)
		}
		cfg.NoticeQueued = e.sched.NoticeQueued
	})
	if err := room.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Close() })
	return send, func() {
		ahead.Store(int64(collab.QueuedBehindTurnAfter + time.Second))
		// The first scan may already have read the old clock. The third
		// starts after the second has finished recording notices.
		target := passes.Load() + 3
		waitFor(t, "a complete notice pass", func() bool { return passes.Load() >= target })
	}
}

// queuedBehind is the room message id as run's queue reports it.
func queuedBehind(e *testEnv, run domain.RunID, id string) (acphost.Behind, bool) {
	for _, b := range e.sched.QueuedBehindTurn(run) {
		if b.Tag == id {
			return b, true
		}
	}
	return acphost.Behind{}, false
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

func TestOverlapSteersOnlyIntoAnActiveEnhancedTurn(t *testing.T) {
	t.Parallel()
	for _, supported := range []bool{true, false} {
		e, rt := newACPEnv(t)
		if !supported {
			rt.fixture.Initialize = bytes.Replace(rt.fixture.Initialize, []byte(`"supported": true`), []byte(`"supported": false`), 1)
		}
		run := e.launchACP(t, acpmock.PromptWait)
		e.waitAgentWorking(t, run.ID)
		sent, err := e.sched.SteerOverlap(t.Context(), run.ID, "Conflict on a.go")
		if err != nil || sent != supported || e.sched.acp.session(run.ID).State().Queued != 0 {
			t.Fatalf("steering supported=%v, sent=%v err=%v", supported, sent, err)
		}
		if err = e.sched.ACPCancel(t.Context(), run.ID); err != nil {
			t.Fatal(err)
		}
	}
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
			send, skip := behindTurnRoom(t, e, run)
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
			// Many worker ticks pass before the message has waited long
			// enough: none tells it.
			time.Sleep(100 * time.Millisecond)
			if notices := behindTurnNotices(t, e, run.ID); len(notices) != 0 {
				t.Fatalf("notices before the message waited %v = %q", collab.QueuedBehindTurnAfter, notices)
			}
			skip()
			waitFor(t, "the notice", func() bool { return len(behindTurnNotices(t, e, run.ID)) > 0 })
			behind, ok := queuedBehind(e, run.ID, r.Message.ID)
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
			if _, ok := queuedBehind(e, run.ID, r.Message.ID); ok {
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
	_, skip := behindTurnRoom(t, e, run)
	msg := &store.RoomMessage{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
		Body: "no turn holds this", IdempotencyKey: "no turn",
	}
	if ok, err := e.db.CreateClaimedRoomMessage(t.Context(), msg); err != nil || !ok {
		t.Fatalf("create claimed = %v, %v", ok, err)
	}
	if err := e.db.TransitionRoomMessage(t.Context(), msg.ID, store.RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.MarkRoomMessageAgentQueued(t.Context(), msg.ID); err != nil || !ok {
		t.Fatalf("mark queued = %v, %v", ok, err)
	}
	skip()
	if _, ok := queuedBehind(e, run.ID, msg.ID); ok {
		t.Fatal("a message no turn holds reads as queued behind one")
	}
	if notices := behindTurnNotices(t, e, run.ID); len(notices) != 0 {
		t.Fatalf("notices = %q, want none", notices)
	}
}

// The notice that a message waits behind the turn travels with the queued
// prompt across a save and a wake while the turn still runs: it is told once.
func TestABehindTurnNoticeIsToldOnceAcrossTheMemoryGuardsSave(t *testing.T) {
	t.Parallel()
	const body = "room message told once across the save"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run := e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning)
	id := startRoom(t, e, e.sched, run.ID, func(cfg *collab.Config) {
		cfg.Now = func() time.Time { return time.Now().UTC().Add(collab.QueuedBehindTurnAfter + time.Second) }
		cfg.BehindTurns, cfg.NoticeQueued = e.sched.QueuedBehindTurns, e.sched.NoticeQueued
		// No recovery runs here, and the clock ahead would take the message
		// for one an earlier server process left.
		cfg.Ready, cfg.Reattached = nil, nil
	})(body)
	waitFor(t, "the notice", func() bool { return len(behindTurnNotices(t, e, run.ID)) > 0 })
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if e.asleep(run.ID) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	waitFor(t, "the message queued behind the woken turn", func() bool { _, ok := queuedBehind(e, run.ID, id); return ok })
	time.Sleep(200 * time.Millisecond)
	if notices := behindTurnNotices(t, e, run.ID); len(notices) != 1 {
		t.Fatalf("notices = %q, want one across the save", notices)
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	roomDelivered(t, e, mr.acpRuntime, id, body)
}
