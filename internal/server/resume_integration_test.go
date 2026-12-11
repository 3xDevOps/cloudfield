//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An ended Enhanced session on real Docker and real git, on a server that
// keeps no sandbox, resumes three times. With its checkout still on disk it
// is reused as it was, ignored file included, and the restore asks the
// agent for the recorded conversation. Once the checkout is gone and a
// person pushed to the branch, a start whose setup script fails leaves the
// session open with no sandbox and the script's error, a message sent then
// is held, and the next resume builds a new checkout at the branch's tip,
// over the same fork point, whose agent takes the held message. The name
// stays short: t.TempDir holds it, and the data directory under it holds
// unix sockets, whose paths are capped at 107 bytes.
func TestIntegrationResumeInANewSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t)
	defer env.stop(t)
	call := func(method string, params, out any) {
		t.Helper()
		body, _ := json.Marshal(params)
		var raw json.RawMessage
		if status := postJSON(t, env.web+"/api/v1/"+method, string(body), &raw); status != http.StatusOK {
			t.Fatalf("%s: status %d, %s", method, status, raw)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s: decode %s: %v", method, raw, err)
			}
		}
	}
	get := func(id string) protocol.Run {
		t.Helper()
		var got protocol.RunResult
		call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &got)
		return got.Run
	}
	waitRun := func(id, what string, done func(protocol.Run) bool) protocol.Run {
		t.Helper()
		for {
			got := get(id)
			if done(got) {
				return got
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no %s: the session is %s with sandbox %+v and conversation error %q", what, got.Status, got.Sandbox, got.ConversationError)
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	sandbox := func(state string) func(protocol.Run) bool {
		return func(r protocol.Run) bool { return r.Sandbox != nil && r.Sandbox.State == state }
	}
	resume := func(id string) {
		t.Helper()
		var resumed protocol.RunResult
		call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: id}, &resumed)
		if resumed.Run.Status != string(domain.RunNeedsAttention) {
			t.Fatalf("run.resume answered %s, want the session open and needing attention", resumed.Run.Status)
		}
	}
	closeRun := func(id string) {
		t.Helper()
		call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: id, Outcome: string(domain.RunMerged)}, nil)
		waitDestroyed(ctx, t, env.srv, domain.RunID(id))
	}
	setup := func(script string) {
		t.Helper()
		call(protocol.MethodWorkspaceEnvironmentSet, protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(env.ws.ID), SetupScript: &script}, nil)
	}

	var launched protocol.RunResult
	call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Harness: "fake", Mode: string(domain.LaunchACP),
		Task: acpmock.PromptRun + "cd /workspace && echo resume-work > work.txt && echo notes.log > .gitignore && echo scratch > notes.log",
	}, &launched)
	id := launched.Run.ID
	waitTurns(ctx, t, env.srv, domain.RunID(id), 1)
	row, err := env.srv.Store().GetRun(ctx, domain.RunID(id))
	if err != nil || row.HarnessSessionID == "" {
		t.Fatalf("the session's recorded conversation: %+v, %v", row, err)
	}
	recorded, branch, fork := row.HarnessSessionID, row.Branch, row.BaseCommit
	closeRun(id)

	checkout := filepath.Join(env.data, "checkouts", id)
	kept, err := os.Stat(checkout)
	if err != nil {
		t.Fatalf("the ended session's checkout: %v", err)
	}
	ada, err := env.srv.Store().GetMemberByTailnetLogin(ctx, "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	lost := filepath.Join(env.data, "homes", string(ada.ID), ".acp-mock-lost")
	if err = os.WriteFile(lost, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	resume(id)
	waitRun(id, "sandbox for the reused checkout", sandbox(protocol.SandboxAwake))
	refused := waitRun(id, "restore of the recorded conversation", func(r protocol.Run) bool { return r.ConversationError != "" })
	if !strings.Contains(refused.ConversationError, "restore conversation "+recorded) {
		t.Errorf("conversation error %q, want the agent asked to restore %s", refused.ConversationError, recorded)
	}
	if now, statErr := os.Stat(checkout); statErr != nil || !os.SameFile(kept, now) {
		t.Errorf("the resume did not reuse the checkout still on disk: %v", statErr)
	}
	if _, err = os.Stat(filepath.Join(checkout, "notes.log")); err != nil {
		t.Errorf("the reused checkout lost the file git ignores: %v", err)
	}
	closeRun(id)
	if err = os.Remove(lost); err != nil {
		t.Fatal(err)
	}

	if err = env.srv.git.RemoveRunCheckout(ctx, domain.RunID(id)); err != nil {
		t.Fatalf("remove the ended session's checkout: %v", err)
	}
	person := t.TempDir()
	gitEnv := append(os.Environ(), "GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, person, gitEnv, "clone", "-q", "--branch", branch, fmt.Sprintf("ssh://aether@%s/%s.git", env.srv.SSHAddr(), env.ws.ID), ".")
	if work, readErr := os.ReadFile(filepath.Join(person, "work.txt")); readErr != nil || string(work) != "resume-work\n" {
		t.Fatalf("the published branch holds work.txt %q, %v; want the session's work", work, readErr)
	}
	writeFile(t, filepath.Join(person, "person.txt"), "resume-person\n")
	runGit(t, person, gitEnv, "add", "person.txt")
	runGit(t, person, gitEnv, "-c", "user.name=Person", "-c", "user.email=person@localhost", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "a person's commit on the session's branch")
	runGit(t, person, gitEnv, "push", "-q", "origin", branch)
	tip := strings.TrimSpace(runGit(t, person, gitEnv, "rev-parse", "HEAD"))

	setup("exit 3")
	resume(id)
	failed := waitRun(id, "failed start", func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone && r.Sandbox.Error != ""
	})
	if !strings.Contains(failed.Sandbox.Error, "setup script exited 3") || failed.Status != string(domain.RunNeedsAttention) ||
		failed.Sandbox.EndedBefore != string(domain.RunMerged) {
		t.Fatalf("after the failed start the session is %s with sandbox %+v; want it open with the script's error and its earlier end", failed.Status, failed.Sandbox)
	}
	if _, err = os.Stat(checkout); !os.IsNotExist(err) {
		t.Errorf("the failed start left the checkout it made: %v", err)
	}
	var held protocol.RunRoomPostResult
	call(protocol.MethodRunInject, protocol.RunInjectParams{RunID: id, Message: acpmock.PromptRun + "cat /workspace/person.txt", IdempotencyKey: "held"}, &held)
	if held.Outcome != acphost.OutcomeQueued || held.Message.Cause != protocol.RoomCauseSandbox {
		t.Fatalf("a message after the failed start is %q with cause %q, want it held for the sandbox", held.Outcome, held.Message.Cause)
	}

	setup("")
	resume(id)
	waitRun(id, "new sandbox", sandbox(protocol.SandboxAwake))
	for {
		page, histErr := env.srv.sched.ACPHistory(domain.RunID(id), 0, 0)
		if histErr != nil {
			t.Fatal(histErr)
		}
		said := assistantText(page.Items)
		if strings.Contains(said, "resume-person") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the held message never reached the new sandbox's agent; it said %q, the session is %+v", said, get(id))
		case <-time.After(200 * time.Millisecond):
		}
	}
	if got := get(id); got.ConversationError != "" {
		t.Errorf("the new sandbox's agent did not restore the conversation: %s", got.ConversationError)
	}
	if after, getErr := env.srv.Store().GetRun(ctx, domain.RunID(id)); getErr != nil || after.HarnessSessionID != recorded {
		t.Errorf("the recorded conversation is %q (%v), want %s", after.HarnessSessionID, getErr, recorded)
	}
	if head := strings.TrimSpace(runGit(t, checkout, nil, "-c", "safe.directory=*", "rev-parse", "HEAD")); head != tip {
		t.Errorf("the new checkout is at %s, want the branch's tip %s", head, tip)
	}
	if base := strings.TrimSpace(runGit(t, checkout, nil, "-c", "safe.directory=*", "config", "cloudfield.base")); base != fork {
		t.Errorf("the new checkout counts from %s, want the fork point %s", base, fork)
	}
	if _, err = os.Stat(filepath.Join(checkout, "notes.log")); !os.IsNotExist(err) {
		t.Errorf("the new checkout holds the file git ignored in the old one: %v", err)
	}
	closeRun(id)
}
