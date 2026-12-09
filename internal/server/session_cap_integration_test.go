//go:build integration

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
func TestIntegrationLiveSessionLimitRefusesALaunch(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rt, _, verifyNoLeaks := pickRuntime(t)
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
	var launched protocol.RunResult
	if err = ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: wsID, Task: "first", Harness: "fake", Mode: string(domain.LaunchTUI),
	}, &launched); err != nil {
		t.Fatalf("launch under the limit: %v", err)
	}
	var pe *protocol.Error
	err = ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: wsID, Task: "second", Harness: "fake", Mode: string(domain.LaunchTUI),
	}, nil)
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
	if err = ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: launched.Run.ID, Outcome: string(domain.RunAbandoned)}, nil); err != nil {
		t.Fatalf("run.close: %v", err)
	}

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
