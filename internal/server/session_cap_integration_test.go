//go:build integration

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/sshd"
)

// The liaison's "saturated the server" (R1 half): one member's sessions
// launched until the host had no room left. Through the whole server, over
// SSH, the super admin sets max_live_sessions_per_member to 1 with
// server.live_session_limit and launches one session of the fake harness,
// whose agent waits on its terminal; the next run.launch must be refused
// with CodeInvalidState and a message carrying the live count, and launch
// nothing. The store, scheduler and sshd tests of the limit call the
// scheduler directly or launch onto a fake runs service; here the count is
// of a session the real scheduler started.
//
// The limit counts sandboxes, not open sessions: the first session, closed
// and resumed while the workspace's setup script fails, stays open with no
// sandbox, and a second one launches beside it. The first one's next start
// is refused for the slot the second holds; once that one closes, the first
// starts in a new sandbox, whose terminal, with no conversation recorded,
// is a shell under the line about the new sandbox.
func TestIntegrationLiveSessionLimitRefusesALaunch(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	rt, verifyNoLeaks, ok := dockerRuntime(t)
	if !ok {
		t.Skip("a setup script runs only in a real container; Docker daemon unreachable")
	}
	t.Setenv("AETHER_FAKE_AGENT", "sh /workspace/agent.sh {task}")
	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	srv, err := New(ctx, Config{
		DataDir: filepath.Join(t.TempDir(), "data"), Addr: "127.0.0.1:0", Runtime: rt,
		RunContainerTTL: -time.Second, WhoIs: whois,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	addTailnetMember(ctx, t, srv, "Ada", "ada@example.com", domain.RoleSuperAdmin)
	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)

	client, err := dialNoAuth(addr, "ada", nil)
	if err != nil {
		t.Fatalf("ada tailnet dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctrl := openControl(t, client)
	ada := memberInfo(t, ctrl)
	var added protocol.WorkspaceAddResult
	if err = ctrl.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "cap", Environment: protocol.WorkspaceEnvironment{}}, &added); err != nil {
		t.Fatalf("workspace.add: %v", err)
	}
	wsID := added.Workspace.ID
	seedDir := t.TempDir()
	gitEnv := append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, seedDir, gitEnv, "init", "-q", "-b", "main")
	runGit(t, seedDir, gitEnv, "config", "user.name", "Ada")
	runGit(t, seedDir, gitEnv, "config", "user.email", "ada@localhost")
	runGit(t, seedDir, gitEnv, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(seedDir, "agent.sh"), "read line\n")
	runGit(t, seedDir, gitEnv, "add", "-A")
	runGit(t, seedDir, gitEnv, "commit", "-q", "-m", "seed")
	runGit(t, seedDir, gitEnv, "push", "-q", fmt.Sprintf("ssh://aether@%s/%s.git", addr, wsID), "main")

	one := 1
	if err = ctrl.Call(protocol.MethodServerLiveSessionLimit, protocol.ServerLiveSessionLimitParams{MaxLiveSessionsPerMember: &one}, nil); err != nil {
		t.Fatalf("server.live_session_limit: %v", err)
	}
	launch := func(task string) (protocol.RunResult, error) {
		var launched protocol.RunResult
		callErr := ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: wsID, Task: task, Harness: "fake", Mode: string(domain.LaunchTUI),
		}, &launched)
		return launched, callErr
	}
	launched, err := launch("first")
	if err != nil {
		t.Fatalf("launch under the limit: %v", err)
	}
	var pe *protocol.Error
	_, err = launch("second")
	want := ada.DisplayName + " has 1 live session, the limit; close one or ask a super admin"
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState || pe.Message != want {
		t.Fatalf("launch at the limit = %v; want CodeInvalidState %q", err, want)
	}
	var board protocol.RunListResult
	if err = ctrl.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: wsID}, &board); err != nil {
		t.Fatalf("run.list: %v", err)
	}
	if len(board.Runs) != 1 || board.Runs[0].ID != launched.Run.ID {
		t.Fatalf("runs after the refusal = %+v; want only %s", board.Runs, launched.Run.ID)
	}

	closeRun := func(id string) {
		t.Helper()
		if callErr := ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: id, Outcome: string(domain.RunAbandoned)}, nil); callErr != nil {
			t.Fatalf("run.close %s: %v", id, callErr)
		}
		waitDestroyed(ctx, t, srv, domain.RunID(id))
	}
	setup := func(script string) {
		t.Helper()
		if callErr := ctrl.Call(protocol.MethodWorkspaceEnvironmentSet, protocol.WorkspaceEnvironmentSetParams{WorkspaceID: wsID, SetupScript: &script}, nil); callErr != nil {
			t.Fatalf("workspace.environment.set: %v", callErr)
		}
	}
	resume := func(id string) {
		t.Helper()
		if callErr := ctrl.Call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: id}, nil); callErr != nil {
			t.Fatalf("run.resume %s: %v", id, callErr)
		}
	}
	waitRun := func(id, what string, done func(protocol.Run) bool) protocol.Run {
		t.Helper()
		for {
			var got protocol.RunResult
			if callErr := ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &got); callErr != nil {
				t.Fatalf("run.get %s: %v", id, callErr)
			}
			if done(got.Run) {
				return got.Run
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no %s: the session is %s with sandbox %+v and conversation error %q", what, got.Run.Status, got.Run.Sandbox, got.Run.ConversationError)
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	first := launched.Run.ID
	closeRun(first)
	setup("exit 3")
	resume(first)
	failed := waitRun(first, "failed start", func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone && r.Sandbox.Error != ""
	})
	if !strings.Contains(failed.Sandbox.Error, "setup script exited 3") || domain.RunStatus(failed.Status).Terminal() {
		t.Fatalf("after the failed start the session is %s with sandbox %+v; want it open with the script's error", failed.Status, failed.Sandbox)
	}
	setup("")
	second, err := launch("second")
	if err != nil {
		t.Fatalf("launch beside an open session with no sandbox: %v", err)
	}
	resume(first)
	waitRun(first, "start refused at the limit", func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone && strings.Contains(r.Sandbox.Error, want)
	})
	closeRun(second.Run.ID)
	resume(first)
	waitRun(first, "new sandbox", func(r protocol.Run) bool { return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxAwake })
	waitRun(first, "shell for a session with no conversation recorded", func(r protocol.Run) bool {
		return strings.Contains(r.ConversationError, "no conversation was recorded")
	})
	for {
		var page protocol.WorkspaceTimelineResult
		if err = ctrl.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
			WorkspaceID: wsID, RunID: first, Types: []string{string(events.TypeTimeline)}, Newest: true,
		}, &page); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		noted := false
		for _, ev := range page.Events {
			var p events.TimelinePayload
			noted = noted || json.Unmarshal(ev.Payload, &p) == nil && p.Kind == events.TimelineNote && strings.Contains(p.Message, "This session now runs in a new sandbox.")
		}
		if noted {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the timeline of %s has no line about its new sandbox: %+v", first, page.Events)
		case <-time.After(200 * time.Millisecond):
		}
	}
	closeRun(first)

	stopServer()
	select {
	case err = <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	verifyNoLeaks(t)
}
