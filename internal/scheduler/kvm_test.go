//go:build kvm

package scheduler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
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
func kvmScheduler(t *testing.T, mutate func(*Config), vmMutate ...func(*vm.Config)) (*testEnv, *vm.Runtime) {
	t.Helper()
	dir, kernel, server := os.Getenv("CLOUDFIELD_VM_TEST_DIR"), os.Getenv("CLOUDFIELD_VM_TEST_KERNEL"), os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set CLOUDFIELD_VM_TEST_DIR, CLOUDFIELD_VM_TEST_KERNEL and CLOUDFIELD_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}))
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, docker, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	vmCfg := vm.Config{
		Docker: docker, DataDir: dir, Images: images,
		Monitor: []string{server, vm.MonitorCommand}, Helper: server, ProgramUnit: memberhome.ProgramUnit, MinFreeDisk: -1,
		HostCheck: func() error { return nil },
	}
	for _, m := range vmMutate {
		m(&vmCfg)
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
		if mutate != nil {
			mutate(cfg)
		}
	})
	return e, vms
}

// kvmEnhancedEnv returns a scheduler whose Enhanced sessions of "claude"
// run the mock agent in real VMs.
func kvmEnhancedEnv(t *testing.T, vmMutate func(*vm.Config), mutate ...func(*Config)) (*testEnv, *vm.Runtime) {
	t.Helper()
	agent := filepath.Join(t.TempDir(), "acp-mock")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", agent, "./internal/acphost/acpmock/agent")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("build the mock agent: %v\n%s", buildErr, out)
	}
	e, vms := kvmScheduler(t, func(cfg *Config) {
		// Claude Code's profile, so the session is set up as one of its
		// sessions is, with the mock as its adapter.
		cfg.Harnesses = map[string]HarnessSpec{
			"claude": {ACPArgs: []string{"sh", "-c", `ACP_MOCK_BALLAST_MIB=` + strconv.Itoa(kvmAgentMiB) +
				` ACP_MOCK_SESSION_NEW_MS=` + strconv.Quote(os.Getenv("ACP_MOCK_SESSION_NEW_MS")) + ` exec "$HOME/.local/bin/acp-mock"`}},
		}
		for _, m := range mutate {
			m(cfg)
		}
	}, vmMutate)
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
	return e, vms
}

// kvmEnhancedSession launches an Enhanced session of the mock agent in a
// real VM, as the server runs one, and returns once its task's turn ended.
func kvmEnhancedSession(t *testing.T, mutate ...func(*Config)) (*testEnv, *domain.Run, runtime.ID) {
	t.Helper()
	e, vms := kvmEnhancedEnv(t, func(*vm.Config) {}, mutate...)
	run, cid := kvmLaunchEnhanced(t, e, vms)
	return e, run, cid
}

