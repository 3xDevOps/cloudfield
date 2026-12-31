package collab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A repeat with steer of a queued message settles it by what the attempt to
// deliver it now proved: uncertain after a steer that failed, unchanged
// after a refusal before anything was sent or once it is no longer queued.
// A repeat that sent nothing answers as the observation it was, with the
// reason only for a refusal.
func TestDeliverNowSettlesByWhatTheSteerProved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		steer        error
		notDelivered string
		want         func(*store.RoomMessage) bool
	}{
		{"steer failed", errors.New("acphost: _session/steering: broken pipe"), "", func(m *store.RoomMessage) bool {
			return m.State == store.RoomMessageUncertain && m.AgentDelivery == "" && m.Failure != nil &&
				m.Failure.Code == "write_uncertain" && strings.Contains(m.Failure.Message, "broken pipe")
		}},
		{"refused before sending", domain.ErrPromptNotSent, domain.ErrPromptNotSent.Error(), func(m *store.RoomMessage) bool {
			return m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentQueued && m.Failure == nil
		}},
		{"not taken", fmt.Errorf("%w: %w", acphost.ErrNotTaken, errors.New("store: database is locked")), "the server did not hand the message to the agent", func(m *store.RoomMessage) bool {
			return m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentQueued && m.Failure == nil
		}},
		{"no longer queued", acphost.ErrNotQueued, "", func(m *store.RoomMessage) bool {
			return m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentQueued && m.Failure == nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st, clock, ws, owner, _, run := setupCollab(t)
			service, err := New(Config{
				Store: st, Runs: st, Workspaces: st, Now: clock.Now,
				Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
					return acphost.OutcomeQueued, nil
				},
				SteerQueued: func(context.Context, domain.RunID, string) (string, error) { return "", tc.steer },
			})
			if err != nil {
				t.Fatal(err)
			}
			in := MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "now", IdempotencyKey: "k"}
			first, err := service.Post(context.Background(), in)
			if err != nil || first.Message.AgentDelivery != store.AgentQueued {
				t.Fatalf("first send = %+v, %v; want queued", first, err)
			}
			in.Steer = true
			got, err := service.Post(context.Background(), in)
			if err != nil || got.Message.ID != first.Message.ID || got.NotDelivered != tc.notDelivered {
				t.Fatalf("deliver now = %+v, %v; want message %q, not delivered %q", got, err, first.Message.ID, tc.notDelivered)
			}
			m, err := st.GetRoomMessage(context.Background(), first.Message.ID)
			if err != nil || !tc.want(m) {
				t.Fatalf("row = %+v (failure %+v), %v", m, m.Failure, err)
			}
		})
	}
}

// A member approves the text a repeat shows, so a repeat with another text
// or other attachments delivers nothing: the stored message is not what was
// approved.
func TestDeliverNowNeedsTheStoredMessagesTextAndAttachments(t *testing.T) {
	t.Parallel()
	st, clock, ws, owner, _, run := setupCollab(t)
	steers := 0
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Now: clock.Now,
		Attachments: func(context.Context, domain.WorkspaceID, domain.RunID, string) error { return nil },
		Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			return acphost.OutcomeQueued, nil
		},
		SteerQueued: func(context.Context, domain.RunID, string) (string, error) {
			steers++
			return acphost.OutcomeInjected, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "what was queued", IdempotencyKey: "k"}
	first, err := service.Post(context.Background(), in)
	if err != nil || first.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("first send = %+v, %v; want queued", first, err)
	}
	in.Steer = true
	for name, differ := range map[string]func(*MessageInput){
		"text":        func(in *MessageInput) { in.Body = "something else" },
		"attachments": func(in *MessageInput) { in.Attachments = []string{"image-one"} },
	} {
		repeat := in
		differ(&repeat)
		got, postErr := service.Post(context.Background(), repeat)
		if postErr != nil || got.Message.ID != first.Message.ID || got.Message.Body != in.Body || got.Message.AgentDelivery != store.AgentQueued ||
			got.Outcome != "" || !strings.Contains(got.NotDelivered, "differ from the stored message") || steers != 0 {
			t.Fatalf("a repeat with other %s = %+v, %v after %d steers; want the queued row, why nothing was delivered, and no steer", name, got, postErr, steers)
		}
	}
	got, err := service.Post(context.Background(), in)
	if err != nil || got.Outcome != acphost.OutcomeInjected || got.NotDelivered != "" || steers != 1 {
		t.Fatalf("the repeat with the stored text = %+v, %v after %d steers; want it steered once", got, err, steers)
	}
}

// lookupSignal reports the agent delivery of each message an idempotent
// repeat finds.
type lookupSignal struct {
	*collabStore
	found chan store.AgentDelivery
}

