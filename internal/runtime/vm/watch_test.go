package vm

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// A machine lists that a session's agent exited although nobody there was
// asked to wait for it, and also after the session's next boot.
func TestAMachineListsAnAgentThatExitedByItself(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		host.WatchExits(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	for _, code := range []int{7, 9} {
		h.guest("run-a").procs[guest.MainID].exit(code)
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			state, err := host.State(t.Context(), "run-a")
			if err != nil {
				t.Fatal(err)
			}
			if state.Exited && state.ExitCode == code {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the machine lists %+v, want an exit with %d", state, code)
			}
		}
		if err := h.engine.start(t.Context(), "run-a"); err != nil {
			t.Fatal(err)
		}
	}
}
