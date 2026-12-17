package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const meanwhile = "run echo meanwhile"

// waited is what a prompt sent during the memory flush got: its entry, the
// entry a resend under its key got, the status's queue then, and how many
// adapters had started before it.
type waited struct {
	entry, replay Entry
	queue         []protocol.AssistantQueueEntry
	adapters      int
	err           error
}

// during sends meanwhile from origin under k2, as the flush runs, and gives
// each answer 3 seconds.
func (w *flushWorld) during(origin Origin) waited {
	out := waited{adapters: len(w.host.started())}
	send := func() (Entry, error) {
		type answer struct {
			e   Entry
			err error
		}
		got := make(chan answer, 1)
		go func() {
			e, err := w.svc.Prompt(context.Background(), w.member, meanwhile, "k2", nil, origin)
			got <- answer{e, err}
		}()
		select {
		case a := <-got:
			return a.e, a.err
		case <-time.After(3 * time.Second):
			return Entry{}, errors.New("no answer within 3s")
		}
	}
	if out.entry, out.err = send(); out.err != nil {
		return out
	}
	if out.replay, out.err = send(); out.err != nil {
		return out
	}
	st, err := w.svc.Status(context.Background(), w.member)
	out.queue, out.err = st.Queue, err
	return out
}

// flushed sends from the dashboard as the flush runs, then runs then; the
// channel gets what the prompt got.
func (w *flushWorld) flushed(then func(waited)) <-chan waited {
	got := make(chan waited, 1)
	w.onFlush = func() {
		r := w.during(Door(protocol.AssistantDoorDashboard))
		if then != nil {
			then(r)
		}
		got <- r
	}
	return got
}

// sentTo is the indexes of the adapters that got meanwhile.
func (w *flushWorld) sentTo() []int {
	var out []int
	for i, e := range w.host.started() {
		for _, raw := range e.agent.Prompts() {
			if strings.Contains(string(raw), meanwhile) {
				out = append(out, i)
			}
		}
	}
	return out
}

func (w *flushWorld) row(id string) store.AssistantQueueEntry {
	w.t.Helper()
	row, err := w.db.AssistantQueueEntry(w.t.Context(), w.member, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return *row
}

// check fails unless got is one accepted entry, queued and in the status.
func (got waited) check(t *testing.T) {
	t.Helper()
	if got.err != nil || got.entry.State != protocol.AssistantQueueQueued || got.replay.ID != got.entry.ID {
		t.Fatalf("prompt during the flush = %+v, resend %+v, %v; want one queued entry", got.entry, got.replay, got.err)
	}
	if !slices.ContainsFunc(got.queue, func(e protocol.AssistantQueueEntry) bool {
		return e.ID == got.entry.ID && e.State == protocol.AssistantQueueQueued
	}) {
		t.Fatalf("status queue during the flush = %+v, want the prompt queued", got.queue)
	}
}

func TestAPromptSentDuringTheMemoryFlushRunsInTheNewConversation(t *testing.T) {
	for _, origin := range []Origin{Door(protocol.AssistantDoorDashboard), ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})} {
		t.Run(origin.Door, func(t *testing.T) {
			w := newFlushWorld(t, true, true)
			flushed := make(chan waited, 1)
			w.onFlush = func() { flushed <- w.during(origin) }
			w.talk()
			w.reset()
			got := <-flushed
			got.check(t)
			again, err := w.svc.Prompt(t.Context(), w.member, meanwhile, "k2", nil, origin)
			if err != nil || again.ID != got.entry.ID {
				t.Fatalf("resend after New conversation = %+v, %v, want entry %s", again, err, got.entry.ID)
			}
			done := w.until(got.entry.ID, protocol.AssistantQueueDone)
			if done.Reply != "meanwhile\n" || done.Origin.Door != origin.Door || w.row(done.ID).Generation != 1 {
				t.Fatalf("entry = %+v in generation %d, want it run in generation 1", done, w.row(done.ID).Generation)
			}
			if n := len(w.sentTo()); n != 1 {
				t.Fatalf("the agent got the prompt %d times, want once", n)
			}
		})
	}
}

func TestAPromptSentDuringAnAgentSwitchRunsWithTheNewAgent(t *testing.T) {
	w := newFlushWorld(t, true, true)
	w.caller = twoAgents{}
	flushed := w.flushed(nil)
	w.talk()
	if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
		t.Fatalf("start codex = %v, %v", live, err)
	}
	got := <-flushed
	got.check(t)
	w.until(got.entry.ID, protocol.AssistantQueueDone)
	row, err := w.svc.stored(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	if to := w.sentTo(); len(to) != 1 || to[0] < got.adapters || row.Agent != "codex" || w.row(got.entry.ID).Generation != 1 {
		t.Fatalf("adapters that got it = %v (the switch started at %d), agent %q, generation %d; want one codex adapter of generation 1",
			to, got.adapters, row.Agent, w.row(got.entry.ID).Generation)
	}
}

// failingDrop fails to delete the queue, which fails the replacement.
type failingDrop struct{ Store }

func (failingDrop) DeleteAssistantQueue(context.Context, domain.MemberID, int64) error {
	return errors.New("store unavailable")
}

