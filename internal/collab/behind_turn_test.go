package collab

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A notice that failed to record is tried again; one recorded is not, even
// when publishing the message after it failed.
func TestBehindTurnNoticeIsRecordedOnce(t *testing.T) {
	st, clock, ws, owner, _, run := setupCollab(t)
	st.messages["m"] = &store.RoomMessage{
		ID: "m", WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, ActorDisplayName: "Owner",
		Kind: store.RoomMessageSteerRequest, Body: "m", State: store.RoomMessageSent, AgentDelivery: store.AgentQueued,
	}
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	flakyBus := &failingCollabBus{Bus: bus, err: errors.New("bus down")}
	turn := clock.Now().Add(-time.Hour)
	var notices []string
	noticeErr := errors.New("log closed")
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Bus: flakyBus, Now: clock.Now,
		BehindTurns: func(before time.Time) map[domain.RunID][]acphost.Behind {
			return map[domain.RunID][]acphost.Behind{run.ID: {{Tag: "m", QueuedAt: before.Add(-time.Second), TurnStartedAt: turn}}}
		},
		Notice: func(_ domain.RunID, _, _, description string) error {
			if noticeErr != nil {
				return noticeErr
			}
			notices = append(notices, description)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	told, err := service.noticeBehindTurn(context.Background(), map[string]bool{})
	if !errors.Is(err, noticeErr) || len(told) != 0 {
		t.Fatalf("a failed notice = %v, told %v; want the error and nothing told", err, told)
	}
	noticeErr = nil
	for range 2 {
		if told, err = service.noticeBehindTurn(context.Background(), told); !told["m"] || !errors.Is(err, flakyBus.err) && err != nil {
			t.Fatalf("told = %v, %v after the notice was recorded", told, err)
		}
	}
	want := "A message from Owner has been queued behind a turn running since " + turn.UTC().Format("2006-01-02 15:04 UTC") + ". It is delivered when the turn ends."
	if len(notices) != 1 || notices[0] != want {
		t.Fatalf("notices = %q, want once %q", notices, want)
	}
}
