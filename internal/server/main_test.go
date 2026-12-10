package server

import (
	"os"
	"testing"
)

// Under go test the server binary staged into a session's sandbox is this
// test binary. The session's supervisor runs it as `report terminal` when
// its agent exits, which must not run the tests again inside the sandbox.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "report" {
		os.Exit(0)
	}
	os.Exit(m.Run())
}
