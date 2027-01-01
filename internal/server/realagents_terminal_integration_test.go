//go:build integration

package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// killTerminalAgent is the shell that kills every child of the supervisor
// of a session's terminal: the agent's command. The supervisor's command
// line starts with the shell that loads its script, which the command line
// of the container's init, holding the same command, does not.
const killTerminalAgent = `for c in /proc/[0-9]*/cmdline; do
	k=${c#/proc/}; k=${k%/cmdline}
	tr '\0' ' ' < "$c" 2>/dev/null | grep -q '^/bin/sh -c state_file=' || continue
	for s in /proc/[0-9]*/status; do
		grep -q "^PPid:[[:space:]]*$k\$" "$s" 2>/dev/null || continue
		p=${s#/proc/}; p=${p%/status}
		kill -9 "$p" && echo "$p"
	done
done`

// terminalAgents are the agents whose Standard session Cloudfield can
// bring back on its recorded conversation, with where the member home
// keeps a conversation's file, which holds its id in its name.
func (r *realAgents) terminalAgents() map[string]string {
	return map[string]string{"claude": ".claude/projects", "codex": ".codex/sessions"}
}

// terminalCases are TestIntegrationRealAgents' Standard sessions whose
// agent is not running: Claude Code and Codex come back on the recorded
// conversation at Resume, a conversation whose file is gone leaves the
// shell with the agent's own error and nothing typed into it, and a
// session launched with no task takes its first message.
func (r *realAgents) terminalCases(ctx context.Context, t *testing.T) {
	for _, ag := range r.agents() {
		conversations, ok := r.terminalAgents()[ag.name]
		if !ok {
			continue
		}
		t.Run(ag.name+"-standard-resume", func(t *testing.T) {
			t.Parallel()
			a := r.toldStandard(ctx, t, ag, "resume")
			r.exitAgent(ctx, t, a)
			if err := a.ctrl.Call(protocol.MethodRunResume, protocol.RunIDParams{RunID: a.run.ID}, nil); err != nil {
				t.Fatalf("run.resume: %v", err)
			}
			if got := a.get(t); got.ConversationError != "" {
				t.Fatalf("the resumed session still says its agent is not running: %s", got.ConversationError)
			}
			ask := a.marker + "/ask"
			r.model.script(ask, step{command: reportCommand("answered", ask)})
			a.inject(t, ask, "what did the command print?")
			// The command's output is only in the conversation.
			a.waitFor(ctx, t, "a request of the resumed agent that carries the command's output", func() bool {
				return r.model.saw(tagged(ask), realAgentOutput)
			})
		})

		t.Run(ag.name+"-standard-conversation-removed", func(t *testing.T) {
			t.Parallel()
			a := r.toldStandard(ctx, t, ag, "gone")
			row, err := a.srv.srv.db.GetRun(ctx, domain.RunID(a.run.ID))
			if err != nil || row.HarnessSessionID == "" {
				t.Fatalf("the session's recorded conversation: %v", err)
			}
			// The file goes once the agent is dead: Claude Code still appends
			// to it after the turn the session saw settle, making it again.
			r.exitAgent(ctx, t, a)
			removed := 0
			kept := filepath.Join(r.e.dataDir, "homes", string(r.e.ada.id), conversations)
			if err := filepath.WalkDir(kept, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.Contains(d.Name(), row.HarnessSessionID) {
					removed++
					return os.Remove(path)
				}
				return err
			}); err != nil || removed == 0 {
				t.Fatalf("remove the conversation %s under %s: %d removed, %v", row.HarnessSessionID, kept, removed, err)
			}
			requests := len(a.model.bodies(a.marker))
			lines := strings.Count(a.transcript(), supervisorExitLine)
			// run.resume returns the agent's exit only when it comes within
			// the settle time. Codex, which starts through its app-server,
			// can take longer to refuse: then the supervisor reports it.
			resume := a.ctrl.Call(protocol.MethodRunResume, protocol.RunIDParams{RunID: a.run.ID}, nil)
			if resume != nil && !strings.Contains(resume.Error(), "as it started; the Terminal tab shows its output") {
				t.Fatalf("run.resume of a conversation whose file is gone = %v, want the agent's exit or none", resume)
			}
			a.waitFor(ctx, t, "the shell the failed resume left", func() bool {
				return strings.Count(a.transcript(), supervisorExitLine) > lines
			})
			a.waitFor(ctx, t, "the session to say again that its agent is not running", func() bool {
				got := a.get(t)
				return strings.HasPrefix(got.ConversationError, "the agent exited with code ") && got.ConversationResumable
			})
			if got := a.get(t); domain.RunStatus(got.Status).Terminal() {
				t.Fatalf("the session is %s, want it open", got.Status)
			}
			if after, err := a.srv.srv.db.GetRun(ctx, domain.RunID(a.run.ID)); err != nil || after.HarnessSessionID != row.HarnessSessionID {
				t.Fatalf("the recorded conversation is %q (%v), want %s kept", after.HarnessSessionID, err, row.HarnessSessionID)
			}
			// Held, not typed into the shell: no new conversation started
			// to take it either.
			held := a.marker + "/held"
			a.inject(t, held, "echo typed-into-the-shell")
			if now := len(a.model.bodies(a.marker)); now != requests || strings.Contains(a.transcript(), "typed-into-the-shell") {
				t.Fatalf("after the failed resume the model got %d more requests and the terminal shows the message: want neither", now-requests)
			}
		})
	}

	t.Run("claude-standard-first-message", func(t *testing.T) {
		t.Parallel()
		a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, ssh: r.sshClient, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchTUI,
			marker: "real-agent-claude-first"}
		r.launch(t, a, "")
		first := a.marker + "/first"
		r.model.script(first, step{command: reportCommand("answered", first)})
		// An agent launched with no task has reported nothing yet.
		a.inject(t, first, "say hello.")
		a.waitFor(ctx, t, "the first message's request", func() bool { return len(a.model.bodies(tagged(first))) > 0 })
		if got := a.get(t); got.ConversationError != "" {
			t.Fatalf("the session says %q of an agent that runs", got.ConversationError)
		}
	})
}

