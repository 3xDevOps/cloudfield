package collab

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// asleepFixture is mentionFixture with the control service a server runs, a
// clock that later moves, and an agent that takes each message it gets.
type asleepFixture struct {
	*mentionFixture
	ctl   *control.Service
	later atomic.Int64
	mu    sync.Mutex
	agent []string
	// state is what Reattached answers.
	state Reattach
}

func newAsleepFixture(t *testing.T) *asleepFixture {
	t.Helper()
	f := &asleepFixture{mentionFixture: newMentionFixture(t)}
	f.ctl = control.New(control.Config{})
	f.svc = f.server(t, time.Hour)
	return f
}

// server is a server process over the fixture's store, whose worker looks
// for work every interval.
func (f *asleepFixture) server(t *testing.T, interval time.Duration) *Service {
	t.Helper()
	return f.serviceWith(t, func(c *Config) {
		c.Control = f.ctl
		c.WorkerInterval = interval
		c.Reattached = func(domain.RunID) ([]string, Reattach) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return nil, f.state
		}
		c.Now = func() time.Time { return time.Now().UTC().Add(time.Duration(f.later.Load())) }
		c.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
			if taken, err := f.db.TakeRoomMessage(ctx, prompt.MessageID); err != nil || !taken {
				return "", errors.Join(acphost.ErrNotTaken, err)
			}
			f.mu.Lock()
			f.agent = append(f.agent, prompt.Text)
			f.mu.Unlock()
			return acphost.OutcomeSent, f.db.ConfirmRoomMessage(ctx, prompt.MessageID)
		}
	})
}

func (f *asleepFixture) got(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.agent, want) {
		t.Fatalf("the agent got %q, want %q", f.agent, want)
	}
}

// getsWhile waits until the agent got want while Reattached answers state,
// and fails when it gets more.
func (f *asleepFixture) getsWhile(t *testing.T, state Reattach, want ...string) {
	t.Helper()
	f.mu.Lock()
	f.state = state
	f.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got := len(f.agent)
		f.mu.Unlock()
		if got >= len(want) {
			break
		}
	}
	time.Sleep(50 * time.Millisecond)
	f.got(t, want...)
}

