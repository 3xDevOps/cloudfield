package collab

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// The notice names the sender the way the room does: the Assistant's
// message with its fixed words, a connector's with its name and the word
// connector.
func TestBehindTurnNoticeNamesWhatSentTheMessage(t *testing.T) {
	st, clock, ws, owner, _, run := setupCollab(t)
	vias := map[string]string{"plain": "", "assistant": domain.ViaAssistant, "connector": "ChatGPT"}
	var queue []acphost.Behind
	for id, via := range vias {
		st.messages[id] = &store.RoomMessage{
			ID: id, WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, ActorDisplayName: "Ada", Via: via,
			Kind: store.RoomMessageSteerRequest, Body: id, State: store.RoomMessageSent, AgentDelivery: store.AgentQueued,
		}
		queue = append(queue, acphost.Behind{Tag: id, TurnStartedAt: clock.Now().Add(-time.Hour)})
	}
	told := map[string]string{}
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Now: clock.Now,
		BehindTurns: func(time.Time) map[domain.RunID][]acphost.Behind {
			return map[domain.RunID][]acphost.Behind{run.ID: queue}
		},
		NoticeQueued: func(_ domain.RunID, id string, n acphost.Notice) (bool, error) {
			told[id] = n.Description
			return true, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.noticeBehindTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"plain": "A message from Ada has", "assistant": "A message from Ada's Assistant has", "connector": "A message from Ada (ChatGPT connector) has"} {
		if !strings.HasPrefix(told[id], want) {
			t.Errorf("%s notice = %q, want it to start %q", id, told[id], want)
		}
	}
}
