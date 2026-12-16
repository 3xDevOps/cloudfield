package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// Under go test the staged server binary a supervisor starts its children
// through is this test binary.
func init() {
	if len(os.Args) > 1 && os.Args[1] == TerminalChildCommand {
		fmt.Fprintln(os.Stderr, TerminalChild(os.Args[2:]))
		os.Exit(1)
	}
}

// withoutBash makes the supervisor's login shell /bin/sh, as on an image
// that has no bash.
func withoutBash(argv []string) []string {
	argv = slices.Clone(argv)
	argv[2] = strings.ReplaceAll(argv[2], "/bin/bash", "/no/bash")
	return argv
}

// Ctrl-C stops a command typed in the login shell, and the shell reads the
// next line.
func TestSupervisorShellCommandStopsAtCtrlC(t *testing.T) {
	t.Parallel()
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"bash", "sh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			state := filepath.Join(dir, "state")
			argv := supervisorCommand(filepath.Join(dir, "next-command"), state, testBinary, "", nil)
			if shell == "sh" {
				argv = withoutBash(argv)
			}
			p := startTestPTYProcess(t, argv)
			defer func() {
				_ = p.cmd.Process.Kill()
				_ = p.master.Close()
			}()
			if _, err := p.master.Write([]byte("sleep 3607\n")); err != nil {
				t.Fatal(err)
			}
			job := terminalJobCommand(state)
			waitFor(t, "the command to hold the terminal", func() bool {
				out, _ := exec.Command(job[0], job[1:]...).Output()
				return strings.TrimSpace(string(out)) == "sleep"
			})
			if _, err := p.master.Write([]byte("\x03printf 'after-%s\\n' interrupt\n")); err != nil {
				t.Fatal(err)
			}
			p.waitForOutput(t, "after-interrupt")
		})
	}
}

// Nothing typed for the agent as it quits reaches the login shell that
// follows: not what waits in the terminal, not what arrives just after the
// exit, and not the rest of a write longer than the terminal holds.
func TestTheShellAfterAnAgentDiscardsWhatWasTypedForIt(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"bash", "sh"} {
		for _, when := range []string{"as it quits", "after it exited", "longer than the terminal holds"} {
			t.Run(shell+" "+when, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				ran := filepath.Join(dir, "ran")
				touch := []byte("touch " + shellquote.QuoteAlways(ran) + "\n")
				reporter, _ := testReporter(t)
				agent := []string{"/bin/sh", "-c", "read -r line; printf 'agent-%s\\n' quitting; sleep 2; exit 3"}
				argv := supervisorCommand(filepath.Join(dir, "next-command"), filepath.Join(dir, "state"), reporter, "", agent)
				if shell == "sh" {
					argv = withoutBash(argv)
				}
				p := startTestPTYProcess(t, argv)
				defer func() {
					_ = p.cmd.Process.Kill()
					_ = p.master.Close()
				}()
				if _, err := p.master.Write([]byte("quit\n")); err != nil {
					t.Fatal(err)
				}
				p.waitForOutput(t, "agent-quitting")
				wrote := make(chan error, 1)
				switch when {
				case "as it quits":
					_, err := p.master.Write(touch)
					wrote <- err
				case "after it exited":
					waitFor(t, "the drain after the agent", func() bool { return drainStarted(p.cmd.Process.Pid) })
					time.Sleep(200 * time.Millisecond)
					_, err := p.master.Write(touch)
					wrote <- err
				default:
					long := append(bytes.Repeat([]byte(": "+strings.Repeat("x", 61)+"\n"), 4096), touch...)
					go func() {
						_, err := p.master.Write(long)
						wrote <- err
					}()
					for deadline := time.Now().Add(waitTimeout); len(wrote) == 0; {
						if time.Now().After(deadline) {
							t.Fatal("the terminal did not take the whole write")
						}
						p.drainOutput()
						time.Sleep(50 * time.Millisecond)
					}
				}
				p.waitForOutput(t, "the agent exited with code 3")
				if _, err := p.master.Write([]byte("printf 'shell-%s\\n' reads\n")); err != nil {
					t.Fatal(err)
				}
				p.waitForOutput(t, "shell-reads")
				if err := <-wrote; err != nil {
					t.Fatal(err)
				}
				out := p.output.String()
				if !strings.Contains(out[strings.LastIndex(out, "the agent exited with code 3"):], "printf 'shell-%s\\n' reads") {
					t.Errorf("the login shell's terminal does not show what is typed:\n%s", out)
				}
				if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("the login shell ran a line typed for the agent: stat = %v\n%s", err, p.output.String())
				}
			})
		}
	}
}

