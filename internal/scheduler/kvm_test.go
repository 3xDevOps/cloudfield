//go:build kvm

package scheduler

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// The session's memory limit, and what the mock agent holds of it: the
// largest process in the session, as a real agent often is.
const (
	kvmSessionMemory = 1 << 30
	kvmAgentMiB      = 200
)

// kvmScheduler returns a scheduler that runs sessions and terminals in real
// VMs, as the server does. It needs what the VM runtime's own KVM tests
// need, and Docker.
func kvmScheduler(t *testing.T, mutate func(*Config)) (*testEnv, *vm.Runtime) {
	t.Helper()
	return kvmSchedulerOn(t, false, mutate)
}

// kvmSchedulerOn is kvmScheduler. With disks, each session's checkout lives
// on a disk of its VM and the real git engine serves it, as on a server
// that runs sessions in VMs, so the VM can be saved.
func kvmSchedulerOn(t *testing.T, disks bool, mutate func(*Config)) (*testEnv, *vm.Runtime) {
	t.Helper()
	dir, kernel, server := os.Getenv("AETHER_VM_TEST_DIR"), os.Getenv("AETHER_VM_TEST_KERNEL"), os.Getenv("AETHER_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"aether.test": t.Name()}))
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, docker, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	var checkouts *gitengine.Engine
	var sched *Scheduler
	vmCfg := vm.Config{
		Docker: docker, DataDir: dir, Images: images,
		Monitor: []string{server, vm.MonitorCommand}, Helper: server, ProgramUnit: memberhome.ProgramUnit, MinFreeDisk: -1,
		HostCheck: func() error { return nil },
	}
	if disks {
		vmCfg.CheckoutDisks = func(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
			return checkouts.VMCheckoutDisk(ctx, path, target, uid, gid)
		}
	}
	vms, err := vm.New(vmCfg)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = vms
		cfg.WorktreeMount = "/workspace"
		cfg.ServerBinary = server
		cfg.StandardImage = "docker.io/library/ubuntu:24.04"
		cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = 1, kvmSessionMemory, 512
		if disks {
			// The git service in the VM needs git in the image.
			cfg.StandardImage = cmp.Or(os.Getenv("AETHER_TEST_IMAGE"), "docker.io/library/buildpack-deps:bookworm-scm")
			checkouts, err = gitengine.New(gitengine.Config{
				ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), Bus: cfg.Bus,
				VM: &gitengine.VM{Disks: images, Guest: vms.Git},
				OnBranchPublished: func(run domain.RunID, commit string, at time.Time) {
					_ = sched.RecordCommit(context.Background(), run, commit, at)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = checkouts.Close() })
			cfg.Git = checkouts
		}
		if mutate != nil {
			mutate(cfg)
		}
	})
	sched = e.sched
	return e, vms
}

// kvmEnhancedSession launches an Enhanced session of the mock agent in a
// real VM, as the server runs one, and returns once its task's turn ended.
func kvmEnhancedSession(t *testing.T, mutate ...func(*Config)) (*testEnv, *domain.Run, runtime.ID) {
	t.Helper()
	e := kvmEnhancedScheduler(t, false, mutate...)
	run, cid := e.kvmLaunch(t)
	return e, run, cid
}

// kvmEnhancedScheduler is kvmSchedulerOn with the mock agent installed in
// the member's home as Claude Code's adapter.
func kvmEnhancedScheduler(t *testing.T, disks bool, mutate ...func(*Config)) *testEnv {
	t.Helper()
	agent := filepath.Join(t.TempDir(), "acp-mock")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", agent, "./internal/acphost/acpmock/agent")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("build the mock agent: %v\n%s", buildErr, out)
	}
	e, _ := kvmSchedulerOn(t, disks, func(cfg *Config) {
		// Claude Code's profile, so the session is set up as one of its
		// sessions is, with the mock as its adapter.
		cfg.Harnesses = map[string]HarnessSpec{
			"claude": {ACPArgs: []string{"sh", "-c", `ACP_MOCK_BALLAST_MIB=` + strconv.Itoa(kvmAgentMiB) + ` exec "$HOME/.local/bin/acp-mock"`}},
		}
		for _, m := range mutate {
			m(cfg)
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
	return e
}

// kvmLaunch launches an Enhanced session of the mock agent and returns once
// its task's turn ended.
func (e *testEnv) kvmLaunch(t *testing.T) (*domain.Run, runtime.ID) {
	t.Helper()
	vms := e.cfg.Runtime
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	launch := time.Now()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, cid)
	})
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	launched := time.Since(launch)
	_, memory, _, err := vms.Exec(t.Context(), cid, []string{"cat", "/sys/fs/cgroup/session/memory.current"}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("launch to the end of the task's turn: %s; the session then holds %s bytes", launched.Round(time.Millisecond), strings.TrimSpace(memory))
	return run, cid
}