func kvmLaunchEnhanced(t *testing.T, e *testEnv, vms *vm.Runtime) (*domain.Run, runtime.ID) {
	t.Helper()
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

// TestKVMEnhancedAgentKilledMidSessionRestarts has the agent of a live
// Enhanced session in a real VM run what `pkill -f next` does, which leaves
// the session as it was. It then kills the agent, as the kernel's OOM killer
// or a stray `pkill` does, and sends the next prompt without pressing
// anything: the agent is back with its conversation and answers it.
func TestKVMEnhancedAgentKilledMidSessionRestarts(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	// The image has no pkill.
	const broad = `for p in /proc/[0-9]*; do [ "${p#/proc/}" = $$ ] || ! tr '\0' ' ' 2>/dev/null <"$p/cmdline" | grep -q next || kill "${p#/proc/}"; done`
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRun + broad}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the turn that kills by command line", turnEnded("end_turn", 2))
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
	waitItems(t, e.sched, run.ID, "the turn after the kill", turnEnded("end_turn", 3))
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

// kvmFillMemory runs 48 commands that each hold 30 MB in their shell for 20
// seconds, then print a line of their own; bash reports a killed one on a
// longer line.
const kvmFillMemory = `exec bash -c 'mkfifo /tmp/hold; exec 3<>/tmp/hold; for i in $(seq 48); do (x=$(head -c 30000000 /dev/zero | tr "\0" x); read -t 20 -u 3 _; echo held) & done; wait'`

// kvmRanks has the agent of run run a command in the session's nth turn, and
// checks where the command, the agent and a process left by a command that
// ended are: each one's OOM score and cgroup.
func kvmRanks(t *testing.T, e *testEnv, run domain.RunID, n int) {
	t.Helper()
	const probe = `sh -c 'sleep 60 >/dev/null 2>&1 & echo $! >/tmp/left'; sleep 2; for p in self $PPID $(cat /tmp/left); do cat /proc/$p/oom_score_adj; sed 's|.*/||' /proc/$p/cgroup; done`
	said, _ := kvmTurn(t, e, run, n, acpmock.PromptRun+probe)
	if got, want := strings.Join(strings.Fields(said), " "), "0 procs -500 agent 0 procs"; got != want {
		t.Errorf("a command, the agent and what a command left behind have the OOM scores and cgroups %q, want %q", got, want)
	}
}

// TestKVMEnhancedAgentOutlivesCommandsThatFillTheSessionsMemory has the
// agent start 48 commands of some 30 MiB each, every one smaller than the
// agent and together more than the session's memory and swap: the kernel
// kills commands, the agent keeps its process and answers the next prompt.
func TestKVMEnhancedAgentOutlivesCommandsThatFillTheSessionsMemory(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	sess := e.sched.acp.session(run.ID)
	said, ended := kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+kvmFillMemory)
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
	kvmRanks(t, e, run.ID, 4)
}

// TestKVMEnhancedAgentStartsAProcessDuringAForkBomb has one of the agent's
// commands fork until the session's process limit refuses, then has the
// agent, still the same process, start one of its own, as it must to run a
// shell.
func TestKVMEnhancedAgentStartsAProcessDuringAForkBomb(t *testing.T) {
	e, run, _ := kvmEnhancedSession(t)
	sess := e.sched.acp.session(run.ID)
	kvmTurn(t, e, run.ID, 2, acpmock.PromptRun+`exec bash -c 'b() { b | b & }; b' >/dev/null 2>&1 &`)
	time.Sleep(5 * time.Second)
	start := time.Now()
	said, ended := kvmTurn(t, e, run.ID, 3, acpmock.PromptSpawn)
	t.Logf("during the fork bomb the agent answered in %s: %q", time.Since(start).Round(time.Millisecond), said)
	if !ended || !strings.HasPrefix(said, "spawned ") {
		t.Fatalf("the agent could not start a process while its command's fork bomb held the session's process limit: %q", said)
	}
	if e.sched.acp.session(run.ID) != sess {
		t.Fatal("the fork bomb ended the agent")
	}
}

// TestKVMEnhancedAgentStartsAProcessBesideAForkBombThatStays has commands
// fork for 5 seconds into processes that then live on. The helper moves them
// to a procs that is full already, and the agent must still have the room to
// start a process.
func TestKVMEnhancedAgentStartsAProcessBesideAForkBombThatStays(t *testing.T) {
	e, run, _ := kvmEnhancedSession(t)
	// Several, as the helper can move one before it forked much.
	for n := range 3 {
		kvmTurn(t, e, run.ID, 2+n, acpmock.PromptRun+`exec perl -e '$end = time + 5; while (time < $end) { fork } sleep 600' >/dev/null 2>&1 &`)
		time.Sleep(6 * time.Second)
	}
	said, ended := kvmTurn(t, e, run.ID, 5, acpmock.PromptSpawn)
	if !ended || !strings.HasPrefix(said, "spawned ") {
		t.Fatalf("the agent could not start a process beside its commands' processes: %q", said)
	}
}

