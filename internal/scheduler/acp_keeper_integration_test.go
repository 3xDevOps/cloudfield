//go:build integration

package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestIntegrationEnhancedRunSurvivesServerRestarts restarts the server twice
// mid-turn in a real container: the agent, the command it left running and
// the streaming turn outlive both, and nothing is sent to the agent again.
func TestIntegrationEnhancedRunSurvivesServerRestarts(t *testing.T) {
	docker, err := runtime.NewDocker(
		runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}),
		runtime.WithNetworkMode("none"),
	)
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	server := buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
	agent := buildStatic(t, "./internal/acphost/acpmock/agent", "acp-mock")
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = docker
		cfg.WorktreeMount = "/workspace"
		cfg.ServerBinary = server
		cfg.Harnesses = map[string]HarnessSpec{
			"fake": {ACPArgs: []string{"sh", "-c", `exec "$HOME/.local/bin/acp-mock"`}},
		}
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, ".local/bin/acp-mock"), bin, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	container := sc.ContainerID
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_ = docker.Destroy(cctx, runtime.ID(container))
	})
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if _, err = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptSpawn}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the spawned command", turnEnded("end_turn", 2))
	if _, err = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptThink}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "streaming", func(items []acphost.Item) bool { return thoughts(items) > 0 })
	ps := func() string {
		t.Helper()
		out, cmdErr := exec.CommandContext(ctx, "docker", "exec", container, "ps", "-o", "pid,args").CombinedOutput()
		if cmdErr != nil {
			t.Fatalf("docker exec ps: %v\n%s", cmdErr, out)
		}
		return string(out)
	}
	pid := func(listing, command string) string {
		t.Helper()
		m := regexp.MustCompile(`(?m)^\s*(\d+)\s+` + regexp.QuoteMeta(command)).FindStringSubmatch(listing)
		if m == nil {
			t.Fatalf("no %q process:\n%s", command, listing)
		}
		return m[1]
	}
	listing := ps()
	adapter, sleeper := pid(listing, "/root/.local/bin/acp-mock"), pid(listing, "sleep 600")
	if !strings.Contains(listing, "acp-keeper serve") {
		t.Fatalf("the adapter runs without a keeper:\n%s", listing)
	}
	// The keeper is root; the adapter is the container's user, as a plain
	// exec is, and that user cannot reach the keeper's socket.
	asAgent := func(args ...string) (string, error) {
		out, cmdErr := exec.CommandContext(ctx, "docker", append([]string{"exec", container}, args...)...).CombinedOutput()
		return string(out), cmdErr
	}
	ids := func(status string) string {
		var keep []string
		for line := range strings.Lines(status) {
			if strings.HasPrefix(line, "Uid:") || strings.HasPrefix(line, "Gid:") || strings.HasPrefix(line, "Groups:") {
				keep = append(keep, strings.Join(strings.Fields(line), " "))
			}
		}
		return strings.Join(keep, "; ")
	}
	plain, err := asAgent("cat", "/proc/self/status")
	if err != nil {
		t.Fatalf("plain exec: %v\n%s", err, plain)
	}
	kept, err := asAgent("cat", "/proc/"+adapter+"/status")
	if err != nil {
		t.Fatalf("adapter status: %v\n%s", err, kept)
	}
	if ids(kept) != ids(plain) {
		t.Fatalf("the adapter runs as %q, a plain exec as %q", ids(kept), ids(plain))
	}
	if mode, asAgentErr := asAgent("stat", "-c", "%u %a", acpkeeper.SocketRoot); asAgentErr != nil || strings.TrimSpace(mode) != "0 700" {
		t.Fatalf("%s is %q, %v; want root's alone", acpkeeper.SocketRoot, mode, asAgentErr)
	}
	if !strings.Contains(ids(plain), "Uid: 0 ") {
		if out, asAgentErr := asAgent("ls", acpkeeper.SocketRoot); asAgentErr == nil {
			t.Fatalf("the agent's user can list %s:\n%s", acpkeeper.SocketRoot, out)
		}
	}

	s := e.sched
	for restart := range 2 {
		before := thoughts(waitItems(t, s, run.ID, "streaming", func(items []acphost.Item) bool { return thoughts(items) > 0 }))
		if closeErr := s.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		listing = ps()
		if pid(listing, "/root/.local/bin/acp-mock") != adapter || pid(listing, "sleep 600") != sleeper {
			t.Fatalf("restart %d: the agent or its command did not outlive the server:\n%s", restart, listing)
		}
		cfg := e.cfg
		cfg.PTY = newFakePTY()
		cfg.PTY.(*fakePTY).logDir = e.pty.logDir
		if s, err = New(cfg); err != nil {
			t.Fatal(err)
		}
		next := s
		startCtx, stop := context.WithCancel(ctx)
		started := make(chan error, 1)
		go func() { started <- next.Start(startCtx) }()
		t.Cleanup(func() {
			stop()
			<-started
			_ = next.Close()
		})
		select {
		case <-s.RecoveryReady():
		case <-ctx.Done():
			t.Fatal("recovery did not finish")
		}
		items := waitItems(t, s, run.ID, "streaming after the restart", func(items []acphost.Item) bool { return thoughts(items) > before+3 })
		if interrupted(items) {
			t.Fatalf("restart %d interrupted the turn: %+v", restart, items)
		}
		listing = ps()
		if pid(listing, "/root/.local/bin/acp-mock") != adapter || pid(listing, "sleep 600") != sleeper {
			t.Fatalf("restart %d: the server replaced the agent or its command:\n%s", restart, listing)
		}
	}
	if err = s.ACPCancel(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s, run.ID, "the cancelled turn", turnEnded("cancelled", 1))
	if _, err = s.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "after the restarts"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s, run.ID, "a turn in the adopted session", turnEnded("end_turn", 3))
	if err = s.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	// The close's end removes the container, its agent and keeper with it.
	waitEnded(t, s, run.ID)
	if _, err = docker.Inspect(ctx, runtime.ID(container)); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("after the close's end the container is still there: %v", err)
	}
}

func TestIntegrationKeeperRunsTheCommandItsContainerHas(t *testing.T) {
	docker, err := runtime.NewDocker(
		runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}),
		runtime.WithNetworkMode("none"),
	)
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	server := buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
	agent := buildStatic(t, "./internal/acphost/acpmock/agent", "acp-mock")
	bin, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = docker
		cfg.WorktreeMount = "/workspace"
		cfg.ServerBinary = server
		cfg.Harnesses = map[string]HarnessSpec{
			"fake": {ACPArgs: []string{"sh", "-c", `exec "$HOME/.local/bin/acp-mock"`}},
		}
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, ".local/bin/acp-mock"), bin, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP)
	if err != nil {
		cancel()
		t.Fatalf("Launch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_ = docker.Destroy(cctx, runtime.ID(sc.ContainerID))
	})
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	out, err := exec.CommandContext(ctx, "docker", "exec", sc.ContainerID, "ps", "-o", "args").CombinedOutput()
	cancel()
	if err != nil {
		t.Fatalf("docker exec ps: %v\n%s", err, out)
	}
	t.Logf("ps -o args:\n%s", out)
	for _, verb := range []string{"serve", "attach"} {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(coordtransport.CLIPath+" "+acpkeeper.Command+" "+verb+" ")).Match(out) {
			t.Errorf("no keeper %s run as %s:\n%s", verb, coordtransport.CLIPath, out)
		}
	}
}