func (f *asleepFixture) due(t *testing.T) {
	t.Helper()
	if _, err := f.svc.DeliverDue(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
}

// ask is a message of from's that mentions the other member and wakes the
// session with wake.
func (f *asleepFixture) ask(from *domain.Member, key string, wake func(context.Context) error) MessageInput {
	name, member := "Lin", f.other
	if from == f.other {
		name, member = "Ada", f.owner
	}
	in := f.input(store.RoomMessageSteerRequest, key, name+" look", store.RoomMention{MemberID: member.ID, Length: 3})
	in.ActorID, in.Wake = from.ID, wake
	return in
}

// The teammate is told and finds the message while the session still wakes,
// with its control free. A retry meanwhile answers with the stored message,
// and the agent gets it once, also after the sender's client went away.
func TestAMentionIsToldBeforeTheSessionWakes(t *testing.T) {
	f := newAsleepFixture(t)
	ctx, leave := context.WithCancel(t.Context())
	in := f.ask(f.owner, "k", nil)
	wakes := 0
	in.Wake = func(wakeCtx context.Context) error {
		wakes++
		f.told(t, f.other.ID)
		if got := f.unseen(t, f.other); !slices.Equal(got, []string{"Lin look"}) {
			t.Errorf("Lin's unseen mentions during the wake = %q", got)
		}
		if err := f.ctl.TryAdmit(string(f.run.ID), func() error { return nil }); err != nil {
			t.Errorf("the session's control during the wake: %v", err)
		}
		for _, steer := range []bool{false, true} {
			again := in
			again.Steer = steer
			result, err := f.svc.Post(ctx, again)
			if err != nil {
				t.Fatal(err)
			}
			if m := result.Message; m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued || m.Cause != store.CauseSandbox || (result.NotDelivered != "") != steer {
				t.Errorf("a retry with steer %t during the wake = %+v, not delivered %q; want it waiting for the sandbox", steer, m, result.NotDelivered)
			}
		}
		f.due(t)
		f.got(t)
		leave()
		return wakeCtx.Err()
	}
	result, err := f.svc.Post(ctx, in)
	if err != nil || result.Receipt != ReceiptSent || result.Message.AgentDelivery != store.AgentDelivered || wakes != 1 {
		t.Fatalf("post = %+v, %v after %d wakes; want it delivered after one", result, err, wakes)
	}
	f.due(t)
	f.got(t, "Lin look")
	f.told(t)
}

// A message whose session does not wake is not sent, with the wake's error,
// and its mention stands. Sent again, the message takes the mention over as
// it was, so nobody is told twice; the same words after that are new.
func TestAMentionMovesToTheMessageSentAgain(t *testing.T) {
	for name, seen := range map[string]bool{"unseen": false, "seen": true} {
		t.Run(name, func(t *testing.T) {
			f := newAsleepFixture(t)
			listed := func(want ...string) {
				t.Helper()
				messages, err := f.db.ListUnseenMentions(t.Context(), f.other.ID, []domain.RunID{f.run.ID}, 10)
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, m := range messages {
					ids = append(ids, m.ID)
				}
				if !slices.Equal(ids, want) {
					t.Fatalf("Lin's unseen mentions = %q, want %q", ids, want)
				}
			}
			failed, err := f.svc.Post(t.Context(), f.ask(f.owner, "failed", func(context.Context) error { return errors.New("wake the session: no room") }))
			if err != nil || failed.Receipt != ReceiptNotSent || failed.Message.State != store.RoomMessageNotSent || !strings.Contains(failed.Message.Failure.Message, "wake the session: no room") {
				t.Fatalf("post = %+v, %v; want it not sent with the wake's error", failed, err)
			}
			f.told(t, f.other.ID)
			listed(failed.Message.ID)
			if seen {
				if err := f.svc.SeeMentions(t.Context(), f.other.ID, []string{failed.Message.ID}); err != nil {
					t.Fatal(err)
				}
				f.told(t, f.other.ID)
			}
			// A message the Assistant sent as its author since is not theirs.
			assistant := f.input(store.RoomMessageSteerRequest, "assistant", "carry on")
			if _, err := f.svc.Post(domain.WithVia(t.Context(), "the Assistant"), assistant); err != nil {
				t.Fatal(err)
			}

			again := f.post(t, f.ask(f.owner, "again", nil))
			if seen {
				listed()
			} else {
				listed(again.ID)
			}
			if got := f.row(t, again.ID).Mentions; len(got) != 1 || f.row(t, failed.Message.ID).Mentions != nil {
				t.Fatalf("mentions sent again = %+v, of the failed message %+v; want them moved", got, f.row(t, failed.Message.ID).Mentions)
			}
			fresh := f.post(t, f.ask(f.owner, "fresh", nil))
			if seen {
				listed(fresh.ID)
			} else {
				listed(again.ID, fresh.ID)
			}
			f.got(t, "carry on", "Lin look", "Lin look")
		})
	}
}

// The same words after another message of their author's are no retry of the
// one that failed before it: who they mention is told again.
func TestAMentionRepeatedLaterIsNew(t *testing.T) {
	f := newAsleepFixture(t)
	failed := f.post(t, f.ask(f.owner, "failed", func(context.Context) error { return errors.New("no room") }))
	if err := f.svc.SeeMentions(t.Context(), f.other.ID, []string{failed.ID}); err != nil {
		t.Fatal(err)
	}
	f.post(t, f.input(store.RoomMessageSteerRequest, "between", "carry on"))
	f.post(t, f.ask(f.owner, "later", nil))
	if got := f.unseen(t, f.other); !slices.Equal(got, []string{"Lin look"}) {
		t.Fatalf("Lin's unseen mentions = %q, want the later message's", got)
	}
}

// A message waiting for its session to wake is cancelled by protecting the
// session, which its mention outlives, and by its author, who takes the
// mention with it. The agent gets neither.
func TestAMessageCancelledWhileTheSessionWakes(t *testing.T) {
	for name, tc := range map[string]struct {
		cancel func(f *asleepFixture, id string) error
		stands []string
	}{
		"protected": {func(f *asleepFixture, _ string) error {
			return f.svc.Protect(context.Background(), f.run.ID, f.owner.ID)
		}, []string{"Ada look"}},
		"taken back": {func(f *asleepFixture, id string) error {
			_, err := f.svc.TakeBack(context.Background(), f.ws.ID, f.run.ID, id, f.other.ID)
			return err
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAsleepFixture(t)
			if _, _, err := f.ctl.Acquire(string(f.run.ID), string(f.other.ID), "lin", false); err != nil {
				t.Fatal(err)
			}
			result, err := f.svc.Post(t.Context(), f.ask(f.other, "k", func(ctx context.Context) error {
				msg, err := f.db.GetRoomMessageByIdempotency(ctx, f.other.ID, f.run.ID, "k")
				if err != nil {
					return err
				}
				return tc.cancel(f, msg.ID)
			}))
			if err != nil || result.Message.State != store.RoomMessageCancelled || result.Receipt != "" {
				t.Fatalf("post = %+v, %v; want it cancelled", result, err)
			}
			f.got(t)
			if got := f.unseen(t, f.owner); !slices.Equal(got, tc.stands) {
				t.Fatalf("Ada's unseen mentions = %q, want %q", got, tc.stands)
			}
		})
	}
}

// A message held for the member in control is told at once too. Neither the
// end of its 45 seconds nor an approval delivers it into a session that
// still wakes, and each delivers it once after.
func TestAHeldMentionWaitsForTheWakeOnce(t *testing.T) {
	f := newAsleepFixture(t)
	lease, _, err := f.ctl.Acquire(string(f.run.ID), string(f.owner.ID), "ada", false)
	if err != nil {
		t.Fatal(err)
	}
	overdue := f.ask(f.other, "overdue", func(context.Context) error {
		f.told(t, f.owner.ID)
		f.later.Add(int64(SteeringDelay))
		f.due(t)
		f.got(t)
		return nil
	})
	if msg := f.post(t, overdue); msg.State != store.RoomMessageQueued {
		t.Fatalf("post = %+v, want it held", msg)
	}
	f.due(t)
	f.due(t)
	f.got(t, "Ada look")

	approved := make(chan error, 1)
	f.post(t, f.ask(f.other, "approved", func(ctx context.Context) error {
		msg, err := f.db.GetRoomMessageByIdempotency(ctx, f.other.ID, f.run.ID, "approved")
		if err != nil {
			return err
		}
		go func() {
			_, err := f.svc.ApproveNow(context.Background(), msg.ID, f.owner.ID, lease.SessionID, lease.Generation)
			approved <- err
		}()
		select {
		case err := <-approved:
			t.Errorf("an approval ended before the wake: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		f.got(t, "Ada look")
		return nil
	}))
	if err := <-approved; err != nil {
		t.Fatal(err)
	}
	f.got(t, "Ada look", "Ada look")

	denied := f.post(t, f.ask(f.other, "denied", func(ctx context.Context) error {
		msg, err := f.db.GetRoomMessageByIdempotency(ctx, f.other.ID, f.run.ID, "denied")
		if err != nil {
			return err
		}
		_, err = f.svc.Deny(ctx, msg.ID, f.owner.ID, lease.SessionID, lease.Generation)
		return errors.Join(err, errors.New("no room"))
	}))
	failed := f.post(t, f.ask(f.other, "failed", func(context.Context) error { return errors.New("no room") }))
	if denied.State != store.RoomMessageDenied || failed.State != store.RoomMessageNotSent {
		t.Fatalf("after a failed wake the denied message is %s and the held one %s", denied.State, failed.State)
	}
	f.later.Add(int64(SteeringDelay))
	f.due(t)
	f.got(t, "Ada look", "Ada look")
}

// A server killed or stopped while the session wakes leaves the message as
// it was stored, also when the stop fails the wake. The next server wakes
// the session, which it finds asleep, and delivers the message once.
func TestAMessageStoredBeforeTheWakeSurvivesARestart(t *testing.T) {
	for name, tc := range map[string]struct{ held, stopped bool }{
		"sent at once, killed":  {},
		"sent at once, stopped": {stopped: true},
		"held, killed":          {held: true},
		"held, stopped":         {held: true, stopped: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAsleepFixture(t)
			from, state := f.owner, store.RoomMessageSent
			if tc.held {
				from, state = f.other, store.RoomMessageQueued
			}
			next := func() {
				time.Sleep(10 * time.Millisecond)
				f.later.Add(int64(SteeringDelay))
				f.svc = f.server(t, 5*time.Millisecond)
			}
			in := f.ask(from, "k", nil)
			in.Wake = func(context.Context) error {
				first := f.svc
				if !tc.stopped {
					// A killed server does nothing more, so its room is
					// closed before this returns to it.
					next()
					f.getsWhile(t, Asleep, in.Body)
				}
				_ = first.Close()
				return errors.New("wake the session: ptyhost: host closed")
			}
			msg := f.post(t, in)
			if tc.stopped {
				if msg.State != state || msg.Failure != nil || !tc.held && (msg.AgentDelivery != store.AgentQueued || msg.Cause != store.CauseSandbox) {
					t.Fatalf("after the stop the message is %+v, want it left to the next server", msg)
				}
				f.got(t)
				next()
			}
			f.getsWhile(t, Asleep, in.Body)
			if got := f.row(t, msg.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentDelivered {
				t.Fatalf("after the restart the message is %+v, want it delivered", got)
			}
		})
	}
}

// After a restart a sleeping session wakes for a message that waited for
// its wake alone, also past one queued behind the turn it sleeps in. A
// paused session leaves both waiting.
func TestOnlyAMessageThatWaitedForTheWakeWakesTheSession(t *testing.T) {
	f := newAsleepFixture(t)
	for body, cause := range map[string]string{"behind the turn": "", "for the wake": store.CauseSandbox} {
		msg := &store.RoomMessage{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID, Kind: store.RoomMessageSteerRequest, Body: body, IdempotencyKey: body}
		if cause != "" {
			msg.CreatedAt = time.Now().UTC().Add(time.Second)
		}
		if _, err := f.db.CreateClaimedRoomMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		if ok, err := f.db.MarkRoomMessageWaiting(t.Context(), msg.ID, time.Now(), cause); err != nil || !ok {
			t.Fatalf("mark %q waiting = %t, %v", body, ok, err)
		}
	}
	time.Sleep(10 * time.Millisecond)
	f.state = Undecided
	f.server(t, 5*time.Millisecond)
	f.getsWhile(t, Undecided)
	f.getsWhile(t, Asleep, "for the wake")
	f.getsWhile(t, Adopted, "for the wake", "behind the turn")
}
