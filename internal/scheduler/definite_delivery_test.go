package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A caller that is gone before the server has read what a delivery needs
// has had nothing written to its agent. The delivery fails as not sent, so
// the message is not stored uncertain, which nothing settles later.
func TestDeliveryACallerLeftBeforeIsNotSent(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "add OAuth login")
	gone, leave := context.WithCancel(t.Context())
	leave()
	_, err := e.sched.Inject(gone, run.ID, e.member.ID, domain.AgentPrompt{Text: "also add tests"}, false, nil)
	if !errors.Is(err, domain.ErrPromptNotSent) || collab.ClassifyReceipt(err) != collab.ReceiptNotSent {
		t.Fatalf("Inject for a caller that left = %v, want it classified not sent", err)
	}
}

// The same for an Enhanced session, up to the write itself: the caller is
// checked once more before the prompt goes on the wire.
func TestEnhancedPromptACallerLeftBeforeIsNotWritten(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	gone, leave := context.WithCancel(t.Context())
	leave()
	_, err := e.sched.acp.prompt(gone, e.sched.acp.session(run.ID), run, domain.AgentPrompt{Text: "hello"}, false, nil)
	if !errors.Is(err, domain.ErrPromptNotSent) || collab.ClassifyReceipt(err) != collab.ReceiptNotSent {
		t.Fatalf("prompt for a caller that left = %v, want it classified not sent", err)
	}
	if prompts := rt.all()[0].wire.prompts(t); len(prompts) != 0 {
		t.Fatalf("%d prompts reached the agent of a caller that had left, want none", len(prompts))
	}
}

// A caller that leaves once the prompt is on the wire does not cut the write
// short: the server waits out its own limit for the agent to accept, and
// the delivery is sent, not uncertain.
func TestEnhancedPromptOutlivesACallerThatLeavesDuringTheWrite(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	go func() {
		for ctx.Err() == nil {
			if len(rt.all()[0].wire.prompts(t)) > 0 {
				leave()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	// The mock agent says nothing while this turn runs, so the server
	// accepts the prompt only when its own wait for a refusal ends.
	outcome, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil)
	if err != nil || outcome != acphost.OutcomeSent {
		t.Fatalf("Inject whose caller left during the write = %q, %v; want it sent", outcome, err)
	}
	if ctx.Err() == nil {
		t.Fatal("the caller never left: the prompt was not seen on the wire")
	}
}

// An agent whose connection closes while the server waits for it to accept
// a prompt may have the prompt. The delivery is uncertain: stored as not
// sent, it would tell the sender that sending it again is safe.
func TestEnhancedPromptWhoseAgentDisconnectsDuringTheWriteIsUncertain(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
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
	_, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptWait}, false, nil)
	if err == nil || collab.ClassifyReceipt(err) != collab.ReceiptUncertain {
		t.Fatalf("Inject whose agent disconnected during the write = %v, want an error classified uncertain", err)
	}
}

// A session that is closing refuses a prompt before any of it is written,
// also before its end is recorded: not sent, not uncertain.
func TestEnhancedPromptToAClosingSessionIsNotSent(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	sess := e.sched.acp.session(run.ID)
	sess.Detach()
	_, err := e.sched.acp.prompt(t.Context(), sess, run, domain.AgentPrompt{Text: "hello"}, false, nil)
	if err == nil || collab.ClassifyReceipt(err) != collab.ReceiptNotSent {
		t.Fatalf("prompt to a closing session = %v, want it classified not sent", err)
	}
	if prompts := rt.all()[0].wire.prompts(t); len(prompts) != 0 {
		t.Fatalf("%d prompts reached the agent of a closing session, want none", len(prompts))
	}
}
