//go:build integration

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serverupdate"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestIntegrationServerUpdateAppliesUnderTheAvailableRule runs an update the
// server scheduled itself against a real session with a terminal attached.
// Under "idle" it waits and says what for; once a super admin sets
// "available" it applies while the session works and the terminal stays
// attached, and every phase names that rule.
func TestIntegrationServerUpdateAppliesUnderTheAvailableRule(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	setServerVersion(t, "v0.1.0")

	rt, _, verifyNoLeaks := pickRuntime(t)
	binDir := t.TempDir()
	serverBin := filepath.Join(binDir, "cloudfield-server")
	for _, path := range []string{serverBin, filepath.Join(binDir, "cloudfield")} {
		if err := os.WriteFile(path, []byte("the installed binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	release := stubRelease(t, "v9.9.9")
	execed := make(chan []string, 1)
	// The exec stub holds the poll loop as syscall.Exec does, by not
	// returning, until the assertions have run.
	hold := make(chan struct{})
	var releaseOnce sync.Once
	releaseExec := func() { releaseOnce.Do(func() { close(hold) }) }
	t.Cleanup(releaseExec)
	srv, err := New(ctx, Config{
		DataDir:      filepath.Join(shortTempDir(t), "data"),
		Addr:         "127.0.0.1:0",
		Runtime:      rt,
		PollInterval: 200 * time.Millisecond,
		SelfUpdate: serverupdate.Config{
			Checker:    selfupdate.NewChecker(release.URL, time.Hour),
			Executable: serverBin,
			Host: serverupdate.Host{
				Exec: func(_ string, argv, _ []string) error {
					execed <- argv
					<-hold
					return errors.New("the test process is never replaced")
				},
				Restart:      func() error { return errors.New("refused: this is a test") },
				UnderSystemd: func() bool { return false },
			},
		},
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	keyPath, signer := writeClientKey(t)
	member := &domain.Member{
		DisplayName: "Update Admin", Color: "#e6194b", Role: domain.RoleSuperAdmin,
	}
	ws := &domain.Workspace{Name: "update", BaseBranch: domain.DefaultBaseBranch}
	if err = storetest.GitHubMember(ctx, srv.db, member, signer.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err = srv.Store().CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	sub, err := srv.Bus().Subscribe(ctx, events.SubscribeOptions{Buffer: 4096})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	var seen []events.Event

	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)

	seedDir := t.TempDir()
	gitEnv := append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -i "+keyPath+
			" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, seedDir, gitEnv, "init", "-q", "-b", "main")
	runGit(t, seedDir, gitEnv, "config", "user.name", "E2E")
	runGit(t, seedDir, gitEnv, "config", "user.email", "e2e@localhost")
	runGit(t, seedDir, gitEnv, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(seedDir, "agent.sh"), agentScript)
	runGit(t, seedDir, gitEnv, "add", "-A")
	runGit(t, seedDir, gitEnv, "commit", "-q", "-m", "seed")
	runGit(t, seedDir, gitEnv, "push", "-q", fmt.Sprintf("ssh://cloudfield@%s/%s.git", addr, ws.ID), "main")

	t.Setenv("CLOUDFIELD_FAKE_AGENT", "sh /workspace/agent.sh")
	client := dialSSH(t, addr, signer)
	ctrl := openControl(t, client)
	var launched protocol.RunResult
	if err = ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(ws.ID), Task: "work through the update", Harness: "fake", Mode: string(domain.LaunchTUI),
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	att := openAttach(t, client, launched.Run.ID)
	att.waitOutput(t, "agent-ready")

	var set protocol.ServerAutoUpdateSetResult
	if err = ctrl.Call(protocol.MethodServerAutoUpdateSet, protocol.ServerAutoUpdateSetParams{AutoUpdate: protocol.AutoUpdateIdle}, &set); err != nil {
		t.Fatalf("server.auto_update_set idle: %v", err)
	}
	if set.Previous != protocol.AutoUpdateOff {
		t.Fatalf("previous setting = %q, want off by default", set.Previous)
	}
	if err = srv.Store().SetPendingServerUpdate(ctx, &store.PendingServerUpdate{
		Version: "v9.9.9", RequestedBy: serverupdate.ServerActor, RequestedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if body, rerr := os.ReadFile(serverBin); rerr != nil || string(body) != "the installed binary" {
		t.Fatalf("cloudfield-server = %q (%v) under the idle rule with a session working, want it untouched", body, rerr)
	}
	var status protocol.ServerUpdateStatusResult
	if err = ctrl.Call(protocol.MethodServerUpdateStatus, struct{}{}, &status); err != nil {
		t.Fatal(err)
	}
	if status.AutoUpdate != protocol.AutoUpdateIdle || status.Pending == nil || status.Pending.Rule != protocol.AutoUpdateIdle ||
		status.Waiting == nil || status.Waiting.Runs != 1 {
		t.Fatalf("status = %+v (pending %+v, waiting %+v), want the server's update waiting under the idle rule for 1 session", status, status.Pending, status.Waiting)
	}

	if err = ctrl.Call(protocol.MethodServerAutoUpdateSet, protocol.ServerAutoUpdateSetParams{AutoUpdate: protocol.AutoUpdateAvailable}, &set); err != nil {
		t.Fatalf("server.auto_update_set available: %v", err)
	}
	for _, want := range []events.ServerUpdatePhase{events.ServerUpdateApplying, events.ServerUpdateRestarting} {
		ev := waitEvent(t, sub, &seen, "server.update "+string(want), func(e events.Event) bool {
			p, ok := e.Payload.(events.ServerUpdatePayload)
			return ok && p.Phase == want
		})
		if p := ev.Payload.(events.ServerUpdatePayload); p.Rule != protocol.AutoUpdateAvailable || p.ActorID != serverupdate.ServerActor {
			t.Fatalf("%s = %+v, want the server's update under the available rule", want, p)
		}
	}
	select {
	case <-execed:
	case <-time.After(30 * time.Second):
		t.Fatal("the update never re-executed the new binary")
	}
	if body, rerr := os.ReadFile(serverBin); rerr != nil || string(body) != updatedServerBinary {
		t.Fatalf("cloudfield-server = %q (%v), want the release build", body, rerr)
	}
	// The session was working and its terminal attached when the update
	// applied.
	var got protocol.RunResult
	if err = ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: launched.Run.ID}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Run.Status != string(domain.RunRunning) {
		t.Fatalf("session status = %q, want running", got.Run.Status)
	}
	att.mu.Lock()
	ended := att.eof
	att.mu.Unlock()
	if ended {
		t.Fatal("the attached terminal ended before the server restarted")
	}

	releaseExec()
	att.close()
	if err = ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: launched.Run.ID, Outcome: string(domain.RunAbandoned)}, nil); err != nil {
		t.Fatalf("run.close: %v", err)
	}
	stopServer()
	if err = <-runDone; err != nil {
		t.Fatalf("server.Run: %v", err)
	}
	if err = srv.Close(); err != nil {
		t.Fatalf("server.Close: %v", err)
	}
	verifyNoLeaks(t)
}