// An agent that exits while the server holds its terminal's claim for a
// typed write is followed by the drain and the shell only once the claim is
// released, so what the write typed never reaches the shell.
func TestTheShellAfterAnAgentWaitsForATypedWriteToEnd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	ran := filepath.Join(dir, "ran")
	reporter, _ := testReporter(t)
	agent := []string{"/bin/sh", "-c", "read -r line; printf 'agent-%s\\n' quitting; exit 3"}
	p := startTestPTYProcess(t, supervisorCommand(filepath.Join(dir, "next-command"), state, reporter, "", agent))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	claim := typingCommand(state)
	if out, err := exec.Command(claim[0], claim[1:]...).CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("the claim = %q, %v; want the agent's state, no file", out, err)
	}
	if _, err := p.master.Write([]byte("quit\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "agent-quitting")
	waitFor(t, "the supervisor waiting for the claim", func() bool { return supervisorChild(p.cmd.Process.Pid, "sleep\x001\x00") != 0 })
	if got, err := os.ReadFile(state); err != nil || string(got) != "exited 3\n" {
		t.Fatalf("the state is %q, %v; want the agent's exit", got, err)
	}
	if _, err := p.master.Write([]byte("touch " + shellquote.QuoteAlways(ran) + "\n")); err != nil {
		t.Fatal(err)
	}
	release := releaseCommand(state)
	if out, err := exec.Command(release[0], release[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("the release = %q, %v", out, err)
	}
	p.waitForOutput(t, "the agent exited with code 3")
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' reads\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-reads")
	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the login shell ran a line typed for the agent: stat = %v\n%s", err, p.output.String())
	}
}

// A swap that ends the shell after the agent while its terminal's input is
// drained leaves the terminal's settings as they were.
func TestASwapDuringTheDrainRestoresTheTerminal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next := filepath.Join(dir, "next-command")
	reporter, _ := testReporter(t)
	p := startTestPTYProcess(t, supervisorCommand(next, filepath.Join(dir, "state"), reporter, "", []string{"/bin/sh", "-c", "exit 3"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	waitFor(t, "the drain after the agent", func() bool { return drainStarted(p.cmd.Process.Pid) })
	if err := os.WriteFile(next, []byte("# n1\nstty -a | tr -s ' ;\\n' '\\n\\n\\n' | sed 's/^/stty:/'; exec sleep 3608\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "stty:-echonl")
	for _, flag := range []string{"icanon", "echo", "isig"} {
		if !strings.Contains(p.output.String(), "stty:"+flag+"\r\n") {
			t.Errorf("the terminal after the swap lacks %s:\n%s", flag, p.output.String())
		}
	}
}

// A swap to a login shell that ends the drain after the agent drains the
// terminal again before that shell starts.
func TestASwapToAShellDuringTheDrainDrainsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, ran := filepath.Join(dir, "next-command"), filepath.Join(dir, "ran")
	reporter, _ := testReporter(t)
	p := startTestPTYProcess(t, supervisorCommand(next, filepath.Join(dir, "state"), reporter, "", []string{"/bin/sh", "-c", "exit 3"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	sup := p.cmd.Process.Pid
	var first int
	waitFor(t, "the drain after the agent", func() bool { first = supervisorChild(sup, "\x00-c\x00:\x00"); return first != 0 })
	if err := os.WriteFile(next, []byte("# n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a second drain", func() bool {
		pid := supervisorChild(sup, "\x00-c\x00:\x00")
		return pid != 0 && pid != first
	})
	if _, err := p.master.Write([]byte("touch " + shellquote.QuoteAlways(ran) + "\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the login shell", func() bool { return supervisorChild(sup, "\x00-l\x00") != 0 })
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' reads\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-reads")
	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the login shell ran a line written while the terminal drained: stat = %v\n%s", err, p.output.String())
	}
}

// A child whose signal from the supervisor came before its exec, and so was
// lost, does not start its command; one the file does not name does.
func TestATerminalChildTheSupervisorIsEndingDoesNotStart(t *testing.T) {
	t.Parallel()
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ending, ran := filepath.Join(dir, "ending"), filepath.Join(dir, "ran")
	for _, tc := range []struct {
		write string
		runs  bool
	}{{`echo $$`, false}, {`echo 1`, true}} {
		cmd := exec.Command("/bin/sh", "-c", tc.write+` > "$1"; exec "$2" `+TerminalChildCommand+` /bin/sh -c ': > "$1"' sh "$3"`, "sh", ending, testBinary, ran)
		cmd.Env = append(os.Environ(), endingEnv+"="+ending)
		err := cmd.Run()
		_, statErr := os.Stat(ran)
		if started := statErr == nil; started != tc.runs || (err == nil) != tc.runs {
			t.Errorf("ending file %q: command ran = %v, err = %v; want ran = %v", tc.write, started, err, tc.runs)
		}
	}
}

// drainStarted reports whether the supervisor with process id supervisor
// has started the step that drains its terminal after the agent.
func drainStarted(supervisor int) bool {
	return supervisorChild(supervisor, "\x00-c\x00:\x00") != 0
}

// supervisorChild is the process id of a child of the supervisor with
// process id supervisor whose command line ends in suffix, or 0.
func supervisorChild(supervisor int, suffix string) int {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, stat := range stats {
		line, err := os.ReadFile(stat)
		if err != nil {
			continue
		}
		fields := strings.Fields(string(line[bytes.LastIndexByte(line, ')')+1:]))
		cmdline, _ := os.ReadFile(filepath.Join(filepath.Dir(stat), "cmdline"))
		if len(fields) > 1 && fields[1] == strconv.Itoa(supervisor) && bytes.HasSuffix(cmdline, []byte(suffix)) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(stat)))
			return pid
		}
	}
	return 0
}

// TestSupervisorSwapsItsChild drives the real supervisor script on a PTY
// through the swaps a mode switch asks for: the agent for a resumed command,
// that command's exit, a login shell, and a child that ignores SIGTERM.
func TestSupervisorSwapsItsChild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", []string{testBinary,
		"-test.run=^TestSupervisorSignalChild$", "--", "harness"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	swap := func(content string) {
		t.Helper()
		if err := os.WriteFile(next, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
			t.Fatal(err)
		}
	}
	waitState := func(want string) {
		t.Helper()
		waitFor(t, "supervisor state "+want, func() bool {
			got, _ := os.ReadFile(state)
			return strings.TrimSpace(string(got)) == want
		})
	}

	p.waitForOutput(t, "harness-ready")
	swap("# n1\nprintf 'resumed-%s\\n' up; exit 7\n")
	p.waitForOutput(t, "harness-term")
	p.waitForOutput(t, "resumed-up")
	waitState("n1 exited 7")
	p.waitForOutput(t, "[cloudfield] the agent exited with code 7")
	signalChild := "exec " + shellquote.QuoteAlways(testBinary) + " '-test.run=^TestSupervisorSignalChild$' -- "
	if _, err := p.master.Write([]byte(signalChild + "fallback\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "fallback-ready")

	swap("# n2\n")
	p.waitForOutput(t, "fallback-hup")
	waitState("n2 shell")
	if _, err := p.master.Write([]byte(signalChild + "shell\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-ready")

	// Acknowledge TERM without exiting so the force signal cannot race it.
	swap("# n3\n" + signalChild + "stubborn\n")
	p.waitForOutput(t, "shell-hup")
	p.waitForOutput(t, "stubborn-up")
	swap("# n4\n")
	p.waitForOutput(t, "stubborn-term")
	if got, err := os.ReadFile(state); err != nil || strings.TrimSpace(string(got)) != "n3 started" {
		t.Fatalf("a child that ignores SIGTERM was replaced without a second SIGALRM: state = %q, err = %v", got, err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	waitState("n4 shell")
	if _, err := p.master.Write([]byte("printf 'after-kill-%s\\n' ok\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "after-kill-ok")

	if got := strings.Count(p.output.String(), "[cloudfield] the agent exited with code"); got != 1 {
		t.Fatalf("harness exit lines = %d, output = %q", got, p.output.String())
	}
}

// A shell trap can remain pending forever if its signal arrives just before
// a read syscall blocks. Register a buffered signal channel before readiness
// instead. "fallback" and "shell" stand in for login shells, which the
// supervisor stops with HUP.
func TestSupervisorSignalChild(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	args := os.Args[i+1:]
	if len(args) != 1 {
		t.Fatalf("unexpected helper arguments: %q", args)
	}
	name, ready, sig, word := args[0], "ready", syscall.SIGTERM, "term"
	switch name {
	case "harness":
	case "stubborn":
		ready = "up"
	case "fallback", "shell":
		sig, word = syscall.SIGHUP, "hup"
	default:
		t.Fatalf("unexpected helper arguments: %q", args)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sig)
	defer signal.Stop(signals)
	fmt.Printf("%s-%s\n", name, ready)
	for range signals {
		fmt.Printf("%s-%s\n", name, word)
		if name != "stubborn" {
			return
		}
	}
}

// A resume command that fails as it starts is an exit like any other: the
// supervisor records it and leaves a login shell, and never runs a new
// conversation in its place, also when the next-command file holds one.
func TestSupervisorLeavesAShellWhenTheResumeFailsAtOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	env := map[string]string{"AGENT_SAYS": "a b"}
	resume := nextCommand("", "", []string{"/bin/sh", "-c", `printf 'no-conversation-%s-%s\n' "$1" "$AGENT_SAYS"; exit 1`, "agent", "it's gone"}, env)
	fresh := nextCommand("n1", "", []string{"/bin/sh", "-c", `printf 'agent-%s\n' new; read -r line`}, env)
	if err := os.WriteFile(next, fresh, 0o644); err != nil {
		t.Fatal(err)
	}
	p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", []string{"/bin/sh", "-c", string(resume)}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	p.waitForOutput(t, "no-conversation-it's gone-a b")
	p.waitForOutput(t, "[cloudfield] the agent exited with code 1. This terminal is now a shell in ")
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-up")
	if got, _ := os.ReadFile(state); string(got) != "exited 1\n" {
		t.Fatalf("state after the resume failed = %q, want the exit", got)
	}
	if out := p.output.String(); strings.Contains(out, "agent-new") || strings.Contains(out, "starts a new one") {
		t.Fatalf("a failed resume started a new conversation: %q", out)
	}
}

// Resume starts the agent over the login shell an exit left. That shell
// took the terminal's foreground, and the command that replaces it must
// read what is typed next. bash gives the foreground back as the swap ends
// it; sh, the login shell of an image with no bash, does not.
func TestSupervisorGivesTheTerminalToACommandStartedOverTheShell(t *testing.T) {
	t.Parallel()
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"bash", "sh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
			argv := supervisorCommand(next, state, testBinary, "", []string{"/bin/sh", "-c", "exit 0"})
			if shell == "sh" {
				argv = withoutBash(argv)
			}
			p := startTestPTYProcess(t, argv)
			defer func() {
				_ = p.cmd.Process.Kill()
				_ = p.master.Close()
			}()
			p.waitForOutput(t, "[cloudfield] the agent exited with code 0.")
			if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\n")); err != nil {
				t.Fatal(err)
			}
			p.waitForOutput(t, "shell-up")
			body := "printf 'agent-%s\\n' back; IFS= read -r line; printf 'agent-got:%s\\n' \"$line\"; exec sleep 3606\n"
			if err := os.WriteFile(next, []byte("# n1\n"+body), 0o644); err != nil {
				t.Fatal(err)
			}
			// The server's swap, not one signal: bash only notes a SIGHUP
			// that lands as it returns to its prompt, and ends at its next
			// input or the swap's second signal.
			if out, err := exec.Command("/bin/sh", "-c", swapScript, "aether-swap", "n1", "0", state, shellquote.Quote(state)).CombinedOutput(); err != nil {
				t.Fatalf("the swap: %v: %q", err, out)
			}
			p.waitForOutput(t, "agent-back")
			if _, err := p.master.Write([]byte("typed-to-the-agent\n")); err != nil {
				t.Fatal(err)
			}
			p.waitForOutput(t, "agent-got:typed-to-the-agent")
			if got, _ := os.ReadFile(state); string(got) != "n1 started\n" {
				t.Fatalf("state once the command runs = %q", got)
			}
		})
	}
}

// A state file from the container's previous start must not read as this
// start's agent having exited.
func TestSupervisorRecordsThatItsAgentExited(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	if err := os.WriteFile(state, []byte("exited 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", []string{"/bin/sh", "-c", "printf 'agent-%s\\n' up; read -r line; exit 3"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	p.waitForOutput(t, "agent-up")
	if got, err := os.ReadFile(state); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("state while the agent runs = %q, err = %v; want none", got, err)
	}
	if _, err := p.master.Write([]byte("quit\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "[cloudfield] the agent exited with code 3")
	waitFor(t, "the agent's exit in the supervisor state", func() bool {
		got, _ := os.ReadFile(state)
		return string(got) == "exited 3\n"
	})
}

// testReporter is a stand-in for the staged server binary that appends the
// arguments of each report to the file it returns, one call a line.
func testReporter(t *testing.T) (command, calls string) {
	t.Helper()
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	command, calls = filepath.Join(dir, "reporter"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\n[ \"$1\" != " + TerminalChildCommand + " ] || exec " + shellquote.QuoteAlways(testBinary) + " \"$@\"\necho \"$*\" >> " + shellquote.QuoteAlways(calls) + "\n"
	if err := os.WriteFile(command, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return command, calls
}

// The supervisor tells the server once for each command that exits on its
// own, the first and one a swap started, and not for a child a swap ended.
func TestSupervisorTellsTheServerWhenTheAgentExits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	reporter, calls := testReporter(t)
	p := startTestPTYProcess(t, supervisorCommand(next, state, reporter, "", []string{"/bin/sh", "-c", "printf 'agent-%s\\n' up; read -r line; exit 3"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	told := func(want string) {
		t.Helper()
		waitFor(t, "the supervisor's calls to read "+want, func() bool {
			got, _ := os.ReadFile(calls)
			return string(got) == want
		})
	}
	p.waitForOutput(t, "agent-up")
	if got, _ := os.ReadFile(calls); len(got) != 0 {
		t.Fatalf("the supervisor called the server while the agent ran: %q", got)
	}
	if _, err := p.master.Write([]byte("quit\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "the agent exited with code 3")
	told("report terminal\n")

	if err := os.WriteFile(next, []byte("# n1\nprintf 'resumed-%s\\n' up; read -r line; exit 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "resumed-up")
	if err := os.WriteFile(next, []byte("# n2\nprintf 'again-%s\\n' up; read -r line; exit 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "again-up")
	if got, _ := os.ReadFile(calls); string(got) != "report terminal\n" {
		t.Fatalf("calls after two swaps = %q, want only the first exit's", got)
	}
	if _, err := p.master.Write([]byte("quit\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "the agent exited with code 5")
	told("report terminal\nreport terminal\n")
	if got, _ := os.ReadFile(state); string(got) != "n2 exited 5\n" {
		t.Fatalf("state after the swapped command exited = %q", got)
	}
	if got := strings.Count(p.output.String(), "the agent exited with code"); got != 2 {
		t.Fatalf("exit lines = %d, want one for each exit that was not a swap: %q", got, p.output.String())
	}
}

// A supervisor started with no command says from the first that its
// terminal runs a shell, prints its notice once above it and calls nobody.
func TestSupervisorWithNoCommandSaysAShellRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	reporter, calls := testReporter(t)
	p := startTestPTYProcess(t, supervisorCommand(next, state, reporter, "no agent was started: it's a test", nil))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	p.waitForOutput(t, "[cloudfield] no agent was started: it's a test")
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\nexit\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-up")
	if got, _ := os.ReadFile(state); string(got) != "shell\n" {
		t.Fatalf("state of a supervisor with no command = %q", got)
	}
	// The login shell that exited is followed by another, with no notice.
	if _, err := p.master.Write([]byte("printf 'second-%s\\n' shell\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "second-shell")
	if got := strings.Count(p.output.String(), "[cloudfield]"); got != 1 {
		t.Fatalf("lines from the supervisor = %d, want the notice once: %q", got, p.output.String())
	}
	if got, _ := os.ReadFile(calls); len(got) != 0 {
		t.Fatalf("a supervisor with no agent called the server: %q", got)
	}
	if agentRuns("shell\n") || !agentRuns("") || !agentRuns("n1 started\n") || agentRuns("n1 shell\n") || agentRuns("exited 0\n") || agentRuns("n1 exited 2\n") || agentRuns("waiting\n") {
		t.Fatal("agentRuns reads a supervisor state wrong")
	}
}

// The check that keeps a start from ending a person's program looks only at
// the supervisor's own terminal: a shell at its prompt there is nothing, a
// program run in it is named, and a program on any other terminal is not
// its business.
func TestTheTerminalJobIsTheProgramInTheAgentsTerminal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", nil))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	other := startTestPTYProcess(t, []string{"/bin/sh", "-c", "printf 'other-%s\\n' up; exec sleep 3604"})
	defer func() {
		_ = other.cmd.Process.Kill()
		_ = other.master.Close()
	}()
	other.waitForOutput(t, "other-up")
	job := func() string {
		t.Helper()
		argv := terminalJobCommand(state)
		out, err := exec.Command(argv[0], argv[1:]...).Output()
		if err != nil {
			t.Fatalf("the terminal job check: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-up")
	if got := job(); got != "" {
		t.Fatalf("job beside a shell at its prompt = %q, want none", got)
	}
	if _, err := p.master.Write([]byte("sleep 3605\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the program in the agent's terminal to be named", func() bool { return job() == "sleep" })

	argv := terminalJobCommand(filepath.Join(dir, "no-such-state"))
	if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err == nil || !strings.Contains(string(out), "no session supervisor") {
		t.Fatalf("the check with no supervisor = %q, %v; want it to say so", out, err)
	}
}

func TestSupervisorIgnoresServedSwap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state, starts := filepath.Join(dir, "next-command"), filepath.Join(dir, "state"), filepath.Join(dir, "starts")
	p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", []string{"/bin/sh", "-c", "printf 'harness-%s\\n' ready; while :; do read -r line; done"}))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	p.waitForOutput(t, "harness-ready")
	body := "trap 'exit 8' TERM; echo up >> " + shellquote.QuoteAlways(starts) + "; printf 'served-%s\\n' ready; IFS= read -r line; printf 'served-input:%s\\n' \"$line\"; exit 7\n"
	if err := os.WriteFile(next, []byte("# n1\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "served-ready")
	if err := p.cmd.Process.Signal(syscall.SIGALRM); err != nil {
		t.Fatal(err)
	}
	// Let the same child finish through its PTY input. Observing its exit
	// from the supervisor ensures the stale signal was handled; elapsed
	// time alone cannot establish that on a busy host.
	if _, err := p.master.Write([]byte("finish\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "served-input:finish")
	p.waitForOutput(t, "[cloudfield] the agent exited with code 7")
	if got, _ := os.ReadFile(starts); string(got) != "up\n" {
		t.Fatalf("a SIGALRM for a served request restarted the child: starts = %q", got)
	}
	if got, _ := os.ReadFile(state); strings.TrimSpace(string(got)) != "n1 exited 7" {
		t.Fatalf("state after the served child finished = %q", got)
	}
}

// The next-command script reads the instruction argument's value from its
// file as it runs and passes it as one argument, byte for byte; a file
// that is missing gives empty instructions, quoted where the agent takes
// them quoted.
func TestNextCommandReadsTheInstructionArgumentAsItRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	argv := filepath.Join(dir, "argv")
	if err := os.WriteFile(argv, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	value := "it's \"quoted\" $HOME `id` \\ $(id)\n\tline two\n\n"
	shells := []string{"/bin/sh"}
	if _, err := os.Stat("/bin/bash"); err == nil {
		shells = append(shells, "/bin/bash")
	}
	for _, tc := range []struct {
		name, file string
		args, want []string
	}{
		{"plain", value, []string{"--append-system-prompt", instructionArgMarker}, []string{"--append-system-prompt", value}},
		{"quoted", `"a \"b\" $c"`, []string{"-c", "developer_instructions=" + quotedInstructionArgMarker}, []string{"-c", `developer_instructions="a \"b\" $c"`}},
		{"plain, no file", "", []string{"--append-system-prompt", instructionArgMarker}, []string{"--append-system-prompt", ""}},
		{"quoted, no file", "", []string{"-c", "developer_instructions=" + quotedInstructionArgMarker}, []string{"-c", `developer_instructions=""`}},
	} {
		value := filepath.Join(dir, coordtransport.InstructionArgName)
		_ = os.Remove(value)
		if tc.file != "" {
			if err := os.WriteFile(value, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		script := nextCommand("n", dir, append([]string{argv}, tc.args...), nil)
		if strings.Contains(string(script), "line two") || strings.Contains(string(script), "developer_instructions=\"") {
			t.Fatalf("%s: next-command %q holds the value", tc.name, script)
		}
		_, body, _ := strings.Cut(string(script), "\n")
		for _, shell := range shells {
			out, err := exec.Command(shell, "-c", body).Output()
			if err != nil {
				t.Fatalf("%s under %s: %v", tc.name, shell, err)
			}
			if got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"); !slices.Equal(got, tc.want) {
				t.Fatalf("%s under %s: argv %q, want %q", tc.name, shell, got, tc.want)
			}
		}
	}
}

// The server's swap runs as the session user, who may not signal PID 1
// where that is not the supervisor, as in a VM: it signals the supervisor
// itself, and finds one an older server started, which wrote no process id
// file, by its command line.
func TestSwapSignalsASupervisorThatIsNotPID1(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may signal PID 1, which a swap that fell back to it would")
	}
	for name, pidFile := range map[string]string{
		"with its process id file":                         "",
		"started by an older server":                       "remove",
		"with a process id file a sandbox process rewrote": "\x1b]52;c;aGk=\x07\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
			p := startTestPTYProcess(t, supervisorCommand(next, state, "", "", nil))
			defer func() {
				_ = p.cmd.Process.Kill()
				_ = p.master.Close()
			}()
			if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\n")); err != nil {
				t.Fatal(err)
			}
			p.waitForOutput(t, "shell-up")
			switch pidFile {
			case "":
			case "remove":
				if err := os.Remove(state + ".pid"); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(state+".pid", []byte(pidFile), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(next, []byte("# n1\nprintf 'agent-%s\\n' up; exec sleep 3603\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("/bin/sh", "-c", swapScript, "aether-swap", "n1", "0", state, shellquote.Quote(state)).CombinedOutput(); err != nil {
				t.Fatalf("the swap: %v: %q", err, out)
			}
			p.waitForOutput(t, "agent-up")
			if got, _ := os.ReadFile(state); string(got) != "n1 started\n" {
				t.Fatalf("state after the swap = %q", got)
			}
		})
	}
}

// A terminal that boots as a login shell says so before the supervisor does
// anything slow: with no state yet it would read as the agent running.
func TestSupervisorSaysAShellRunsBeforeItsProbe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	next, state := filepath.Join(dir, "next-command"), filepath.Join(dir, "state")
	probing, release := filepath.Join(dir, "probing"), filepath.Join(dir, "release")
	reporter := filepath.Join(dir, "reporter")
	script := "#!/bin/sh\n: > " + shellquote.QuoteAlways(probing) + "\nwhile [ ! -e " + shellquote.QuoteAlways(release) + " ]; do sleep 0.05; done\nexit 1\n"
	if err := os.WriteFile(reporter, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := startTestPTYProcess(t, supervisorCommand(next, state, reporter, "", nil))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	waitFor(t, "the supervisor's probe", func() bool {
		_, err := os.Stat(probing)
		return err == nil
	})
	got, err := os.ReadFile(state)
	if string(got) != "shell\n" {
		t.Fatalf("state while the probe runs = %q, %v; want a shell", got, err)
	}
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.master.Write([]byte("printf 'shell-%s\\n' up\n")); err != nil {
		t.Fatal(err)
	}
	p.waitForOutput(t, "shell-up")
}

// The line under an agent that exited names the session's own resume
// command where the supervisor knows the session, under either name of the
// variable, and no command where it does not.
func TestSupervisorExitLineNamesTheResumeCommand(t *testing.T) {
	t.Parallel()
	const start, end = "[cloudfield] the agent exited with code 2. This terminal is now a shell in ", " An agent you start here by hand gets no messages or status from Cloudfield."
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"the new name": {[]string{"CLOUDFIELD_RUN_ID=run-7", "AETHER_RUN_ID="}, ". To start the agent again: Resume or Start a new conversation on the session page, or cloudfield resume run-7 on your own machine." + end},
		"the old name": {[]string{"-u", "CLOUDFIELD_RUN_ID", "AETHER_RUN_ID=run-8"}, ". To start the agent again: Resume or Start a new conversation on the session page, or cloudfield resume run-8 on your own machine." + end},
		"no session":   {[]string{"-u", "CLOUDFIELD_RUN_ID", "-u", "AETHER_RUN_ID"}, ". To start the agent again: Resume or Start a new conversation on the session page." + end},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			argv := supervisorCommand(filepath.Join(dir, "next-command"), filepath.Join(dir, "state"), "", "", []string{"/bin/sh", "-c", "exit 2"})
			p := startTestPTYProcess(t, append(append([]string{"env"}, tc.env...), argv...))
			defer func() {
				_ = p.cmd.Process.Kill()
				_ = p.master.Close()
			}()
			p.waitForOutput(t, end)
			out := strings.ReplaceAll(p.output.String(), "\r\n", "\n")
			_, line, found := strings.Cut(out, start)
			if line, _, _ = strings.Cut(line, "\n"); !found || !strings.HasSuffix(line, tc.want) {
				t.Fatalf("the exit line = %q, want it to end %q", out, tc.want)
			}
		})
	}
}

// The session user can replace the state file. A pipe, which a plain read
// would wait on until somebody wrote to it, is refused at once.
func TestTheStateReadRefusesAFileThatIsNotRegular(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	read := func(name string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		argv := stateReadCommand(filepath.Join(dir, name))
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		// The shell's cat outlives it, holding the output open.
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if ctx.Err() != nil {
			t.Fatalf("the read of %s was held until its deadline", name)
		}
		return string(out), err
	}
	if out, err := read("none"); err != nil || out != "" {
		t.Fatalf("the read with no state file = %q, %v; want nothing", out, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("exited 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := read("state"); err != nil || out != "exited 2\n" {
		t.Fatalf("the read of a state file = %q, %v", out, err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pipe", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pipe", "link"} {
		if out, err := read(name); err == nil {
			t.Fatalf("the read of %s = %q, want it refused", name, out)
		}
	}
}

// The swap signals the session supervisor or nothing: with no supervisor
// found it fails and says so. kill is a shell function here, so nothing is
// signalled.
func TestSwapSignalsOnlyTheSessionSupervisor(t *testing.T) {
	t.Parallel()
	for name, pidFile := range map[string]string{"no id file": "", "id 0": "0\n", "id 1": "1\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			state, log := filepath.Join(dir, "state"), filepath.Join(dir, "kills")
			const previous = "n0 exited 0\n"
			if err := os.WriteFile(state, []byte(previous), 0o644); err != nil {
				t.Fatal(err)
			}
			if pidFile != "" {
				if err := os.WriteFile(state+".pid", []byte(pidFile), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			script := `kill() { printf '%s\n' "$*" >> "$KILL_LOG"; return 1; }` + "\n" + swapScript
			cmd := exec.Command("/bin/sh", "-c", script, "aether-swap", "n1", "0", state, shellquote.Quote(state))
			cmd.Env = append(os.Environ(), "KILL_LOG="+log)
			out, err := cmd.CombinedOutput()
			kills, _ := os.ReadFile(log)
			for line := range strings.Lines(string(kills)) {
				if target := strings.Fields(line); len(target) > 0 && (target[len(target)-1] == "0" || target[len(target)-1] == "1") {
					t.Errorf("the swap ran kill %s, want no signal without a supervisor", strings.TrimSpace(line))
				}
			}
			if err == nil {
				t.Errorf("the swap with no supervisor succeeded: %q", out)
			}
			if want := "the session supervisor could not be verified through " + state + ".pid or /proc: no process in /proc other than process 1 runs the supervisor's script with the line state_file=" + shellquote.Quote(state); !strings.HasPrefix(string(out), want) {
				t.Errorf("the swap said %q, want the cause named", out)
			}
			if got, _ := os.ReadFile(state); string(got) != previous {
				t.Errorf("the state file holds %q after the swap, want %q as before it", got, previous)
			}
		})
	}
}

// A swap that cannot read command lines says so rather than that no process
// is the supervisor.
func TestSwapWithoutTrSaysItCannotVerifyTheSupervisor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin, state := filepath.Join(dir, "bin"), filepath.Join(dir, "state")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"cat", "sleep", "rm"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", swapScript, "aether-swap", "n1", "0", state, shellquote.Quote(state))
	cmd.Env = []string{"PATH=" + bin}
	out, err := cmd.CombinedOutput()
	if want := "the session supervisor could not be verified through " + state + ".pid or /proc: tr, which reads a process's command line, is not installed in the session\n"; err == nil || string(out) != want {
		t.Errorf("the swap without tr: %v: %q, want %q", err, out, want)
	}
	if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the swap wrote the state file (%v)", err)
	}
}

// The switch signals only a process that is the session's supervisor: one
// that runs the supervisor's script, which holds its state file, as
// /bin/sh -c <script> aether-run-supervisor. Not process 1, which on Docker is
// the init that started it with the same arguments; not a shell that runs it
// as a child, whose own script has no trap for the signal; not a process that
// only names the state file. The process id file is a hint the command line
// confirms. /proc is a directory of the test's in the script run here, and
// kill a shell function.
func TestSwapSignalsOnlyAProcessThatIsTheSessionSupervisor(t *testing.T) {
	t.Parallel()
	for name, pidFile := range map[string]string{
		"no id file":                     "",
		"id 0":                           "0\n",
		"id 1":                           "1\n",
		"id of a process that is not it": "5\n",
		"id of an ended process":         "9\n",
		"id of a process with the state file line as an argument": "4\n",
		"id of a shell that runs it as a child":                   "3\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			proc, state, log := filepath.Join(dir, "proc"), filepath.Join(dir, "state"), filepath.Join(dir, "kills")
			supervisor := strings.Join(supervisorCommand(filepath.Join(dir, "next"), state, "", "", nil), "\x00") + "\x00"
			for pid, cmdline := range map[string]string{
				"1": "/sbin/docker-init\x00--\x00" + supervisor,
				"3": "/bin/sh\x00-c\x00\"$@\"; echo ended\x00aether-wrap\x00" + supervisor,
				"4": "grep\x00-F\x00state_file=" + shellquote.Quote(state) + "\x00",
				"5": "sleep\x003600\x00",
				"7": supervisor,
			} {
				if err := os.MkdirAll(filepath.Join(proc, pid), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(proc, pid, "cmdline"), []byte(cmdline), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if pidFile != "" {
				if err := os.WriteFile(state+".pid", []byte(pidFile), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			swap := strings.ReplaceAll(swapScript, "/proc/", proc+"/")
			if swap == swapScript {
				t.Fatal("the swap script does not read /proc/")
			}
			script := `kill() { printf '%s\n' "$*" >> "$KILL_LOG"; echo 'n1 started' > "$STATE"; }` + "\n" + swap
			lookup := exec.Command("/bin/sh", "-c", script, "aether-swap", "", "0", state, shellquote.Quote(state))
			lookup.Env = append(os.Environ(), "KILL_LOG="+log, "STATE="+state)
			if out, err := lookup.CombinedOutput(); err != nil {
				t.Fatalf("the lookup: %v: %q", err, out)
			}
			if _, err := os.Stat(log); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the lookup signalled a process (%v)", err)
			}
			if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the lookup wrote the state file (%v)", err)
			}
			cmd := exec.Command("/bin/sh", "-c", script, "aether-swap", "n1", "0", state, shellquote.Quote(state))
			cmd.Env = append(os.Environ(), "KILL_LOG="+log, "STATE="+state)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("the swap: %v: %q", err, out)
			}
			if kills, _ := os.ReadFile(log); string(kills) != "-ALRM 7\n" {
				t.Errorf("the swap ran kill %q, want only -ALRM 7", kills)
			}
		})
	}
}