// TestKVMTerminalTmpWorksForEveryUser opens the member's environment
// terminal in a real VM and has two unprivileged users other than the
// terminal's own create a file in /tmp, write it and set its times, as apt's
// _apt user does with the signatures it checks.
func TestKVMTerminalTmpWorksForEveryUser(t *testing.T) {
	e, vms := kvmScheduler(t, nil)
	// ExecAttached runs through the coordination CLI in the guest.
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	terminal, err := e.sched.EnsureTerminal(ctx, e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, runtime.ID(terminal.ContainerID))
	})
	for _, user := range []string{"42:65534", "65534:65534"} {
		var out, errOut strings.Builder
		code, err := vms.ExecAttached(ctx, runtime.ID(terminal.ContainerID), runtime.AttachedExec{
			Argv:       []string{"/bin/sh", "-c", `f=$(mktemp /tmp/apt.sig.XXXXXX) && echo signed > "$f" && touch "$f" && cat "$f" && rm "$f"`},
			User:       user,
			WorkingDir: "/",
			Stdout:     &out, Stderr: &errOut,
		})
		if err != nil || code != 0 || out.String() != "signed\n" {
			t.Errorf("user %s in /tmp: %d %q %q %v", user, code, out.String(), errOut.String(), err)
		}
	}
}

// TestKVMEnhancedAgentKilledMidSessionRestarts kills the agent of a live
// Enhanced session in a real VM, as the kernel's OOM killer or a stray
// `pkill` does, and sends the next prompt without pressing anything: the
// agent is back with its conversation and answers it.
func TestKVMEnhancedAgentKilledMidSessionRestarts(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	conversation := e.sched.acp.session(run.ID).SessionID()
	killed := time.Now()
	const kill = `missed=1; for p in /proc/[0-9]*; do if [ "$(cat "$p/comm" 2>/dev/null)" = acp-mock ]; then kill -9 "${p#/proc/}" && missed=0; fi; done; exit $missed`
	if code, _, stderr, err := e.cfg.Runtime.Exec(t.Context(), cid, []string{"/bin/sh", "-c", kill}, ""); err != nil || code != 0 {
		t.Fatalf("kill the agent: exit %d, %v: %s", code, err, stderr)
	}
	for deadline := killed.Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		page, err := e.sched.ACPHistory(run.ID, 0, 0)
		if sess := e.sched.acp.session(run.ID); err == nil && hasNotice("Agent killed")(page.Items) && sess != nil {
			if got := sess.SessionID(); got != conversation {
				t.Fatalf("the restarted agent runs conversation %s, not the killed agent's %s", got, conversation)
			}
			break
		}
		if time.Now().After(deadline) {
			row, getErr := e.db.GetRun(t.Context(), run.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			t.Fatalf("a minute after its agent was killed the session is %s (%s) and waits for a person", row.Status, row.Reason)
		}
	}
	restarted := time.Since(killed)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after the kill"}, false, nil); err != nil {
		t.Fatalf("the prompt after the kill: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the turn after the kill", turnEnded("end_turn", 2))
	t.Logf("agent killed, restarted with its conversation in %s, next prompt answered %s after the kill", restarted.Round(time.Millisecond), time.Since(killed).Round(time.Millisecond))
}

