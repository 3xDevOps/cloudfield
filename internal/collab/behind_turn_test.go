package collab

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// One worker tick records at most noticesPerPass notices; the rest follow
// on later ticks, and a notice that failed to record is tried again.
func TestBehindTurnNoticesAreBoundedPerTick(t *testing.T) {
	st, clock, ws, owner, _, run := setupCollab(t)
	var queue []acphost.Behind
	turn := clock.Now().Add(-time.Hour)
	for i := range noticesPerPass + 2 {
		id := fmt.Sprintf("m%d", i)
		st.messages[id] = &store.RoomMessage{
			ID: id, WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, ActorDisplayName: "Owner",
			Kind: store.RoomMessageSteerRequest, Body: id, State: store.RoomMessageSent, AgentDelivery: store.AgentQueued,
		}
		queue = append(queue, acphost.Behind{Tag: id, TurnStartedAt: turn})
	}
	noticed := map[string]bool{}
	failing := "m0"
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Now: clock.Now,
		BehindTurns: func(time.Time) map[domain.RunID][]acphost.Behind {
			var left []acphost.Behind
			for _, b := range queue {
				if !noticed[b.Tag] {
					left = append(left, b)
				}
			}
			return map[domain.RunID][]acphost.Behind{run.ID: left}
		},
		NoticeQueued: func(_ domain.RunID, id string, _ acphost.Notice) (bool, error) {
			if id == failing {
				return false, errors.New("log closed")
			}
			noticed[id] = true
			return true, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.noticeBehindTurn(context.Background()); err == nil || len(noticed) != noticesPerPass-1 {
		t.Fatalf("first tick = %v, %d noticed; want the failure and %d noticed", err, len(noticed), noticesPerPass-1)
	}
	failing = ""
	if err := service.noticeBehindTurn(context.Background()); err != nil || len(noticed) != noticesPerPass+2 {
		t.Fatalf("second tick = %v, %d noticed; want all %d", err, len(noticed), noticesPerPass+2)
	}
}