// supervisorExitLine is the supervisor's line at an agent's exit as
// realAgentRun.transcript shows it, with no whitespace.
const supervisorExitLine = "[cloudfield]theagentexitedwithcode"

// toldStandard launches a Standard session of ag whose first turn runs the
// command whose output only its conversation holds, and waits for it to
// settle.
func (r *realAgents) toldStandard(ctx context.Context, t *testing.T, ag realAgent, name string) *realAgentRun {
	t.Helper()
	a := &realAgentRun{srv: r.srv, ctrl: ag.ctrl, ssh: ag.ssh, model: r.model, workspace: string(r.e.ws.ID), agent: ag.harness, mode: domain.LaunchTUI,
		marker: "real-agent-" + ag.name + "-terminal-" + name}
	tell := a.marker + "/tell"
	r.model.script(tell, step{command: realAgentCommand}, step{command: reportCommand("answered", tell)})
	r.launch(t, a, tagged(tell)+" run the command, then report.")
	a.waitIdle(ctx, t, 0)
	return a
}

// exitAgent kills the command a's terminal runs, as the kernel or a pkill
// does, and waits for the shell its supervisor leaves and for the session
// to say its agent is not running and can be resumed.
func (r *realAgents) exitAgent(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	cid, err := r.docker.FindByCreationKey(ctx, a.run.ID)
	if err != nil {
		t.Fatalf("find the session's container: %v", err)
	}
	code, stdout, stderr, err := r.docker.Exec(ctx, cid, []string{"/bin/sh", "-c", killTerminalAgent}, "/")
	if err != nil || code != 0 || strings.TrimSpace(stdout) == "" {
		t.Fatalf("kill the agent's command: exit %d, killed %q, %q, %v", code, stdout, stderr, err)
	}
	a.waitFor(ctx, t, "the shell the supervisor leaves", func() bool { return strings.Contains(a.transcript(), supervisorExitLine) })
	a.waitFor(ctx, t, "the session to say its agent is not running", func() bool {
		got := a.get(t)
		return strings.HasPrefix(got.ConversationError, "the agent exited with code ") && got.ConversationResumable &&
			got.Status == string(domain.RunNeedsAttention) && strings.HasPrefix(got.Reason, "agent not running: ")
	})
}
