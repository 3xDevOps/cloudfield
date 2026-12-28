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

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// An ended Enhanced session on real Docker and real git resumes three
// times. A stash in its checkout, which no commit carries, keeps the
// checkout at its end and lists it as kept; the resume reuses it as it was,
// ignored file included, and the restore asks the agent for the recorded
// conversation. Once the stash is popped, the next end commits what it held
// and removes the checkout. After a person pushed to the branch, a start
// whose setup script fails leaves the session open with no sandbox and the
// script's error, a message sent then is held, and the next resume builds a
// new checkout at the branch's tip, over the same fork point, whose agent
// takes the held message. The name stays short: t.TempDir holds it, and the
// data directory under it holds unix sockets, whose paths are capped at 107
// bytes.
func TestIntegrationResumeInANewSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t)
	defer env.stop(t)
	setup := func(script string) {
		t.Helper()
		env.call(t, protocol.MethodWorkspaceEnvironmentSet, protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(env.ws.ID), SetupScript: &script}, nil)
	}

	var launched protocol.RunResult
	env.call(t, protocol.MethodRunLaunch, protocol.RunLaunchParams{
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
	checkout := filepath.Join(env.data, "checkouts", id)
	hostGit := func(args ...string) string {
		t.Helper()
		return runGit(t, checkout, nil, append([]string{"-c", "safe.directory=*", "-c", "user.name=Person", "-c", "user.email=person@localhost"}, args...)...)
	}
	writeFile(t, filepath.Join(checkout, "parked.txt"), "parked\n")
	hostGit("add", "parked.txt")
	hostGit("stash", "-q")
	ended := env.closeRun(ctx, t, id)
	if len(ended.PublishRefusals) != 1 || !ended.PublishRefusals[0].Kept || !strings.Contains(ended.PublishRefusals[0].Error, "a stash") {
		t.Fatalf("the ended session lists %+v, want its checkout kept for the stash", ended.PublishRefusals)
	}
	kept, err := os.Stat(checkout)
	if err != nil {
		t.Fatalf("the checkout kept for its stash: %v", err)
	}
	ada, err := env.srv.Store().GetMemberByTailnetLogin(ctx, "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	lost := filepath.Join(env.data, "homes", string(ada.ID), ".acp-mock-lost")
	if err = os.WriteFile(lost, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env.resume(t, id)
	env.waitRun(ctx, t, id, "sandbox for the reused checkout", sandboxIs(protocol.SandboxAwake))
	refused := env.waitRun(ctx, t, id, "restore of the recorded conversation", func(r protocol.Run) bool { return r.ConversationError != "" })
	if !strings.Contains(refused.ConversationError, "restore conversation "+recorded) {
		t.Errorf("conversation error %q, want the agent asked to restore %s", refused.ConversationError, recorded)
	}
	if now, statErr := os.Stat(checkout); statErr != nil || !os.SameFile(kept, now) {
		t.Errorf("the resume did not reuse the checkout still on disk: %v", statErr)
	}
	if _, err = os.Stat(filepath.Join(checkout, "notes.log")); err != nil {
		t.Errorf("the reused checkout lost the file git ignores: %v", err)
	}
	hostGit("stash", "pop", "-q")
	if ended = env.closeRun(ctx, t, id); len(ended.PublishRefusals) != 0 {
		t.Errorf("the ended session lists %+v once nothing but its branch holds its work, want nothing kept", ended.PublishRefusals)
	}
	if _, err = os.Stat(checkout); !os.IsNotExist(err) {
		t.Fatalf("the checkout after an end with all its work on the branch: %v, want it removed", err)
	}
	if err = os.Remove(lost); err != nil {
		t.Fatal(err)
	}

	person := t.TempDir()
	gitEnv := append(os.Environ(), "GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, person, gitEnv, "clone", "-q", "--branch", branch, fmt.Sprintf("ssh://cloudfield@%s/%s.git", env.srv.SSHAddr(), env.ws.ID), ".")
	for name, want := range map[string]string{"work.txt": "resume-work\n", "parked.txt": "parked\n"} {
		if work, readErr := os.ReadFile(filepath.Join(person, name)); readErr != nil || string(work) != want {
			t.Fatalf("the published branch holds %s %q, %v; want the session's work", name, work, readErr)
		}
	}
	writeFile(t, filepath.Join(person, "person.txt"), "resume-person\n")
	runGit(t, person, gitEnv, "add", "person.txt")
	runGit(t, person, gitEnv, "-c", "user.name=Person", "-c", "user.email=person@localhost", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "a person's commit on the session's branch")
	runGit(t, person, gitEnv, "push", "-q", "origin", branch)
	tip := strings.TrimSpace(runGit(t, person, gitEnv, "rev-parse", "HEAD"))

	setup("exit 3")
	env.resume(t, id)
	failed := env.waitRun(ctx, t, id, "failed start", func(r protocol.Run) bool {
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
	env.call(t, protocol.MethodRunInject, protocol.RunInjectParams{RunID: id, Message: acpmock.PromptRun + "cat /workspace/person.txt", IdempotencyKey: "held"}, &held)
	if held.Outcome != acphost.OutcomeQueued || held.Message.Cause != protocol.RoomCauseSandbox {
		t.Fatalf("a message after the failed start is %q with cause %q, want it held for the sandbox", held.Outcome, held.Message.Cause)
	}

	setup("")
	env.resume(t, id)
	env.waitRun(ctx, t, id, "new sandbox", sandboxIs(protocol.SandboxAwake))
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
			t.Fatalf("the held message never reached the new sandbox's agent; it said %q, the session is %+v", said, env.get(t, id))
		case <-time.After(200 * time.Millisecond):
		}
	}
	if got := env.get(t, id); got.ConversationError != "" {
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
	env.closeRun(ctx, t, id)
}

// TestIntegrationAnIndexLockKeepsTheCheckout ends a session on real Docker
// and real git whose checkout holds the index lock a git cut short leaves:
// the end's commit fails, so the checkout stays with the agent's file and
// is listed as kept with git's error. Once the lock is gone, Resume takes
// the checkout up and the next end commits the file to the session's
// branch and removes the checkout.
func TestIntegrationAnIndexLockKeepsTheCheckout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t)
	defer env.stop(t)
	var launched protocol.RunResult
	env.call(t, protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Harness: "fake", Mode: string(domain.LaunchACP),
		Task: acpmock.PromptRun + "echo locked-work > /workspace/work.txt",
	}, &launched)
	id, branch := launched.Run.ID, launched.Run.Branch
	waitTurns(ctx, t, env.srv, domain.RunID(id), 1)
	checkout := filepath.Join(env.data, "checkouts", id)
	gitDir := strings.TrimSpace(runGit(t, checkout, nil, "-c", "safe.directory=*", "rev-parse", "--absolute-git-dir"))
	lock := filepath.Join(gitDir, "index.lock")
	writeFile(t, lock, "")

	ended := env.closeRun(ctx, t, id)
	if len(ended.PublishRefusals) != 1 || !ended.PublishRefusals[0].Kept || !strings.Contains(ended.PublishRefusals[0].Error, "index.lock") {
		t.Fatalf("the ended session lists %+v, want its checkout kept with git's error about index.lock", ended.PublishRefusals)
	}
	if work, err := os.ReadFile(filepath.Join(checkout, "work.txt")); err != nil || string(work) != "locked-work\n" {
		t.Fatalf("the kept checkout holds work.txt %q, %v; want the agent's work", work, err)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	env.resume(t, id)
	env.waitRun(ctx, t, id, "sandbox for the kept checkout", sandboxIs(protocol.SandboxAwake))
	if ended = env.closeRun(ctx, t, id); len(ended.PublishRefusals) != 0 {
		t.Errorf("the ended session lists %+v once its commit went through, want nothing kept", ended.PublishRefusals)
	}
	if _, err := os.Stat(checkout); !os.IsNotExist(err) {
		t.Errorf("the checkout after an end whose work reached the branch: %v, want it removed", err)
	}
	repo := filepath.Join(env.data, "repos", string(env.ws.ID)+".git")
	if work := runGit(t, repo, nil, "-c", "safe.directory=*", "show", branch+":work.txt"); work != "locked-work\n" {
		t.Errorf("branch %s holds work.txt %q, want the agent's work", branch, work)
	}
}

func (e *enhancedServer) call(t *testing.T, method string, params, out any) {
	t.Helper()
	body, _ := json.Marshal(params)
	var raw json.RawMessage
	if status := postJSON(t, e.web+"/api/v1/"+method, string(body), &raw); status != http.StatusOK {
		t.Fatalf("%s: status %d, %s", method, status, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: decode %s: %v", method, raw, err)
		}
	}
}

func (e *enhancedServer) get(t *testing.T, id string) protocol.Run {
	t.Helper()
	var got protocol.RunResult
	e.call(t, protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &got)
	return got.Run
}

func (e *enhancedServer) waitRun(ctx context.Context, t *testing.T, id, what string, done func(protocol.Run) bool) protocol.Run {
	t.Helper()
	for {
		got := e.get(t, id)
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

func sandboxIs(state string) func(protocol.Run) bool {
	return func(r protocol.Run) bool { return r.Sandbox != nil && r.Sandbox.State == state }
}

func (e *enhancedServer) resume(t *testing.T, id string) {
	t.Helper()
	var resumed protocol.RunResult
	e.call(t, protocol.MethodRunResume, protocol.RunResumeParams{RunID: id}, &resumed)
	if resumed.Run.Status != string(domain.RunNeedsAttention) {
		t.Fatalf("run.resume answered %s, want the session open and needing attention", resumed.Run.Status)
	}
}

func (e *enhancedServer) closeRun(ctx context.Context, t *testing.T, id string) protocol.Run {
	t.Helper()
	e.call(t, protocol.MethodRunClose, protocol.RunCloseParams{RunID: id, Outcome: string(domain.RunMerged)}, nil)
	ended := e.waitRun(ctx, t, id, "end", func(r protocol.Run) bool {
		return r.Status == string(domain.RunMerged) && r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone
	})
	waitDestroyed(ctx, t, e.srv, domain.RunID(id))
	return ended
}
