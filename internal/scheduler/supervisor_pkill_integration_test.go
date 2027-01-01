//go:build integration

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// pkillInvoices is pkill -f invoices by any shell but the one that runs it.
// Busybox's own pkill reads only the start of a long command line.
const pkillInvoices = `for p in /proc/[0-9]*; do
	[ "${p#/proc/}" = $$ ] || ! tr '\0' ' ' 2>/dev/null <"$p/cmdline" | grep -q invoices || kill "${p#/proc/}"
done`

// TestIntegrationAgentPkillLeavesItsSandbox has the agent of a real container
// run pkill -f with words of the supervisor's script, the setup gate's and its
// own command, none of which may end the session, and then ends it.
func TestIntegrationAgentPkillLeavesItsSandbox(t *testing.T) {
	docker := newSwitchDocker(t)
	agent := buildStatic(t, "./internal/acphost/acpmock/agent", "acp-mock")
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = docker
		cfg.WorktreeMount = "/workspace"
		cfg.ServerBinary = buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
		cfg.Harnesses = map[string]HarnessSpec{"fake": {
			TUIArgs: []string{"sh", "-c", pkillInvoices + "\nsleep 1; exit 3", "agent", "{task}"},
			ACPArgs: []string{"sh", "-c", `exec "$HOME/.local/bin/acp-mock"`},
		}}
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
	launch := func(t *testing.T, task string, mode domain.LaunchMode) (*domain.Run, runtime.ID) {
		t.Helper()
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", mode)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		cid := runtime.ID(sc.ContainerID)
		t.Cleanup(func() { _ = docker.Destroy(context.Background(), cid) })
		return run, cid
	}
	ends := func(t *testing.T, run *domain.Run, cid runtime.ID) {
		t.Helper()
		if err := e.sched.findSupervisor(t.Context(), cid); err != nil {
			t.Fatalf("a mode switch would not find the supervisor: %v", err)
		}
		if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Kill: %v", err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	}

	t.Run("enhanced", func(t *testing.T) {
		run, cid := launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		for i, word := range []string{"next", "sleep", "dev", "eval", "exec"} {
			if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRun + "pkill -f " + word}, false, nil); err != nil {
				t.Fatalf("the prompt for pkill -f %s: %v", word, err)
			}
			waitItems(t, e.sched, run.ID, "the turn that ran pkill -f "+word, turnEnded("end_turn", 2+i))
			// Its answer comes after the signal reached the sandbox.
			if code, _, _, err := docker.Exec(t.Context(), cid, []string{"sleep", "0.5"}, ""); err != nil || code != 0 {
				t.Fatalf("pkill -f %s ended the sandbox: exit %d, %v", word, code, err)
			}
		}
		ends(t, run, cid)
	})

	// The supervisor outlives the agent, whose command line has the task.
	t.Run("standard", func(t *testing.T) {
		run, cid := launch(t, "tidy the 'invoices'\npage", domain.LaunchTUI)
		waitFor(t, "the supervisor to outlive its agent", func() bool {
			state, err := e.sched.supervisorState(t.Context(), cid)
			if err != nil {
				t.Fatalf("the agent's pkill ended the sandbox: %v", err)
			}
			return strings.TrimSpace(state) == "exited 3"
		})
		ends(t, run, cid)
	})
}
