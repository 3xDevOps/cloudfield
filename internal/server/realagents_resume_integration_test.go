//go:build integration

package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// resumeCases are TestIntegrationRealAgents' sessions resumed after they
// ended and their end removed their sandbox, or in a terminal after Free
// sandbox released it while they stayed open: every Enhanced agent, Claude Code and Codex in
// a terminal, and a Claude Code Background session, which reopens in a
// terminal, come back in a new sandbox on the recorded conversation and
// answer from before. A terminal session with no conversation recorded
// boots a shell under the new sandbox's line, and a message to it is held,
// not typed.
func (r *realAgents) resumeCases(ctx context.Context, t *testing.T) {
	answers := func(t *testing.T, a *realAgentRun) { r.answersFromBefore(ctx, t, a) }
	for _, ag := range r.agents() {
		t.Run(ag.name+"-enhanced-resume-ended", func(t *testing.T) {
			t.Parallel()
			a := r.told(ctx, t, ag, "ended")
			r.closeSession(ctx, t, a)
			r.resumeEnded(ctx, t, a)
			answers(t, a)
		})
		if _, ok := r.terminalAgents()[ag.name]; !ok {
			continue
		}
		t.Run(ag.name+"-standard-resume-ended", func(t *testing.T) {
			t.Parallel()
			a := r.toldStandard(ctx, t, ag, "ended")
			r.closeSession(ctx, t, a)
			r.resumeEnded(ctx, t, a)
			answers(t, a)
		})
		t.Run(ag.name+"-standard-resume-released", func(t *testing.T) {
			t.Parallel()
			a := r.toldStandard(ctx, t, ag, "released")
			r.releaseSandbox(ctx, t, a)
			r.resumeEnded(ctx, t, a)
			answers(t, a)
		})
	}

	t.Run("claude-background-resume-ended", func(t *testing.T) {
		t.Parallel()
		a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, ssh: r.sshClient, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchHeadless,
			marker: "real-agent-claude-background-resume"}
		tell := a.marker + "/tell"
		r.model.script(tell, step{command: realAgentCommand}, step{command: reportCommand("success", tell)})
		r.launch(t, a, tagged(tell)+" run the command, then report.")
		a.waitFor(ctx, t, "the run's end to finish", func() bool {
			got := a.get(t)
			return domain.RunStatus(got.Status).Terminal() && got.Sandbox != nil && got.Sandbox.State == protocol.SandboxNone
		})
		a.mode = domain.LaunchTUI
		r.resumeEnded(ctx, t, a)
		if got := a.get(t).Mode; got != string(domain.LaunchTUI) {
			t.Fatalf("the resumed Background session runs in mode %q, want a terminal", got)
		}
		answers(t, a)
	})

	t.Run("claude-standard-resume-ended-no-conversation", func(t *testing.T) {
		t.Parallel()
		a := r.toldStandard(ctx, t, realAgent{name: "claude", harness: "claude", ctrl: r.ctrl, ssh: r.sshClient}, "unrecorded")
		r.closeSession(ctx, t, a)
		// As for a session that ended before its agent reported a conversation.
		if err := a.srv.srv.db.SetRunAgentSession(ctx, domain.RunID(a.run.ID), ""); err != nil {
			t.Fatal(err)
		}
		requests := len(r.model.bodies(a.marker))
		r.resumeEnded(ctx, t, a)
		a.waitFor(ctx, t, "the shell of a session with no conversation recorded", func() bool {
			return strings.Contains(a.get(t).ConversationError, "no conversation was recorded")
		})
		a.waitFor(ctx, t, "the line about the new sandbox on the timeline", func() bool {
			noted := false
			a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
				noted = noted || p.Kind == events.TimelineNote && strings.Contains(p.Message, "This session now runs in a new sandbox.")
			})
			return noted
		})
		var posted protocol.RunRoomPostResult
		if err := a.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: tagged(a.marker+"/held") + " echo typed-into-the-shell", IdempotencyKey: a.marker + "/held",
		}, &posted); err != nil {
			t.Fatalf("run.inject: %v", err)
		}
		if posted.Outcome != acphost.OutcomeQueued {
			t.Errorf("a message to the shell is %q, want it held for the agent", posted.Outcome)
		}
		if now := len(r.model.bodies(a.marker)); now != requests || strings.Contains(a.transcript(), "typed-into-the-shell") {
			t.Fatalf("after the resume the model got %d more requests and the terminal shows the message: want neither", now-requests)
		}
	})
}

// answersFromBefore asks a's agent, in its new sandbox, what the command of
// its first turn printed, which only the conversation holds.
func (r *realAgents) answersFromBefore(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	ask := a.marker + "/ask"
	r.model.script(ask, step{command: reportCommand("answered", ask)})
	a.inject(t, ask, "what did the command print?")
	a.waitFor(ctx, t, "a request of the agent in its new sandbox that carries the command's output", func() bool {
		return r.model.saw(tagged(ask), realAgentOutput)
	})
}

func (r *realAgents) closeSession(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	if err := a.ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: a.run.ID, Outcome: string(domain.RunMerged)}, nil); err != nil {
		t.Fatalf("run.close: %v", err)
	}
	a.waitFor(ctx, t, "the ended session's container removed", func() bool {
		_, err := r.docker.FindByCreationKey(ctx, a.run.ID)
		return errors.Is(err, runtime.ErrNotFound)
	})
}

// releaseSandbox frees a's sandbox as cloudfield free does and waits for
// the session to stand open with none.
func (r *realAgents) releaseSandbox(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	if err := a.ctrl.Call(protocol.MethodRunRelease, protocol.RunIDParams{RunID: a.run.ID}, nil); err != nil {
		t.Fatalf("run.release: %v", err)
	}
	a.waitFor(ctx, t, "the released session's container removed", func() bool {
		_, err := r.docker.FindByCreationKey(ctx, a.run.ID)
		return errors.Is(err, runtime.ErrNotFound)
	})
	a.waitFor(ctx, t, "the session open with no sandbox", func() bool {
		got := a.get(t)
		return got.Sandbox != nil && got.Sandbox.State == protocol.SandboxNone && got.Sandbox.ReleasedAt != nil && !domain.RunStatus(got.Status).Terminal()
	})
}

// resumeEnded resumes a's session, which ended or was released and has no
// sandbox left, and waits for its new one.
func (r *realAgents) resumeEnded(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	var resumed protocol.RunResult
	if err := a.ctrl.Call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: a.run.ID}, &resumed); err != nil {
		t.Fatalf("run.resume of the ended session: %v", err)
	}
	if resumed.Run.Status != string(domain.RunNeedsAttention) {
		t.Fatalf("run.resume answered %s, want the session open and needing attention", resumed.Run.Status)
	}
	a.waitFor(ctx, t, "the resumed session's new sandbox", func() bool {
		sandbox := a.get(t).Sandbox
		return sandbox != nil && sandbox.State == protocol.SandboxAwake
	})
	if a.mode == domain.LaunchTUI {
		client := r.sshClient
		if a.ssh != nil {
			client = a.ssh
		}
		a.observer = openObserver(t, client, a.run.ID)
	}
}