// TestKVMEnhancedStartLogsWhereItsTimeGoes launches an Enhanced session in a
// real VM and reads from the server's log where its agent's start spent its
// time: each part, the host's CPU pressure, the VMs running, the CPU the VM
// used and waited for, and the adapter's own timing line.
func TestKVMEnhancedStartLogsWhereItsTimeGoes(t *testing.T) {
	// The host's CPU pressure comes from its procfs, which TestMain keeps
	// the other tests off.
	procRoot = "/proc"
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	logs := captureLog(t)
	_, run, _ := kvmEnhancedSession(t)
	logged := func(msg string, want ...string) {
		t.Helper()
		var line string
		waitFor(t, msg, func() bool {
			if lines := logs.of(msg, run.ID); len(lines) > 0 {
				line = lines[0]
			}
			return line != ""
		})
		t.Log(strings.TrimSpace(line))
		at := 0
		for _, attr := range want {
			i := strings.Index(line[at:], " "+attr)
			if i < 0 {
				t.Fatalf("%q lacks %s after what comes before it", msg, attr)
			}
			at += i
		}
	}
	logged("scheduler: agent timing", `line="[session/create] `)
	logged("scheduler: agent start", "host_cpu_some_avg10=", "running_vms=", "vm_cpu_ms=", "vm_cpu_wait_ms=",
		"guest_setup_ms=", "setup_user_ms=", "setup_git_ms=", "helper_boot_ms=", "boot_kernel_ms=", "boot_volumes_ms=", "boot_sockets_ms=", "boot_swap_ms=", "agent_ms=", "agent_start_ms=",
		"agent_prep_ms=", "keeper_wait_ms=", "keeper_exec_ms=", "keeper_ready_ms=", "bridge_ms=", "initialize_ms=", "session_new_ms=", "prompt_ms=", "prompt_accepted=")
}

// kvmTurn sends prompt and returns what the agent said in the turn it
// starts, the nth of the session, with whether that turn ended: it does not
// when the agent died under it or failed the prompt, whose error is then
// what is returned.
func kvmTurn(t *testing.T, e *testEnv, run domain.RunID, n int, prompt string) (said string, ended bool) {
	t.Helper()
	sess := e.sched.acp.session(run)
	before, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: prompt}, false, nil); err != nil {
		t.Fatalf("prompt %q: %v", prompt, err)
	}
	for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		page, err := e.sched.ACPHistory(run, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		ended = turnEnded("end_turn", n)(page.Items)
		fresh := page.Items[len(before.Items):]
		if ended || e.sched.acp.session(run) != sess || hasNotice("Prompt failed")(fresh) {
			var text strings.Builder
			for _, it := range fresh {
				switch {
				case it.Kind == acphost.KindMessage && it.Message.Role == "assistant":
					text.WriteString(it.Message.Text)
				case it.Kind == acphost.KindNotice && it.Notice.Title == "Prompt failed":
					text.WriteString(it.Notice.Description)
				}
			}
			return text.String(), ended
		}
		if time.Now().After(deadline) {
			t.Fatalf("prompt %q: the turn neither ended nor lost its agent in 4 minutes", prompt)
		}
	}
}

// TestKVMEnhancedAgentOutlivesCommandsThatFillTheSessionsMemory has the
// agent start 48 commands of some 30 MiB each, every one smaller than the
// agent and together more than the session's memory and swap: the kernel
// kills commands, the agent keeps its process and answers the next prompt.
// It then checks what the command wrapper hands a command.
func TestKVMEnhancedAgentOutlivesCommandsThatFillTheSessionsMemory(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	sess := e.sched.acp.session(run.ID)
	// A command holds its memory in its shell for 20 seconds, then prints
	// a line of its own; bash reports a killed one on a longer line.
	const fill = `exec bash -c 'mkfifo /tmp/hold; exec 3<>/tmp/hold; for i in $(seq 48); do (x=$(head -c 30000000 /dev/zero | tr "\0" x); read -t 20 -u 3 _; echo held) & done; wait'`
	said, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+fill)
	events, _, err := e.cfg.Runtime.(runtime.MemoryEventsRuntime).MemoryEvents(t.Context(), cid)
	if err != nil {
		t.Fatal(err)
	}
	held := strings.Count("\n"+said, "\nheld\n")
	t.Logf("48 commands filled the session's %d MiB: the kernel killed %d processes, %d commands lived, the agent's turn ended: %t", kvmSessionMemory>>20, events.OOMKills, held, ended)
	if !ended || e.sched.acp.session(run.ID) != sess {
		t.Fatalf("the kernel killed the agent, the largest process at %d MiB, not one of its commands", kvmAgentMiB)
	}
	if events.OOMKills == 0 {
		t.Fatal("the commands did not fill the session's memory")
	}
	if said, ended = kvmTurn(t, e, run.ID, 3, "after the kills"); !ended {
		t.Fatalf("the agent did not answer the prompt after the kills: %q", said)
	}

	const probe = `cat /proc/self/oom_score_adj /proc/$PPID/oom_score_adj /proc/self/cgroup /proc/$PPID/cgroup; echo "${AETHER_ACP_COMMAND_PREFIX_ENV-unset}"; printf '%s|' "a b" 'c"d' "$((1+2))"; exit 7`
	said, _ = kvmTurn(t, e, run.ID, 4, acpmock.PromptRun+probe)
	if want := "0\n-500\n0::/session/procs\n0::/session/agent\nunset\na b|c\"d|3|\nexit status 7"; said != want {
		t.Errorf("a command through the wrapper printed %q, want %q: its own OOM score and the agent's, its own cgroup and the agent's, no request of the keeper's, its arguments and its exit status", said, want)
	}

	const cost = `t() { s=$(date +%s%N); for i in $(seq 200); do "$@"; done; echo "$(( ($(date +%s%N) - s) / 200000 )) us"; }; t bash -c true; t /run/aether-acp-command true; cat /sys/fs/cgroup/session/memory.current`
	start := time.Now()
	said, _ = kvmTurn(t, e, run.ID, 5, acpmock.PromptRun+cost)
	t.Logf("a command turn of 400 commands took %s; bash -c true, the same through the wrapper, and the session's memory in bytes:\n%s", time.Since(start).Round(time.Millisecond), said)
}

