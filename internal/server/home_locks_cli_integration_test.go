//go:build integration

package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const homeLockAgentScript = `touch "$HOME/lockme" "$HOME/free"
flock -x "$HOME/lockme" sleep 600 &
sleep 600
`

// TestIntegrationHomeLocksCLI runs cloudfield home locks against a real
// server whose session container holds a flock on a file in the member's
// home: the CLI names the session, says when a file has no lock, and shows
// the server's refusal of a path outside the home as it is.
func TestIntegrationHomeLocksCLI(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	rt, image, verifyNoLeaks := pickRuntime(t)
	if _, fallback := rt.(*e2eRuntime); fallback {
		t.Skip("naming a lock's holder needs a real container's cgroup; Docker daemon unreachable")
	}
	srv, err := New(ctx, Config{
		DataDir: filepath.Join(t.TempDir(), "data"), Addr: "127.0.0.1:0", Runtime: rt,
		StandardImage: image, RunContainerTTL: -time.Second,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	keyPath, signer := writeClientKey(t)
	member := &domain.Member{
		DisplayName: "Lock Tester",
		PublicKey:   string(ssh.MarshalAuthorizedKey(signer.PublicKey())),
		Color:       "#4363d8",
		Role:        domain.RoleAdmin,
	}
	if err = srv.Store().CreateMember(ctx, member); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	ws := &domain.Workspace{Name: "locks", BaseBranch: domain.DefaultBaseBranch, OwnerID: member.ID}
	if err = srv.Store().CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)

	seedDir := t.TempDir()
	repoURL := fmt.Sprintf("ssh://aether@%s/%s.git", addr, ws.ID)
	gitEnv := append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -i "+keyPath+
			" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, seedDir, gitEnv, "init", "-q", "-b", "main")
	runGit(t, seedDir, gitEnv, "config", "user.name", "E2E")
	runGit(t, seedDir, gitEnv, "config", "user.email", "e2e@localhost")
	runGit(t, seedDir, gitEnv, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(seedDir, "agent.sh"), homeLockAgentScript)
	runGit(t, seedDir, gitEnv, "add", "-A")
	runGit(t, seedDir, gitEnv, "commit", "-q", "-m", "seed")
	runGit(t, seedDir, gitEnv, "push", "-q", repoURL, "main")

	t.Setenv("AETHER_FAKE_AGENT", "sh /workspace/agent.sh")
	ctrl := openControl(t, dialSSH(t, addr, signer))
	var launched protocol.RunResult
	if err = ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(ws.ID), Task: "hold a lock", Harness: "fake",
		Mode: string(domain.LaunchTUI),
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	runID := launched.Run.ID

	user := newCLIUser(t, buildCLIBinary(t), addr, keyPath)
	row := regexp.MustCompile(`(?m)^flock +write +whole file +your session.* +` + regexp.QuoteMeta(runID) + ` +running$`)
	var out, errOut string
	var code int
	for deadline := time.Now().Add(time.Minute); ; {
		out, errOut, code = user.cli("home", "locks", "lockme")
		if code == 0 && row.MatchString(out) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cloudfield home locks lockme never named %s: exit %d, stdout %q, stderr %q", runID, code, out, errOut)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.HasPrefix(out, "KIND   MODE   RANGE       HOLDER") || strings.Count(out, "\n") != 2 {
		t.Errorf("cloudfield home locks lockme printed %q, want the header and one lock", out)
	}

	if out, errOut, code = user.cli("home", "locks", "free"); code != 0 || out != "no lock on free\n" {
		t.Errorf("cloudfield home locks free = exit %d, stdout %q, stderr %q; want no lock on free", code, out, errOut)
	}
	if out, errOut, code = user.cli("home", "locks", "../x"); code != 1 || out != "" ||
		!strings.Contains(errOut, user.name()+`: rpc error -32001: "../x" is not a path inside the home`) {
		t.Errorf("cloudfield home locks ../x = exit %d, stdout %q, stderr %q; want the server's refusal", code, out, errOut)
	}

	if err = ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: runID, Outcome: string(domain.RunAbandoned)}, nil); err != nil {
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
