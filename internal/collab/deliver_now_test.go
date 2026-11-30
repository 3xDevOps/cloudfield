package collab

import (
	"context"
	"errors"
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
