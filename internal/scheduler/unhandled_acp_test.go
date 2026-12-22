package scheduler

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// failingOutputBus fails to publish what an agent's output says.
type failingOutputBus struct {
	*events.InProc
	fail *failFor
}

func (b failingOutputBus) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	switch e.Payload.(type) {
	case events.AgentEventPayload, events.RunCostPayload:
		if b.fail.is(e.RunID) {
			panic("agent output not handled")
		}
	}
	return b.InProc.Publish(ctx, e)
}

func TestAnAgentTheServerFailsToHandleIsDisconnected(t *testing.T) {
	log, fail := captureLog(t), &failFor{}
	e, _ := newACPEnv(t, func(cfg *Config) { cfg.Bus = failingOutputBus{cfg.Bus.(*events.InProc), fail} })
	run, other := e.launchACP(t, ""), e.launchACP(t, "")
	fail.set(run.ID)
	_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil)
	waitReason(t, e, run.ID, "enhanced session ended: Cloudfield could not handle this session's agent: agent output not handled")
	log.hasFailure(t, run.ID, "agent output not handled")
	if inputs, _ := e.sched.InputState(run.ID); len(inputs) != 0 {
		t.Errorf("pending inputs = %v, want none", inputs)
	}
	if _, err := e.sched.Inject(t.Context(), other.ID, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil); err != nil {
		t.Errorf("Inject into the other session: %v", err)
	}
	waitFor(t, "the other session's turn to end", func() bool {
		row, err := e.db.GetRun(t.Context(), other.ID)
		return err == nil && row.Status == domain.RunNeedsAttention && row.Reason == turnEndedReason
	})
}
