package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// A room message held while the agent starts, written to the agent once it
// started, whose agent then disconnects before accepting it, may have
// reached the agent: it is uncertain, as the same prompt sent directly is
// (TestEnhancedPromptWhoseAgentDisconnectsDuringTheWriteIsUncertain).
func TestEnhancedHeldRoomMessageWhoseAgentDisconnectsDuringTheWriteIsUncertain(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run, open := e.launchOpening(t, rt, "")
	got := make(chan error, 1)
	inject := func(ctx context.Context, id domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
		return e.sched.Inject(ctx, id, actor, prompt, steer, func(err error) {
			got <- err
			delivered(err)
		})
	}
	ctl := control.New(control.Config{})
	room, err := collab.New(collab.Config{Store: e.db, Runs: storetest.Unscoped{DB: e.db}, Workspaces: e.db, Bus: e.bus, Control: ctl, Inject: inject})
	if err != nil {
		t.Fatal(err)
	}
	lease, _, err := ctl.Acquire(string(run.ID), string(e.member.ID), "session", false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := room.Post(t.Context(), collab.MessageInput{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
		Body: acpmock.PromptWait, IdempotencyKey: "held", ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != acphost.OutcomeQueued {
		t.Fatalf("post while the agent starts = %q, want it held as queued", result.Outcome)
	}

	open(nil)
	waitFor(t, "the agent to start", func() bool { return len(rt.all()) > 0 })
	agent := rt.all()[0]
	go func() {
		for t.Context().Err() == nil {
			if len(agent.wire.prompts(t)) > 0 {
				_ = agent.agentOut.Close()
				_ = agent.agentIn.Close()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	var deliveryErr error
	select {
	case deliveryErr = <-got:
	case <-time.After(waitTimeout):
		t.Fatal("the held message's delivery never settled")
	}
	var received []string
	for _, prompt := range agent.wire.prompts(t) {
		received = append(received, textOf(prompt)...)
	}
	if !slices.Contains(received, acpmock.PromptWait) {
		t.Fatalf("the agent received %q, want the held message on the wire before it disconnected", received)
	}
	var m *store.RoomMessage
	waitFor(t, "the held message to settle", func() bool {
		m, err = e.db.GetRoomMessage(t.Context(), result.Message.ID)
		return err == nil && (m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued)
	})
	if m.State != store.RoomMessageUncertain || m.Failure == nil || m.Failure.Code != "agent_disconnected" {
		t.Fatalf("held message the agent received (%q on the wire) before disconnecting is stored %q, failure %+v; its delivered callback got %v (ClassifyReceipt %q); want it uncertain, agent_disconnected",
			received, m.State, m.Failure, deliveryErr, collab.ClassifyReceipt(deliveryErr))
	}
}
