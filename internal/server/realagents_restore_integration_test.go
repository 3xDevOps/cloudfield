//go:build integration

package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// killAdapter is the shell that kills every child of an ACP keeper in a
// session's container: the agent's ACP server. The bracket keeps the
// script's own command line from matching.
const killAdapter = `for c in /proc/[0-9]*/cmdline; do
	k=${c#/proc/}; k=${k%/cmdline}
	tr '\0' ' ' < "$c" 2>/dev/null | grep -q 'acp-keepe[r] serve ' || continue
	for s in /proc/[0-9]*/status; do
		grep -q "^PPid:[[:space:]]*$k\$" "$s" 2>/dev/null || continue
		p=${s#/proc/}; p=${p%/status}
		kill -9 "$p" && echo "$p"
	done
done`

// restoreCases are TestIntegrationRealAgents' Enhanced restores: every
// agent keeps its conversation through a kill of its ACP server, and a
// Claude Code session whose transcript is gone waits with the agent's
// error for a person's Retry or Start a new conversation.
func (r *realAgents) restoreCases(ctx context.Context, t *testing.T) {
	for _, ag := range r.agents() {
		t.Run(ag.name+"-enhanced-restore", func(t *testing.T) {
			t.Parallel()
			a := r.told(ctx, t, ag, "restore")
			r.killAgent(ctx, t, a)
			a.waitFor(ctx, t, "the killed agent started again", func() bool { return a.noticed("Agent killed") && a.live() })
			if got := a.get(t); got.ConversationError != "" {
				t.Fatalf("the restarted agent did not restore the conversation: %s", got.ConversationError)
			}
			ask := a.marker + "/ask"
			r.model.script(ask, step{command: reportCommand("answered", ask)})
			a.inject(t, ask, "what did the command print?")
			// The command's output is only in the conversation: a new one's
			// brief holds the task, never what a tool printed.
			a.waitFor(ctx, t, "a request of the restarted agent that carries the command's output", func() bool {
				return r.model.saw(tagged(ask), realAgentOutput)
			})
			a.checkInstructions(t, r.model.bodies(tagged(ask))[0])
		})
	}

	t.Run("claude-enhanced-transcript-removed", func(t *testing.T) {
		t.Parallel()
		a := r.told(ctx, t, realAgent{name: "claude", harness: "claude", ctrl: r.ctrl, ssh: r.sshClient}, "lost")
		row, err := a.srv.srv.db.GetRun(ctx, domain.RunID(a.run.ID))
		if err != nil || row.HarnessSessionID == "" {
			t.Fatalf("the session's recorded conversation: %v", err)
		}
		removed := 0
		projects := filepath.Join(r.e.dataDir, "homes", string(r.e.ada.id), ".claude", "projects")
		if err := filepath.WalkDir(projects, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Name() == row.HarnessSessionID+".jsonl" {
				removed++
				return os.Remove(path)
			}
			return err
		}); err != nil || removed == 0 {
			t.Fatalf("remove the transcript of %s under %s: %d removed, %v", row.HarnessSessionID, projects, removed, err)
		}
		r.killAgent(ctx, t, a)
		a.waitFor(ctx, t, "the agent's error for the conversation it did not restore", func() bool { return a.get(t).ConversationError != "" })
		waiting := a.get(t)
		if domain.RunStatus(waiting.Status).Terminal() || !strings.Contains(waiting.ConversationError, "restore conversation "+row.HarnessSessionID) {
			t.Fatalf("the session is %s with %q, want it open, waiting with the agent's error for %s", waiting.Status, waiting.ConversationError, row.HarnessSessionID)
		}
		var listed protocol.AttentionListResult
		if err := a.ctrl.Call(protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: a.workspace}, &listed); err != nil {
			t.Fatalf("attention.list: %v", err)
		}
		if !slices.ContainsFunc(listed.Items, func(it protocol.AttentionItem) bool {
			return it.RunID == a.run.ID && it.Kind == protocol.AttentionKindConversation && it.Reason == "Conversation not restored: "+waiting.ConversationError
		}) {
			t.Errorf("Needs you = %+v, want the session's conversation not restored", listed.Items)
		}

		// Retry asks the agent again, which still has no transcript.
		retry := a.ctrl.Call(protocol.MethodRunConversation, protocol.RunConversationParams{RunID: a.run.ID, Action: protocol.RunConversationRetry}, nil)
		if retry == nil || !strings.Contains(retry.Error(), "restore conversation "+row.HarnessSessionID) {
			t.Fatalf("Retry = %v, want the agent's error again", retry)
		}
		if got := a.get(t); got.ConversationError == "" || domain.RunStatus(got.Status).Terminal() {
			t.Fatalf("after Retry the session is %s with %q, want it still waiting", got.Status, got.ConversationError)
		}

		// Start a new conversation writes the earlier one to the timeline,
		// and the new one's first prompt carries the brief.
		if err := a.ctrl.Call(protocol.MethodRunConversation, protocol.RunConversationParams{RunID: a.run.ID, Action: protocol.RunConversationNew}, nil); err != nil {
			t.Fatalf("Start a new conversation: %v", err)
		}
		if got := a.get(t); got.ConversationError != "" {
			t.Fatalf("the new conversation still shows %q", got.ConversationError)
		}
		noted := false
		a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
			noted = noted || p.Kind == events.TimelineNote && p.Message == "started a new conversation; the earlier one was "+row.HarnessSessionID
		})
		if !noted {
			t.Errorf("no timeline note names the earlier conversation %s", row.HarnessSessionID)
		}
		after := a.marker + "/after"
		r.model.script(after, step{command: reportCommand("answered", after)})
		a.inject(t, after, "carry on.")
		var first string
		a.waitFor(ctx, t, "the new conversation's first request", func() bool {
			requests := r.model.bodies(tagged(after))
			if len(requests) == 0 {
				return false
			}
			first = requests[0]
			return true
		})
		if !strings.Contains(first, row.Task) || strings.Contains(first, realAgentOutput) {
			t.Fatal("the first request must include the earlier task as context without the earlier command's output")
		}
	})
}

