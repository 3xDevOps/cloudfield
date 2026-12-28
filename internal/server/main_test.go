package server

import (
	"fmt"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// Under go test the server binary staged into a session's sandbox is this
// test binary. The session's supervisor starts every child through it as
// `terminal-child`, and runs it as `report terminal` when its agent exits:
// neither may run the tests again inside the sandbox.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == scheduler.TerminalChildCommand {
		fmt.Fprintln(os.Stderr, scheduler.TerminalChild(os.Args[2:]))
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "report" {
		os.Exit(0)
	}
	os.Exit(m.Run())
}
