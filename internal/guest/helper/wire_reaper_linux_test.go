package helper

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

const apartEnv = "CLOUDFIELD_HELPER_TEST_APART"

// apart runs the calling test, and the tests named in also after it, in a
// process of their own, and reports whether this is that process. A test
// that starts the helper's reaper needs it: the reaper never stops, and
// from its start collects every child of its process, so a later test
// that waits for a command of its own would find it gone.
func apart(t *testing.T, also ...string) bool {
	t.Helper()
	if os.Getenv(apartEnv) == t.Name() {
		return true
	}
	args := []string{"-test.run=^(" + strings.Join(append([]string{t.Name()}, also...), "|") + ")$", "-test.count=1"}
	if testing.Verbose() {
		args = append(args, "-test.v")
	}
	if deadline, ok := t.Deadline(); ok {
		args = append(args, "-test.timeout="+time.Until(deadline).String())
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), apartEnv+"="+t.Name())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // read to its end below
	cmd.Stdout, cmd.Stderr = w, w
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	// The exit is not asked for: when another test's reaper already runs
	// in this process, it has collected it. The output says how it went.
	_ = cmd.Wait()
	lines := strings.Split(string(out), "\n")
	passed := false
	for _, line := range lines {
		switch line {
		case "PASS":
			passed = true
		case "FAIL":
			t.Fatalf("in a process of its own:\n%s", out)
		}
	}
	if !passed {
		t.Fatalf("in a process of its own it did not finish:\n%s", out)
	}
	if testing.Verbose() {
		t.Logf("in a process of its own:\n%s", out)
	}
	return false
}

// The wire tests that start a helper leave the process that ran them with
// no reaper: a command a later test starts is still that test's to wait
// for, well after it has exited. This file's name keeps the test after
// them in that process.
func TestAfterTheWireTestsACommandIsItsOwnersToWaitFor(t *testing.T) {
	if !apart(t, "TestTheHelperAnswersTheWireMessages", "TestABareVMsHelperKeepsEveryProcessID") {
		return
	}
	exited := make(chan os.Signal, 1)
	signal.Notify(exited, syscall.SIGCHLD)
	defer signal.Stop(exited)
	cmd := exec.Command("git", "--version")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("git --version did not exit")
	}
	time.Sleep(500 * time.Millisecond)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the wait for git --version, after it exited: %v", err)
	}
}