// TestKVMEnhancedAgentAnswersAfterAMemoryBomb has one of the agent's
// commands grow past the session's memory and swap, and reports how much of
// the agent the session's reclaim pushed to swap on the way to the kill. The
// file cache that earlier commands left in the agent's cgroup goes first.
func TestKVMEnhancedAgentAnswersAfterAMemoryBomb(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t)
	sess := e.sched.acp.session(run.ID)
	// Several, as the helper can move one before it wrote much.
	for n := range 4 {
		kvmTurn(t, e, run.ID, 2+n, acpmock.PromptRun+fmt.Sprintf(`head -c 60000000 /dev/zero >/tmp/cache%d`, n))
	}
	cached := func() int {
		mib, err := strconv.Atoi(kvmSh(t, e.cfg.Runtime, cid, "/", `sync; awk '$1 == "file" { n += $2 } $1 == "file_mapped" { n -= $2 } END { print int(n / 1048576) }' /sys/fs/cgroup/session/agent/memory.stat`))
		if err != nil {
			t.Fatal(err)
		}
		return mib
	}
	left := cached()
	start := time.Now()
	_, ended := kvmTurn(t, e, run.ID, 6, acpmock.PromptRun+`exec bash -c 'x=$(head -c 2000000000 /dev/zero | tr "\0" x)'`)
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
	if kept := cached(); left < 32 || kept > left/2 {
		t.Fatalf("the agent's cgroup held %d MiB of its commands' file cache before the bomb and %d MiB after, want at least 32 and then less than half", left, kept)
	}
	fields := strings.Fields(swap)
	if len(fields) < 2 {
		t.Fatalf("the agent's VmSwap reads %q", swap)
	}
	if kb, err := strconv.Atoi(fields[1]); err != nil || kb > 16<<10 {
		t.Fatalf("the session's reclaim pushed %s kB of the agent to swap (%v), more than the 16 MiB allowed under its memory.min", fields[1], err)
	}
	start = time.Now()
	if said, answered := kvmTurn(t, e, run.ID, 7, "after the bomb"); !answered {
		t.Fatalf("the agent did not answer the prompt after the memory bomb: %q", said)
	}
	t.Logf("the agent answered the next prompt in %s", time.Since(start).Round(time.Millisecond))
}

// TestKVMStandardAgentOutlivesCommandsThatFillTheSessionsMemory has the
// agent of a Standard session, a copy of bash that is larger than each of
// its commands, fill the session's memory with them. The kernel kills
// commands and the agent goes on.
func TestKVMStandardAgentOutlivesCommandsThatFillTheSessionsMemory(t *testing.T) {
	agent := `x=$(head -c 100000000 /dev/zero | tr "\0" x); echo $$ >/tmp/agent.pid
bash -c ` + shellquote.Quote(kvmFillMemory) + ` >/dev/null 2>&1
touch /tmp/filled; while sleep 1; do :; done`
	e, vms := kvmScheduler(t, func(cfg *Config) {
		cfg.Harnesses = map[string]HarnessSpec{
			"claude": {TUIArgs: []string{"sh", "-c", "cp /bin/bash /tmp/agent; exec /tmp/agent -c " + shellquote.Quote(agent)}},
		}
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchTUI)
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
	if got := kvmSh(t, vms, cid, "/", `for i in $(seq 120); do [ -e /tmp/filled ] && break; sleep 1; done; p=$(cat /tmp/agent.pid); cat /proc/$p/comm /proc/$p/oom_score_adj; sed 's|.*/||' /proc/$p/cgroup`); got != "agent\n-500\nagent" {
		t.Fatalf("after its commands filled the memory the agent's process, OOM score and cgroup are %q, want it alive at -500 in its own", got)
	}
	events, _, err := vms.MemoryEvents(ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	if events.OOMKills == 0 {
		t.Fatal("the commands did not fill the session's memory")
	}
}
