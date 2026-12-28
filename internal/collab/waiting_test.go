package collab

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// failingWaitStore fails the waiting write numbered fail, counting from 1.
type failingWaitStore struct {
	*store.DB
	mu      sync.Mutex
	n, fail int
}

func (s *failingWaitStore) MarkRoomMessageWaiting(ctx context.Context, id string, at time.Time, cause string) (bool, error) {
	s.mu.Lock()
	s.n++
	n := s.n
	s.mu.Unlock()
	if n == s.fail {
		return false, errors.New("disk I/O error")
	}
	return s.DB.MarkRoomMessageWaiting(ctx, id, at, cause)
}

// A message whose waiting write failed reaches no holder of the session,
// and no later take finds it.
func TestAMessageNotRecordedWaitingReachesNoHolder(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.serviceWith(t, func(cfg *Config) { cfg.Store = &failingWaitStore{DB: f.db, fail: 1} })
	sent := f.send(t, svc, "not recorded")
	if sent.State != store.RoomMessageNotSent {
		t.Fatalf("the message is %s, %+v; want not sent", sent.State, sent.Failure)
	}
	f.session.mu.Lock()
	held := len(f.session.held)
	f.session.mu.Unlock()
	if held != 0 {
		t.Fatalf("the session holds %d messages, want none", held)
	}
	if taken, err := f.db.TakeRoomMessage(context.Background(), sent.ID); err != nil || taken {
		t.Fatalf("take = (%v, %v), want refused", taken, err)
	}
}

// A message the session holds whose cause could not be recorded, and which
// letting go did not find, is settled out of the waiting state: whatever
// holds it, no take finds it.
func TestAHeldMessageNotLetGoIsNeverTaken(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.serviceWith(t, func(cfg *Config) {
		cfg.Store = &failingWaitStore{DB: f.db, fail: 2}
		cfg.LetGo = func(domain.RunID, []string) bool { return false }
	})
	sent := f.send(t, svc, "held, not let go")
	f.session.mu.Lock()
	delivered := f.session.held[sent.ID]
	f.session.mu.Unlock()
	if delivered == nil {
		t.Fatal("the session does not hold the message")
	}
	if sent.State == store.RoomMessageSent {
		t.Fatalf("the message is %s, %q; want it not recorded as sent", sent.State, sent.AgentDelivery)
	}
	if taken, err := f.db.TakeRoomMessage(context.Background(), sent.ID); err != nil || taken {
		t.Fatalf("take of the message the session still holds = (%v, %v), want refused", taken, err)
	}
}

// The agent can take a message the session queued before the queueing
// returns; the message then reads sent and delivered.
func TestAMessageTakenBeforeItsQueueingReturnsReadsDelivered(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.serviceWith(t, func(cfg *Config) {
		cfg.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
			if taken, err := f.db.TakeRoomMessage(ctx, prompt.MessageID); err != nil || !taken {
				return "", fmt.Errorf("take = (%v, %v)", taken, err)
			}
			if err := f.db.ConfirmRoomMessage(ctx, prompt.MessageID); err != nil {
				return "", err
			}
			return acphost.OutcomeQueued, nil
		}
	})
	sent := f.send(t, svc, "taken at once")
	if got := f.row(t, sent.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the message is %s, %q, %+v; want sent and delivered", got.State, got.AgentDelivery, got.Failure)
	}
}

// A message written to the agent, whose acceptance the agent's connection
// left unknown before the queueing returns, never waits to be sent again.
func TestAMessageWrittenThenLeftUncertainDoesNotWaitAgain(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.serviceWith(t, func(cfg *Config) {
		cfg.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, delivered func(error)) (string, error) {
			if taken, err := f.db.TakeRoomMessage(ctx, prompt.MessageID); err != nil || !taken {
				return "", fmt.Errorf("take = (%v, %v)", taken, err)
			}
			if err := f.db.ConfirmRoomMessage(ctx, prompt.MessageID); err != nil {
				return "", err
			}
			delivered(acphost.ErrPromptUnaccepted)
			return acphost.OutcomeQueued, nil
		}
	})
	sent := f.send(t, svc, "written, then unknown")
	if got := f.row(t, sent.ID); got.State != store.RoomMessageUncertain || got.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the message is %s, %q, %+v; want uncertain and delivered", got.State, got.AgentDelivery, got.Failure)
	}
	if taken, err := f.db.TakeRoomMessage(context.Background(), sent.ID); err != nil || taken {
		t.Fatalf("take of the written message = (%v, %v), want refused", taken, err)
	}
}

// A message recorded written to the agent still reads delivered when the
// send then ends with an unknown outcome: the sender is told not to send it
// again.
func TestAWrittenMessageWhoseSendEndsUnknownStaysDelivered(t *testing.T) {
	write := func(f *heldFixture, ctx context.Context, id string) error {
		if taken, err := f.db.TakeRoomMessage(ctx, id); err != nil || !taken {
			return fmt.Errorf("take = (%v, %v)", taken, err)
		}
		return f.db.ConfirmRoomMessage(ctx, id)
	}
	for name, change := range map[string]func(f *heldFixture) func(*Config){
		"the connection closes": func(f *heldFixture) func(*Config) {
			return func(cfg *Config) {
				cfg.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
					if err := write(f, ctx, prompt.MessageID); err != nil {
						return "", err
					}
					return "", errors.New("agent connection closed")
				}
			}
		},
		"its hold is not recorded": func(f *heldFixture) func(*Config) {
			return func(cfg *Config) {
				cfg.Store = &failingWaitStore{DB: f.db, fail: 2}
				cfg.LetGo = func(domain.RunID, []string) bool { return false }
				cfg.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, delivered func(error)) (string, error) {
					if err := write(f, ctx, prompt.MessageID); err != nil {
						return "", err
					}
					delivered(nil)
					return acphost.OutcomeQueued, nil
				}
			}
		},
	} {
		f := newHeldFixture(t)
		sent := f.send(t, f.serviceWith(t, change(f)), name)
		if got := f.row(t, sent.ID); got.State != store.RoomMessageUncertain || got.AgentDelivery != store.AgentDelivered {
			t.Errorf("%s: the message is %s, %q, %+v; want uncertain and delivered", name, got.State, got.AgentDelivery, got.Failure)
		}
	}
}

// A held message sent again after a restart, written to the agent whose
// connection then closes before it accepts it, reads uncertain: the agent
// may have it.
func TestAMessageWrittenAgainAfterARestartWhoseOutcomeIsUnknownStaysUncertain(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	sent := f.send(t, svc, "held over a restart")
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	// The restart's cutoff must come after the message's last write.
	time.Sleep(10 * time.Millisecond)
	f.serviceWith(t, func(cfg *Config) {
		cfg.Inject = func(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
			if taken, err := f.db.TakeRoomMessage(ctx, prompt.MessageID); err != nil || !taken {
				return "", fmt.Errorf("take = (%v, %v)", taken, err)
			}
			if err := f.db.ConfirmRoomMessage(ctx, prompt.MessageID); err != nil {
				return "", err
			}
			return "", acphost.ErrPromptUnaccepted
		}
	})
	var got *store.RoomMessage
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got = f.row(t, sent.ID); got.AgentDelivery == store.AgentDelivered && got.State != store.RoomMessageSent {
			break
		}
	}
	if got.State != store.RoomMessageUncertain || got.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the message sent again is %s, %q, %+v; want uncertain and delivered", got.State, got.AgentDelivery, got.Failure)
	}
}
