//go:build integration

package scheduler

import (
	"bufio"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// leftovers prints, on one line, how many "sleep 7171" processes, whether
// /tmp/turn-n exists, how many listeners on port 7172 (0x1C04), and how many
// descriptors open on turn-n-held the container shows.
const leftovers = `echo "$(ps -o args | grep -c '^sleep 7171') $([ -e /tmp/turn-n ] && echo file || echo no-file) $(cat /proc/net/tcp /proc/net/tcp6 | grep -c ':1C04 ') $(ls -l /proc/[0-9]*/fd 2>/dev/null | grep -c turn-n-held)"`

// TestIntegrationReadyContainerStartsClean runs a turn whose adapter leaves
// a detached process, a /tmp file, a listener and an open descriptor, makes
// the ready container while that turn runs, then starts the next adapter as
// a turn's end does: it runs in the ready container, sees none of them, and
// the container the turn ran in is gone.
func TestIntegrationReadyContainerStartsClean(t *testing.T) {
	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"aether.test": t.Name()}), runtime.WithNetworkMode("none"))
	if err != nil {
		t.Skipf("Docker is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = docker
		c.AssistantDir = assistantDir
		c.ServerBinary = buildStatic(t, "./cmd/aether-server", "aether-server")
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	ctx := t.Context()
	member := e.member.ID
	seedHome(t, AssistantHomeDir(assistantDir, member), map[string]string{".claude/.credentials.json": assistantSignIn})
	if err = e.sched.markAssistantSignIn(member, "claude"); err != nil {
		t.Fatal(err)
	}
	seedAssistantInstall(t, assistantDir, member, "claude", "#!/bin/sh\nexec cat\n")
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = e.sched.RemoveAssistant(cctx, member)
	})
	// start runs script as the adapter and returns what it printed up to
	// "end", and its container.
	start := func(script string) (string, runtime.ManagedExec) {
		t.Helper()
		exec, startErr := e.sched.StartAssistantExec(ctx, member, "claude", runtime.ExecSpec{
			Argv: []string{"/bin/sh", "-c", script + "; echo end; exec cat"}, CreationKey: "assistant-integration",
		}, func() { t.Error("the installed adapter was installed again") })
		if startErr != nil {
			t.Fatalf("StartAssistantExec: %v", startErr)
		}
		var out strings.Builder
		r := bufio.NewReader(exec.Attachment().Stdout())
		for !strings.HasSuffix(out.String(), "end\n") {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				t.Fatalf("the adapter said %q, then %v", out.String(), readErr)
			}
			out.WriteString(line)
		}
		return out.String(), exec
	}
	stop := func(exec runtime.ManagedExec) {
		t.Helper()
		stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, stopErr := exec.Stop(stopCtx, time.Second)
		_ = exec.Detach()
		if stopErr != nil {
			t.Fatalf("stop the adapter: %v", stopErr)
		}
	}

	_, turn := start(`setsid sh -c 'exec 9>>"$HOME/turn-n-held"; exec sleep 7171' </dev/null >/dev/null 2>&1 &
setsid nc -lk -p 7172 </dev/null >/dev/null 2>&1 &
echo turn-n > /tmp/turn-n
until [ "$(` + leftovers + `)" = "1 file 1 1" ]; do sleep 0.1; done`)
	old := shareRun{docker: docker, id: turn.Identity().ContainerID}
	old.want(t, leftovers, "1 file 1 1\n")
	if err = e.sched.PrepareAssistantContainer(ctx, member); err != nil {
		t.Fatal(err)
	}
	ready := shareRun{docker: docker, id: e.sched.readyAssistant(member).id}
	if ready.id == old.id {
		t.Fatal("the ready container is the turn's container")
	}
	old.want(t, leftovers, "1 file 1 1\n")
	ready.want(t, leftovers, "0 no-file 0 0\n")
	_, oldNS := old.sh(t, "readlink /proc/self/ns/pid")
	if _, readyNS := ready.sh(t, "readlink /proc/self/ns/pid"); oldNS == readyNS {
		t.Fatalf("the turn and the ready container share PID namespace %s", oldNS)
	}
	stop(turn)

	seen, next := start(leftovers)
	defer stop(next)
	if got := next.Identity().ContainerID; got != ready.id {
		t.Fatalf("the next adapter runs in %s, want the ready container %s", got, ready.id)
	}
	if seen != "0 no-file 0 0\nend\n" {
		t.Fatalf("the next adapter sees what the turn before left: %q", seen)
	}
	if _, err = docker.Inspect(ctx, old.id); err == nil {
		t.Fatal("the container the turn ran in still exists")
	}
}
