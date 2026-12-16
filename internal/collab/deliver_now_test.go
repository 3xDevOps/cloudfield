package collab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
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