func (s *lookupSignal) GetRoomMessageByIdempotency(ctx context.Context, actor domain.MemberID, run domain.RunID, key string) (*store.RoomMessage, error) {
	m, err := s.collabStore.GetRoomMessageByIdempotency(ctx, actor, run, key)
	if err == nil {
		s.found <- m.AgentDelivery
	}
	return m, err
}

// A Deliver now that finds the message taken by another one, which the agent
// has not accepted yet, answers once that hand-over settles: with the
// delivered row, not the taken one.
func TestDeliverNowDuringAnotherHandOverAnswersWithTheSettledRow(t *testing.T) {
	t.Parallel()
	st, clock, ws, owner, _, run := setupCollab(t)
	taken, accept := make(chan struct{}), make(chan struct{})
	lookups := &lookupSignal{collabStore: st, found: make(chan store.AgentDelivery, 4)}
	service, err := New(Config{
		Store: lookups, Runs: st, Workspaces: st, Now: clock.Now, Control: control.New(control.Config{}),
		Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			return acphost.OutcomeQueued, nil
		},
		SteerQueued: func(_ context.Context, _ domain.RunID, id string) (string, error) {
			st.mu.Lock()
			m := st.messages[id]
			if m.AgentDelivery != store.AgentQueued {
				st.mu.Unlock()
				return "", acphost.ErrNotQueued
			}
			m.AgentDelivery = store.AgentTaken
			st.mu.Unlock()
			close(taken)
			<-accept
			st.mu.Lock()
			m.AgentDelivery = store.AgentDelivered
			st.mu.Unlock()
			return acphost.OutcomeInjected, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "now", IdempotencyKey: "k"}
	if first, postErr := service.Post(context.Background(), in); postErr != nil || first.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("first send = %+v, %v; want queued", first, postErr)
	}
	in.Steer = true
	type answer struct {
		result Result
		err    error
	}
	winner, loser := make(chan answer, 1), make(chan answer, 1)
	go func() {
		r, postErr := service.Post(context.Background(), in)
		winner <- answer{r, postErr}
	}()
	<-taken
	go func() {
		r, postErr := service.Post(context.Background(), in)
		loser <- answer{r, postErr}
	}()
	for found := range lookups.found {
		if found == store.AgentTaken {
			break
		}
	}
	close(accept)
	if got := <-winner; got.err != nil || got.result.Outcome != acphost.OutcomeInjected || got.result.Message.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the Deliver now that took it = %+v, %v; want injected and delivered", got.result, got.err)
	}
	if got := <-loser; got.err != nil || got.result.Outcome != "" || got.result.NotDelivered != "" || got.result.Message.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the Deliver now during the hand-over = %+v, %v; want the delivered row, nothing sent", got.result, got.err)
	}
}

// Deliver now and the session both report a prompt written to an agent that
// then disconnected; whichever comes second leaves the row uncertain.
func TestAnUnacceptedPromptStaysUncertainAfterDeliverNowSaidSo(t *testing.T) {
	t.Parallel()
	st, clock, ws, owner, _, run := setupCollab(t)
	var delivered func(error)
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Now: clock.Now,
		Inject: func(_ context.Context, _ domain.RunID, _ domain.MemberID, _ domain.AgentPrompt, _ bool, report func(error)) (string, error) {
			delivered = report
			return acphost.OutcomeQueued, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Post(context.Background(), MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "now", IdempotencyKey: "k"})
	if err != nil || first.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("first send = %+v, %v; want queued", first, err)
	}
	if changed, markErr := st.MarkRoomMessageAgentUncertain(context.Background(), first.Message.ID, &store.RoomMessageFailure{Code: "write_uncertain", Message: "deliver now: closed"}); markErr != nil || !changed {
		t.Fatalf("mark uncertain = %v, %v", changed, markErr)
	}
	delivered(acphost.ErrPromptUnaccepted)
	m, err := st.GetRoomMessage(context.Background(), first.Message.ID)
	if err != nil || m.State != store.RoomMessageUncertain {
		t.Fatalf("row = %+v (failure %+v), %v; want it still uncertain", m, m.Failure, err)
	}
}

func TestDeliverNowCancellationDuringAdmission(t *testing.T) {
	st, _, _, _, _, _ := setupCollab(t)
	s := &Service{cfg: Config{Store: st, Runs: st, Workspaces: st, Control: control.New(control.Config{}), SteerQueued: func(context.Context, domain.RunID, string) (string, error) {
		return "", errors.New("unexpected steer")
	}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	err := s.cfg.Control.Admit("run", func() error {
		go func() {
			_, err := s.deliverNow(ctx, MessageInput{}, &store.RoomMessage{RunID: "run"})
			done <- err
		}()
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("deliver now = %v, want cancellation", err)
			}
		case <-time.After(time.Second):
			t.Error("cancelled delivery still waits for admission")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
