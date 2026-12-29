//go:build integration

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// An Enhanced session on real Docker and real git that nobody uses for the
// release time loses its sandbox and stays open: its work is on its branch,
// and its checkout went with the file git ignores. A notice the server sends
// on its own clock starts nothing; mail starts a new sandbox whose agent
// takes it on the recorded conversation. Released again, a person's message
// starts one whose checkout holds the branch's work and not the ignored
// file.
func TestIntegrationReleaseAndBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t, func(cfg *Config) {
		// Longer than a build, so a sandbox started for a message takes it
		// before the clock runs out again.
		cfg.PollInterval, cfg.RunReleaseAfter = time.Second, 20*time.Second
	})
	defer env.stop(t)
	var coordination *coord.Service
	for _, n := range env.srv.services {
		if svc, ok := n.svc.(*coord.Service); ok {
			coordination = svc
		}
	}
	if coordination == nil {
		t.Fatal("the server built no coordination service")
	}
	launch := func(task string) string {
		t.Helper()
		var launched protocol.RunResult
		env.call(t, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(env.ws.ID), Harness: "fake", Mode: string(domain.LaunchACP), Task: task}, &launched)
		return launched.Run.ID
	}

	sender := launch("say pong")
	id := launch(acpmock.PromptRun + "cd /workspace && echo release-work > work.txt && echo notes.log > .gitignore && echo scratch > notes.log")
	waitTurns(ctx, t, env.srv, domain.RunID(id), 1)
	row, err := env.srv.Store().GetRun(ctx, domain.RunID(id))
	if err != nil || row.HarnessSessionID == "" {
		t.Fatalf("the session's recorded conversation: %+v, %v", row, err)
	}
	recorded := row.HarnessSessionID

	first := env.waitRun(ctx, t, id, "release by the clock", func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone && r.Sandbox.ReleasedAt != nil
	})
	if domain.RunStatus(first.Status).Terminal() {
		t.Fatalf("the release ended the session: %s (%q)", first.Status, first.Reason)
	}
	waitDestroyed(ctx, t, env.srv, domain.RunID(id))
	if _, err = os.Stat(filepath.Join(env.data, "checkouts", id)); !os.IsNotExist(err) {
		t.Errorf("the checkout after a release with all its work on the branch: %v, want it removed", err)
	}
	repo := filepath.Join(env.data, "repos", string(env.ws.ID)+".git")
	if work := runGit(t, repo, nil, "-c", "safe.directory=*", "show", row.Branch+":work.txt"); work != "release-work\n" {
		t.Errorf("branch %s holds work.txt %q, want the agent's work", row.Branch, work)
	}

	turns := turnsEnded(t, env.srv, domain.RunID(id))
	if err = coordination.NotifyStored(ctx, domain.RunID(sender), domain.RunID(id), "a notice on the server's clock", "", "release-notice"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second)
	if got, now := env.get(t, id), turnsEnded(t, env.srv, domain.RunID(id)); got.Sandbox == nil || got.Sandbox.State != protocol.SandboxNone || now != turns {
		t.Fatalf("after a stored notice the sandbox is %+v and %d more turns ended, want no sandbox and no turn", got.Sandbox, now-turns)
	}
	if err = coordination.Notify(ctx, domain.RunID(sender), domain.RunID(id), "mail from the sender", "", "release-mail"); err != nil {
		t.Fatal(err)
	}
	// Not a turn count: the task's turn and the report reminder after it
	// ended two before the release.
	waitPrompted(ctx, t, env.srv, domain.RunID(id), inboxPrompt)
	quiesce(ctx, t, env.srv, domain.RunID(id))
	if prompts := countPrompts(t, env.srv, domain.RunID(id), inboxPrompt); prompts != 1 {
		t.Errorf("the mail prompted the agent %d times, want once", prompts)
	}
	if got := env.get(t, id); got.ConversationError != "" {
		t.Errorf("the agent mail started did not restore the conversation: %s", got.ConversationError)
	}
	if after, getErr := env.srv.Store().GetRun(ctx, domain.RunID(id)); getErr != nil || after.HarnessSessionID != recorded {
		t.Errorf("the recorded conversation is %q (%v), want %s", after.HarnessSessionID, getErr, recorded)
	}

	env.waitRun(ctx, t, id, "the second release", func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone && r.Sandbox.ReleasedAt != nil && *r.Sandbox.ReleasedAt != *first.Sandbox.ReleasedAt
	})
	var held protocol.RunRoomPostResult
	env.call(t, protocol.MethodRunInject, protocol.RunInjectParams{RunID: id, Message: acpmock.PromptRun + "cat /workspace/work.txt /workspace/notes.log", IdempotencyKey: "after-release"}, &held)
	if held.Outcome != acphost.OutcomeQueued || held.Message.Cause != protocol.RoomCauseSandbox {
		t.Fatalf("a message to a released session is %q with cause %q, want it held for the sandbox it starts", held.Outcome, held.Message.Cause)
	}
	for {
		page, histErr := env.srv.sched.ACPHistory(domain.RunID(id), 0, 0)
		if histErr != nil {
			t.Fatal(histErr)
		}
		if said := assistantText(page.Items); strings.Contains(said, "release-work") {
			if !strings.Contains(said, "No such file") {
				t.Errorf("the new sandbox's agent said %q, want the file git ignored gone", said)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the message never reached a new sandbox's agent; the session is %+v", env.get(t, id))
		case <-time.After(200 * time.Millisecond):
		}
	}
	for _, run := range []string{id, sender} {
		env.closeRun(ctx, t, run)
	}
}
