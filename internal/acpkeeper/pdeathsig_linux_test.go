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

// shellCleanupWindow is how long a shell's exit work runs before a repeated
// hang-up may cut it short.
const shellCleanupWindow = 2 * time.Second

func TestTermKeeperRepeatsTheHangUpUntilTheShellExits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile, times := filepath.Join(dir, "pid"), filepath.Join(dir, "times")
	cmd := exec.Command(os.Args[0], filepath.Join(dir, "acp", "k", "sock"), "bash", "-c", `n=0; trap 'echo $EPOCHREALTIME >>"$1"; n=$((n+1)); if [ $n -ge 3 ]; then trap - HUP; kill -HUP $$; fi' HUP; trap '' TERM; echo $$ >"$0"; while :; do sleep 0.05; done`, pidFile, times)
	cmd.Env = append(os.Environ(), "ACPKEEPER_TEST_ENTRY=term")
	cmd.Stdin = strings.NewReader("token\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	if line, readErr := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("keeper printed %q, %v", line, readErr)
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
	if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for watchdog := time.Now().Add(time.Minute); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(watchdog) {
			t.Fatal("the shell still runs a minute after the hang-up")
		}
	}
	raw, err := os.ReadFile(times)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(raw))
	if len(lines) < 3 {
		t.Fatalf("hang-ups recorded: %q, want at least 3", lines)
	}
	second, err := strconv.ParseFloat(lines[1], 64)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.UnixMicro(int64(second * 1e6)).Sub(started); got < shellCleanupWindow {
		t.Fatalf("second hang-up %s after the hang-up, want no earlier than %s", got, shellCleanupWindow)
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
