package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// The session supervisor's shell starts its child ignoring SIGINT and
// SIGQUIT. A command started through terminal-child ignores no signal.
func TestTerminalChildStartsACommandThatIgnoresNoSignal(t *testing.T) {
	if os.Getenv("CLOUDFIELD_TEST_TERMINAL_CHILD") != "" {
		os.Args = []string{"/opt/cloudfield/cloudfield-server", scheduler.TerminalChildCommand, "grep", "SigIgn", "/proc/self/status"}
		main()
		return
	}
	cmd := exec.Command("/bin/sh", "-c", `trap '' INT QUIT TTOU; exec "$0" '-test.run=^TestTerminalChildStartsACommandThatIgnoresNoSignal$'`, os.Args[0])
	cmd.Env = []string{"CLOUDFIELD_TEST_TERMINAL_CHILD=1", "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("terminal-child: %v\n%s", err, out)
	}
	if got := strings.Fields(string(out)); len(got) != 2 || strings.Trim(got[1], "0") != "" {
		t.Fatalf("signals the command ignores = %q, want none", out)
	}
}
