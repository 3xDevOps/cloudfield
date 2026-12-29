package collab

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// wonClaimStore calls claimed after each claim of a message it won.
type wonClaimStore struct {
	*collabStore
	claimed func()
}

func (s wonClaimStore) ClaimRoomMessage(ctx context.Context, id string, now time.Time, force bool, by string) (bool, error) {
	won, err := s.collabStore.ClaimRoomMessage(ctx, id, now, force, by)
	if won {
		s.claimed()
	}
	return won, err
}

// A moderated message claimed for delivery is delivered in the same
// admission as the claim: a protection and an unprotect that start right
// after the claim wait for the delivery, no admission comes between the
// claim and the delivery for them to take, and the agent never gets the
// message once the session was protected.
func TestAModeratedMessageIsNotDeliveredAfterProtectAndUnprotect(t *testing.T) {
	for _, approve := range []bool{false, true} {
		name := "due"
		if approve {
			name = "approved now"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, clock, ws, owner, other, run := setupCollab(t)
			var (
				service   *Service
				claimed   atomic.Bool
				delivered atomic.Bool
				between   atomic.Int32
				protected atomic.Bool
				late      atomic.Bool
				once      sync.Once
				done      = make(chan error, 1)
			)
			// The control service reads its clock inside each admission.
			ctl := control.New(control.Config{Now: func() time.Time {
				if claimed.Load() && !delivered.Load() {
					between.Add(1)
				}
				return clock.Now()
			}})
			lease, _, err := ctl.Acquire(string(run.ID), string(owner.ID), "controller", false)
			if err != nil {
				t.Fatal(err)
			}
			protectAndUnprotect := func() {
				protectErr := service.Protect(ctx, run.ID, owner.ID)
				protected.Store(true)
				if protectErr == nil {
					_, protectErr = st.SetRunProtectedAndCancelQueuedSteerRequests(ctx, run.ID, false, owner.ID, clock.Now())
				}
				done <- protectErr
			}
			hooked := wonClaimStore{collabStore: st, claimed: func() {
				once.Do(func() {
					claimed.Store(true)
					go protectAndUnprotect()
				})
			}}
			service, err = New(Config{
				Store: hooked, Runs: st, Workspaces: st, Control: ctl, Now: clock.Now,
				Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
					late.Store(protected.Load())
					delivered.Store(true)
					return "", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			posted, err := service.Post(ctx, MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: other.ID, Kind: store.RoomMessageSteerRequest, Body: "moderated", IdempotencyKey: "moderated"})
			if err != nil || posted.Message.State != store.RoomMessageQueued {
				t.Fatalf("post = %+v, %v; want it held for moderation", posted.Message, err)
			}
			if approve {
				_, err = service.ApproveNow(ctx, posted.Message.ID, owner.ID, lease.SessionID, lease.Generation)
			} else {
				clock.Add(SteeringDelay + time.Second)
				_, err = service.DeliverDue(ctx, 0)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("protect and unprotect: %v", err)
			}
			if n := between.Load(); n != 0 {
				t.Fatalf("%d admissions came between the claim and the delivery, where a protection can come first", n)
			}
			if late.Load() {
				t.Fatal("the message reached the agent after the session was protected")
			}
		})
	}
}

// A message an earlier server process left waiting behind a paused
// session's turn is cancelled by a protection before the session is
// adopted, and an unprotect before the adoption does not send it again.
func TestAMessageWaitingAcrossARestartStaysCancelledAfterUnprotect(t *testing.T) {
	ctx := context.Background()
	st, clock, ws, owner, other, run := setupCollab(t)
	st.messages["waiting"] = &store.RoomMessage{
		ID: "waiting", WorkspaceID: ws.ID, RunID: run.ID, ActorID: other.ID,
		Kind: store.RoomMessageSteerRequest, Body: "waiting",
		State: store.RoomMessageSent, AgentDelivery: store.AgentQueued, CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}
	clock.Add(time.Second)
	var adopted atomic.Bool
	sent := make(chan string, 1)
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Control: control.New(control.Config{Now: clock.Now}), Now: clock.Now,
		Inject: func(_ context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
			sent <- prompt.Text
			return acphost.OutcomeQueued, nil
		},
		Reattached: func(domain.RunID) ([]string, Reattach) {
			if adopted.Load() {
				return nil, Adopted
			}
			return nil, Undecided
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service.bootAt = clock.Now()
	settled, unsaved := map[string]bool{}, map[string]error{}
	if undecided, err := service.settleAgentQueued(ctx, settled, unsaved); err != nil || !undecided {
		t.Fatalf("before the adoption: undecided %t, %v", undecided, err)
	}
	if err := service.Protect(ctx, run.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRoomMessage(ctx, "waiting"); got.State != store.RoomMessageCancelled || got.Failure == nil || *got.Failure != store.ProtectedFailure {
		t.Fatalf("after protection the message is %+v; want cancelled with the protection's reason", got)
	}
	if _, err := st.SetRunProtectedAndCancelQueuedSteerRequests(ctx, run.ID, false, owner.ID, clock.Now()); err != nil {
		t.Fatal(err)
	}
	adopted.Store(true)
	if _, err := service.settleAgentQueued(ctx, settled, unsaved); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-sent:
		t.Fatalf("sent %q again after the protection cancelled it", body)
	default:
	}
	if got, _ := st.GetRoomMessage(ctx, "waiting"); got.State != store.RoomMessageCancelled {
		t.Fatalf("after the adoption the message is %q, want still cancelled", got.State)
	}
}