func TestAPromptWaitingForAFailedNewConversationEndsUnsent(t *testing.T) {
	w := newFlushWorld(t, true, true)
	w.wrap = func(st Store) Store { return failingDrop{st} }
	flushed := w.flushed(nil)
	w.talk()
	if _, err := w.svc.Reset(t.Context(), w.member); err == nil {
		t.Fatal("New conversation passed with the queue undeletable")
	}
	got := <-flushed
	got.check(t)
	if row := w.row(got.entry.ID); row.State != protocol.AssistantQueueFailed || row.Error != errUnborn.Error() || row.Sent {
		t.Fatalf("entry after the failed replacement = %+v, want it failed unsent", row)
	}
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || !slices.ContainsFunc(st.Queue, func(e protocol.AssistantQueueEntry) bool {
		return e.ID == got.entry.ID && e.Error == errUnborn.Error()
	}) {
		t.Fatalf("status queue = %+v, %v, want the unsent entry with why", st.Queue, err)
	}
	again, err := w.svc.Prompt(t.Context(), w.member, meanwhile, "k2", nil, Door(protocol.AssistantDoorDashboard))
	if err != nil || again.ID == got.entry.ID {
		t.Fatalf("resend under the key = %+v, %v, want a new entry", again, err)
	}
	if done := w.until(again.ID, protocol.AssistantQueueDone); w.row(done.ID).Generation != 0 {
		t.Fatalf("resent entry ran in generation %d, want 0", w.row(done.ID).Generation)
	}
}

func TestAPromptWaitingWhenTheServerRestartedEndsUnsent(t *testing.T) {
	w := newFlushWorld(t, true, true)
	// What a server stopped during New conversation leaves.
	waiting, _, err := w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: "turn-waiting", MemberID: w.member, Generation: 1,
		Key: "k2", Text: meanwhile, Origin: `{"door":"dashboard"}`}, maxQueued)
	if err != nil {
		t.Fatal(err)
	}
	w.start()
	if e := w.until(waiting.ID, protocol.AssistantQueueFailed); e.Error != errUnborn.Error() || w.row(e.ID).Sent {
		t.Fatalf("entry after the restart = %+v, want it failed unsent", w.row(e.ID))
	}
	if len(w.sentTo()) != 0 {
		t.Fatal("the agent got the prompt of a conversation that never started")
	}
	again := w.prompt(meanwhile, "k2")
	if again.ID == waiting.ID {
		t.Fatalf("resend under the key = %+v, want a new entry", again)
	}
	w.until(again.ID, protocol.AssistantQueueDone)
}

func TestASecondNewConversationDiscardsAWaitingPrompt(t *testing.T) {
	w := newFlushWorld(t, true, true)
	// Keeps the prompt from running until the second New conversation.
	flushed := w.flushed(func(waited) { w.svc.member(w.member).queue.Lock() })
	w.talk()
	w.reset()
	_, err := w.svc.Reset(t.Context(), w.member)
	m := w.svc.member(w.member)
	m.queue.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = w.svc.advance(t.Context(), m, ""); err != nil {
		t.Fatal(err)
	}
	got := <-flushed
	got.check(t)
	if _, err = w.svc.Entry(t.Context(), w.member, got.entry.ID); !errors.Is(err, ErrNoEntry) || len(w.sentTo()) != 0 {
		t.Fatalf("entry after a second New conversation = %v, sent to %v; want it deleted unsent", err, w.sentTo())
	}
}

func TestATurnEndingInTheOldConversationLeavesAWaitingPrompt(t *testing.T) {
	w := newFlushWorld(t, true, true)
	type ended struct {
		err   error
		state string
	}
	turnEnd := make(chan ended, 1)
	flushed := w.flushed(func(r waited) {
		// As a turn's end does.
		advanced := make(chan error, 1)
		go func() { advanced <- w.svc.advance(context.Background(), w.svc.member(w.member), "") }()
		var e ended
		select {
		case e.err = <-advanced:
		case <-time.After(3 * time.Second):
			e.err = errors.New("advance did not return within 3s")
		}
		row, err := w.db.AssistantQueueEntry(context.Background(), w.member, r.entry.ID)
		if err == nil {
			e.state = row.State
		}
		e.err = errors.Join(e.err, err)
		turnEnd <- e
	})
	w.talk()
	w.reset()
	got, e := <-flushed, <-turnEnd
	got.check(t)
	if e.err != nil || e.state != protocol.AssistantQueueQueued {
		t.Fatalf("a turn's end during the replacement = %v, left the prompt %q; want it queued", e.err, e.state)
	}
	if done := w.until(got.entry.ID, protocol.AssistantQueueDone); w.row(done.ID).Generation != 1 {
		t.Fatalf("entry ran in generation %d, want 1", w.row(done.ID).Generation)
	}
}

// A turn the flush stopped holds the queue until the replacement ends, so a
// prompt sent after the flush must not wait for the queue.
func TestAPromptSentAfterTheMemoryFlushIsAcceptedAtOnce(t *testing.T) {
	w := newFlushWorld(t, true, true)
	var got waited
	w.wrap = func(st Store) Store {
		return droppingQueue{Store: st, drop: func() { got = w.during(Door(protocol.AssistantDoorDashboard)) }}
	}
	w.start()
	w.prompt(acpmock.PromptWait, "k1")
	w.eventually("the turn runs", func() bool {
		live := w.svc.member(w.member).live()
		return live != nil && live.acp.State().TurnInFlight
	})
	w.reset()
	got.check(t)
	w.until(got.entry.ID, protocol.AssistantQueueDone)
}
