package scheduler

import (
	"bytes"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A message queued behind a turn whose write to the agent fails once the
// turn ends never reached the agent: it reads uncertain, with no record of
// a handover.
func TestAQueuedMessageWhoseWriteToTheAgentFailsIsNotRecordedHandedOver(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	const body = "never reaches the agent"
	fail := func(line []byte) bool { return bytes.Contains(line, []byte(body)) }
	rt.failStdin.Store(&fail)
	id := roomPoster(t, e, run)(body)
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	var m *store.RoomMessage
	waitFor(t, "the message settled", func() bool {
		var err error
		m, err = e.db.GetRoomMessage(t.Context(), id)
		return err == nil && m.State != store.RoomMessageSent
	})
	if m.State != store.RoomMessageUncertain || m.AgentDelivery == store.AgentDelivered {
		t.Fatalf("the message is %s, %q, %+v; want uncertain, not recorded delivered", m.State, m.AgentDelivery, m.Failure)
	}
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}

// A message that starts an idle agent's turn, whose write to the agent
// fails after the room already answered it sent, is not recorded handed
// over.
func TestAMessageWhoseWriteFailsAfterItReadsSentIsNotRecordedHandedOver(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	const body = "written too late"
	answered := make(chan struct{})
	fail := func(line []byte) bool {
		if !bytes.Contains(line, []byte(body)) {
			return false
		}
		<-answered
		return true
	}
	rt.failStdin.Store(&fail)
	sess := e.sched.acp.session(run.ID)
	_, send := roomSender(t, e, run)
	result, err := send(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Receipt != collab.ReceiptSent || result.Message.State != store.RoomMessageSent {
		t.Fatalf("post = %+v, state %q; want it answered sent", result, result.Message.State)
	}
	close(answered)
	select {
	case <-sess.Done():
	case <-time.After(waitTimeout):
		t.Fatal("the agent's connection did not close after the failed write")
	}
	m, err := e.db.GetRoomMessage(t.Context(), result.Message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.AgentDelivery == store.AgentDelivered {
		t.Fatalf("the message is %s, %q, %+v; want it not recorded delivered", m.State, m.AgentDelivery, m.Failure)
	}
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}
