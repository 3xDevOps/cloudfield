//go:build integration

package scheduler

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func newSwitchDocker(t *testing.T) *runtime.Docker {
	t.Helper()
	docker, err := runtime.NewDocker(
		runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}),
		runtime.WithNetworkMode("none"),
	)
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	return docker
}

// processes lists the command lines running in container cid.
func processes(t *testing.T, docker *runtime.Docker, cid runtime.ID) string {
	t.Helper()
	_, out, _, err := docker.Exec(t.Context(), cid, []string{"/bin/sh", "-c", `for f in /proc/[0-9]*/cmdline; do tr '\0' ' ' < "$f"; echo; done`}, "")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func running(ps, cmd string) bool {
	return slices.ContainsFunc(strings.Split(ps, "\n"), func(line string) bool { return strings.TrimSpace(line) == cmd })
}

// TestIntegrationSupervisorSwapsInContainer runs the supervisor as PID 1 of
// a real container, under busybox's sh and, with CLOUDFIELD_ACP_IMAGE set,
// under the standard image's, and swaps its child through the swap exec.
func TestIntegrationSupervisorSwapsInContainer(t *testing.T) {
	server := buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
	images := []string{"busybox:1.36"}
	if image := os.Getenv("CLOUDFIELD_ACP_IMAGE"); image != "" {
		images = append(images, image)
	}
	for _, image := range images {
		t.Run(image, func(t *testing.T) {
			docker := newSwitchDocker(t)
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
			defer cancel()
			cid, err := docker.Create(ctx, runtime.Spec{
				Name: "switch-" + strings.ToLower(rand.Text()[:8]), Image: image, TTY: true,
				Command: wrapTUICommand([]string{"sleep", "3601"}),
				Mounts: []runtime.Mount{
					{HostPath: dir, ContainerPath: coordtransport.MountDir, ReadOnly: true},
					{HostPath: server, ContainerPath: coordtransport.BinaryPath, ReadOnly: true},
				},
				CreationKey: rand.Text(),
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			t.Cleanup(func() { _ = docker.Destroy(context.Background(), cid) })
			if err = docker.Start(ctx, cid); err != nil {
				t.Fatalf("Start: %v", err)
			}
			s := &Scheduler{cfg: Config{Runtime: docker}}
			swap := func(nonce, body string, settle time.Duration) error {
				t.Helper()
				if writeErr := os.WriteFile(filepath.Join(dir, coordtransport.NextCommandName), []byte("# "+nonce+"\n"+body), 0o644); writeErr != nil {
					t.Fatal(writeErr)
				}
				return s.swapChild(ctx, cid, nonce, settle)
			}

			state := func() string {
				t.Helper()
				got, supervisorStateErr := s.supervisorState(ctx, cid)
				if supervisorStateErr != nil {
					t.Fatal(supervisorStateErr)
				}
				return strings.TrimSpace(got)
			}
			job := func() string {
				t.Helper()
				got, terminalJobErr := s.terminalJob(ctx, cid)
				if terminalJobErr != nil {
					t.Fatal(terminalJobErr)
				}
				return got
			}
			if got := state(); got != "" || !agentRuns(got) {
				t.Fatalf("state while the launch command runs = %q, want none", got)
			}
			if swapErr := swap("n1", "exec sleep 3602\n", time.Second); swapErr != nil {
				t.Fatalf("swap to a resumed command: %v", swapErr)
			}
			if got := state(); got != "n1 started" || !agentRuns(got) {
				t.Fatalf("state after a swap to a command = %q", got)
			}
			if ps := processes(t, docker, cid); !running(ps, "sleep 3602") || running(ps, "sleep 3601") {
				t.Fatalf("processes after the first swap:\n%s", ps)
			}

			// The container's /dev/shm, filled, stands in for a full /tmp.
			fill := "ln -sf /dev/shm/state " + supervisorStateFile + "; cat /dev/zero > /dev/shm/fill"
			if _, _, _, execErr := docker.Exec(ctx, cid, []string{"/bin/sh", "-c", fill}, ""); execErr != nil {
				t.Fatal(execErr)
			}
			if swapErr := swap("n2", "exec sleep 3603\n", time.Second); swapErr == nil || !strings.Contains(swapErr.Error(), supervisorStateFile) || !strings.Contains(swapErr.Error(), "No space left on device") {
				t.Errorf("swap with no room for the supervisor's state file: %v", swapErr)
			}
			if ps := processes(t, docker, cid); !running(ps, "sleep 3602") || running(ps, "sleep 3603") {
				t.Fatalf("processes after a swap the supervisor could not record:\n%s", ps)
			}
			if _, _, _, execErr := docker.Exec(ctx, cid, []string{"rm", "/dev/shm/fill"}, ""); execErr != nil {
				t.Fatal(execErr)
			}
			if swapErr := swap("n3", "exec sleep 3603\n", time.Second); swapErr != nil {
				t.Fatalf("swap once the state file has room again: %v", swapErr)
			}

			if swapErr := swap("n4", "exit 5\n", time.Second); swapErr == nil || !strings.Contains(swapErr.Error(), "exited with code 5") {
				t.Fatalf("swap to a command that exits: %v", swapErr)
			}
			if code, exited := agentExit(state()); state() != "n4 exited 5" || agentRuns(state()) || !exited || code != 5 {
				t.Fatalf("state after the command exited = %q, want its exit and a shell", state())
			}
			if got := job(); got != "" {
				t.Fatalf("program in the terminal beside the login shell an exit left = %q, want none", got)
			}
			// The login shell starts once the terminal's input has been
			// drained, and reads only what is typed after that.
			loginShell := func() bool {
				ps := processes(t, docker, cid)
				return running(ps, "/bin/sh -l") || running(ps, "/bin/bash -l")
			}
			waitFor(t, "the login shell after the command's exit", loginShell)
			// A program a person runs in the login shell holds the
			// terminal's foreground, and the check names it. The path
			// makes busybox's sh start a process for it.
			att, err := docker.Attach(ctx, cid)
			if err != nil {
				t.Fatal(err)
			}
			defer att.Close() //nolint:errcheck // test attachment
			if _, err := att.Stdin().Write([]byte("/bin/sleep 3605\n")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the program in the terminal to be named", func() bool { return job() == "sleep" })
			// Ctrl-C stops it, as in any terminal.
			if _, err := att.Stdin().Write([]byte("\x03")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the shell back at its prompt", func() bool { return job() == "" })
			// Resume starts the agent over that shell, and the agent
			// must read what is typed next. bash, as it ends, gives the
			// terminal back to the supervisor's process group; busybox's
			// sh does not.
			if err := swap("n4b", "IFS= read -r line; printf '%s' \"$line\" > /tmp/typed; exec sleep 3604\n", time.Second); err != nil {
				t.Fatalf("swap to a command over the login shell: %v", err)
			}
			if _, err := att.Stdin().Write([]byte("typed-to-the-agent\n")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the command started over the shell to read the terminal", func() bool {
				_, typed, _, err := docker.Exec(ctx, cid, []string{"cat", "/tmp/typed"}, "")
				return err == nil && typed == "typed-to-the-agent"
			})
			if err := swap("n5", "", 0); err != nil {
				t.Fatalf("swap to a login shell: %v", err)
			}
			if got := state(); got != "n5 shell" || agentRuns(got) {
				t.Fatalf("state after a swap to a login shell = %q", got)
			}
			waitFor(t, "the login shell after the swap", loginShell)
			if ps := processes(t, docker, cid); running(ps, "sleep 3603") || running(ps, "sleep 3604") {
				t.Fatalf("processes after the swap to a shell:\n%s", ps)
			}
		})
	}
}

// TestIntegrationModeSwitchDocker switches a run in a real container both
// ways: the acpmock agent stands in for omp's ACP server and a script for
// its terminal, both installed in the member's home as omp.
func TestIntegrationModeSwitchDocker(t *testing.T) {
	docker := newSwitchDocker(t)
	server := buildStatic(t, "./cmd/cloudfield-server", "cloudfield-server")
	agent := buildStatic(t, "./internal/acphost/acpmock/agent", "acp-mock")
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = docker
		cfg.WorktreeMount = "/workspace"
		cfg.ServerBinary = server
		cfg.HarnessUpdateDisabled = true
	})
	coord := &fakeCoordinator{root: t.TempDir()}
	e.sched.UseCoordination(coord, t.TempDir(), false)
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
	omp := "#!/bin/sh\nif [ \"$1\" = acp ]; then exec \"$HOME/.local/bin/acp-mock\"; fi\nsleep 3600\n"
	if err = os.WriteFile(filepath.Join(home, ".local/bin/omp"), []byte(omp), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	t.Cleanup(func() { _ = docker.Destroy(context.Background(), cid) })
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	fix, err := acpmock.Load("claude")
	if err != nil {
		t.Fatal(err)
	}

	if err = e.sched.SwitchMode(ctx, run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	ps := processes(t, docker, cid)
	if !strings.Contains(ps, "omp --auto-approve --resume="+fix.SessionID()) || strings.Contains(ps, "acp-mock") {
		t.Fatalf("processes in Standard mode:\n%s", ps)
	}

	if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Idle, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.SwitchMode(ctx, run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	ps = processes(t, docker, cid)
	if strings.Contains(ps, "--resume=") || !strings.Contains(ps, "acp-mock") {
		t.Fatalf("processes in Enhanced mode:\n%s", ps)
	}
	if _, err = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "a turn after switching back", turnEnded("end_turn", 2))
	if row, _ := e.db.GetRun(ctx, run.ID); row.Mode != domain.LaunchACP || row.HarnessSessionID != "tui-session" {
		t.Fatalf("row mode %q session %q", row.Mode, row.HarnessSessionID)
	}
}