// TestKVMEnhancedAgentStartsAProcessDuringAForkBomb has one of the agent's
// commands fork until the session's process limit refuses, then has the
// agent start a process of its own, as it must to run a shell.
func TestKVMEnhancedAgentStartsAProcessDuringAForkBomb(t *testing.T) {
	e, run, _ := kvmEnhancedSession(t)
	kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+`exec bash -c 'b() { b | b & }; b' >/dev/null 2>&1 &`)
	time.Sleep(5 * time.Second)
	start := time.Now()
	said, ended := kvmTurn(t, e, run.ID, 3, acpmock.PromptSpawn)
	t.Logf("during the fork bomb the agent answered in %s: %q", time.Since(start).Round(time.Millisecond), said)
	if !ended || !strings.HasPrefix(said, "spawned ") {
		t.Fatalf("the agent could not start a process while its command's fork bomb held the session's process limit: %q", said)
	}
}

// TestKVMEnhancedAgentAnswersAfterAMemoryBomb has one of the agent's
// commands grow past the session's memory and swap, and reports how much of
// the agent the session's reclaim pushed to swap on the way to the kill.
func TestKVMEnhancedAgentAnswersAfterAMemoryBomb(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	sess := e.sched.acp.session(run.ID)
	start := time.Now()
	_, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+`exec bash -c 'x=$(head -c 2000000000 /dev/zero | tr "\0" x)'`)
	bombed := time.Since(start)
	const swapped = `for p in /proc/[0-9]*; do if [ "$(cat "$p/comm" 2>/dev/null)" = acp-mock ]; then grep VmSwap "$p/status"; fi; done`
	_, swap, _, err := e.cfg.Runtime.Exec(t.Context(), cid, []string{"/bin/sh", "-c", swapped}, "")
	if err != nil {
		t.Fatal(err)
	}
	events, _, err := e.cfg.Runtime.(runtime.MemoryEventsRuntime).MemoryEvents(t.Context(), cid)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("a 2 GB command in a %d MiB session: %d OOM kills after %s, the agent's turn ended: %t, the %d MiB agent's %s", kvmSessionMemory>>20, events.OOMKills, bombed.Round(time.Millisecond), ended, kvmAgentMiB, strings.TrimSpace(swap))
	if !ended || e.sched.acp.session(run.ID) != sess || events.OOMKills == 0 {
		t.Fatal("the memory bomb was not killed in place of the agent")
	}
	fields := strings.Fields(swap)
	if len(fields) < 2 {
		t.Fatalf("the agent's VmSwap reads %q", swap)
	}
	if kb, err := strconv.Atoi(fields[1]); err != nil || kb > 16<<10 {
		t.Fatalf("the session's reclaim pushed %s kB of the agent to swap (%v), more than the 16 MiB allowed under its memory.min", fields[1], err)
	}
	start = time.Now()
	if said, answered := kvmTurn(t, e, run.ID, 3, "after the bomb"); !answered {
		t.Fatalf("the agent did not answer the prompt after the memory bomb: %q", said)
	}
	t.Logf("the agent answered the next prompt in %s", time.Since(start).Round(time.Millisecond))
}
