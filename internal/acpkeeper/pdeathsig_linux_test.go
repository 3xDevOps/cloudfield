package acpkeeper

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A keeper helper runs Serve or ServeTerm while goroutines that lock their
// OS thread and return end one thread after another.
func TestMain(m *testing.M) {
	if entry := os.Getenv("ACPKEEPER_TEST_ENTRY"); entry != "" {
		socket, argv := os.Args[1], os.Args[2:]
		go func() {
			for {
				done := make(chan struct{})
				go func() {
					defer close(done)
					runtime.LockOSThread()
				}()
				<-done
				time.Sleep(time.Millisecond)
			}
		}()
		// The main thread never ends, so the keeper runs off it.
		runtime.LockOSThread()
		code := make(chan int)
		go func() {
			if entry == "term" {
				code <- ServeTerm(socket, "", "", 80, 24, argv)
			}
			code <- Serve(socket, "", argv)
		}()
		os.Exit(<-code)
	}
	os.Exit(m.Run())
}

func TestEndedKeeperThreadsDoNotKillTheChild(t *testing.T) {
	for _, entry := range []string{"acp", "term"} {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			cmd := exec.Command(os.Args[0], filepath.Join(dir, "acp", "k", "sock"), "sh", "-c", `echo $$ >"$0"; exec sleep 60`, pidFile)
			cmd.Env = append(os.Environ(), "ACPKEEPER_TEST_ENTRY="+entry, "GOMAXPROCS=1")
			cmd.Stdin = strings.NewReader("token\n")
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			})
			if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
				t.Fatalf("keeper printed %q, %v", line, err)
			}
			var pid int
			for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
				raw, _ := os.ReadFile(pidFile)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				if pid == 0 && time.Now().After(deadline) {
					t.Fatal("the child never wrote its pid")
				}
			}
			time.Sleep(time.Second)
			if err := syscall.Kill(pid, 0); err != nil {
				t.Fatalf("the child died while the keeper ran: %v", err)
			}
			if cmd.ProcessState != nil {
				t.Fatal("the keeper exited")
			}
		})
	}
}

// hangUpKeptScript runs script under bash in a terminal keeper, with its pid
// file as $0 and args after, then hangs the keeper up, waits for bash to go
// and returns when it sent the hang-up.
func hangUpKeptScript(t *testing.T, script string, args ...string) time.Time {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	cmd := exec.Command(os.Args[0], append([]string{filepath.Join(dir, "acp", "k", "sock"), "bash", "-c", script, pidFile}, args...)...)
	cmd.Env = append(os.Environ(), "ACPKEEPER_TEST_ENTRY=term")
	cmd.Stdin = strings.NewReader("token\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("keeper printed %q, %v", line, err)
	}
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid == 0 && time.Now().After(deadline) {
			t.Fatal("the shell never wrote its pid")
		}
	}
	started := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for syscall.Kill(pid, 0) == nil {
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Fatalf("the shell still runs %s after the hang-up", elapsed)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return started
}

func TestTermKeeperRepeatsTheHangUpTheShellMissed(t *testing.T) {
	t.Parallel()
	elapsed := time.Since(hangUpKeptScript(t, `trap 'trap - HUP' HUP; trap '' TERM; echo $$ >"$0"; while :; do sleep 0.05; done`))
	if bound := firstHangUpRepeat + 5*time.Second; elapsed > bound {
		t.Fatalf("the shell ran %s after the hang-up, want the first repeated hang-up within %s", elapsed, bound)
	}
}

func TestTermKeeperWaitsBeforeTheFirstRepeat(t *testing.T) {
	t.Parallel()
	times := filepath.Join(t.TempDir(), "times")
	started := hangUpKeptScript(t, `trap 'echo $EPOCHREALTIME >>"$1"; n=$((n+1)); if [ $n -ge 2 ]; then trap - HUP; kill -HUP $$; fi' HUP; trap '' TERM; echo $$ >"$0"; while :; do sleep 0.05; done`, times)
	raw, err := os.ReadFile(times)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(raw))
	if len(lines) < 2 {
		t.Fatalf("hang-ups recorded: %q", lines)
	}
	second, err := strconv.ParseFloat(lines[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.UnixMicro(int64(second * 1e6)).Sub(started); got < firstHangUpRepeat {
		t.Fatalf("second hang-up %s after the hang-up, want no earlier than %s", got, firstHangUpRepeat)
	}
}

func TestKeeperReportsTheExitOfAnAdapterWhoseChildHoldsItsOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	cmd := exec.Command(os.Args[0], filepath.Join(dir, "acp", "k", "sock"), "sh", "-c", `sleep 60 & echo $! >"$0"; exit 3`, pidFile)
	cmd.Env = append(os.Environ(), "ACPKEEPER_TEST_ENTRY=acp")
	cmd.Stdin = strings.NewReader("token\n")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(adapterDrain + 10*time.Second):
		t.Fatal("the keeper never reported the adapter's exit")
	}
	if code := cmd.ProcessState.ExitCode(); code != 3 {
		t.Fatalf("keeper exit code = %d, want the adapter's 3", code)
	}
}