// told launches an Enhanced session of ag whose first turn runs the command
// whose output only its conversation holds, and waits for it to settle.
func (r *realAgents) told(ctx context.Context, t *testing.T, ag realAgent, name string) *realAgentRun {
	t.Helper()
	a := &realAgentRun{srv: r.srv, ctrl: ag.ctrl, ssh: ag.ssh, model: r.model, workspace: string(r.e.ws.ID), agent: ag.harness, mode: domain.LaunchACP,
		marker: "real-agent-" + ag.name + "-" + name}
	tell := a.marker + "/tell"
	r.model.script(tell, step{command: realAgentCommand}, step{command: reportCommand("answered", tell)})
	r.launch(t, a, tagged(tell)+" run the command, then report.")
	a.waitIdle(ctx, t, 0)
	return a
}

// killAgent kills the ACP server of a's agent in its container, as the
// kernel or a pkill does.
func (r *realAgents) killAgent(ctx context.Context, t *testing.T, a *realAgentRun) {
	t.Helper()
	cid, err := r.docker.FindByCreationKey(ctx, a.run.ID)
	if err != nil {
		t.Fatalf("find the session's container: %v", err)
	}
	code, stdout, stderr, err := r.docker.Exec(ctx, cid, []string{"/bin/sh", "-c", killAdapter}, "/")
	if err != nil || code != 0 || strings.TrimSpace(stdout) == "" {
		t.Fatalf("kill the agent's ACP server: exit %d, killed %q, %q, %v", code, stdout, stderr, err)
	}
}

func (a *realAgentRun) inject(t *testing.T, script, ask string) {
	t.Helper()
	if err := a.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: a.run.ID, Message: tagged(script) + " " + ask, IdempotencyKey: script,
	}, nil); err != nil {
		t.Fatalf("run.inject: %v", err)
	}
}

// noticed reports whether a's history holds a notice titled title.
func (a *realAgentRun) noticed(title string) bool {
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	return err == nil && slices.ContainsFunc(page.Items, func(it acphost.Item) bool { return it.Notice != nil && it.Notice.Title == title })
}

// live reports whether a's agent has a conversation open.
func (a *realAgentRun) live() bool {
	stream, err := a.srv.srv.sched.ACPSubscribe(domain.RunID(a.run.ID), 0)
	if err != nil {
		return false
	}
	defer stream.Cancel()
	return stream.Items != nil
}
