package baretest

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// A process that took a line of input and exited has its input closed by
// then. Closing it again is no error, as with the helper of a real VM.
func TestInputOfAProcessThatExitedClosesAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := &Guest{procs: map[string]*process{}}
	t.Cleanup(g.kill)
	if err := g.Spawn(ctx, guest.ProcessSpec{ID: "p1", Argv: []string{"/bin/sh", "-c", "read word"}}); err != nil {
		t.Fatal(err)
	}
	p := g.Process("p1")
	if n, err := p.Write(ctx, []byte("typed\n")); err != nil || n != 6 {
		t.Fatalf("write = %d, %v", n, err)
	}
	if code, err := p.Wait(ctx); err != nil || code != 0 {
		t.Fatalf("the process ended with %d, %v", code, err)
	}
	if err := p.CloseStdin(ctx); err != nil {
		t.Errorf("close of the input of a process that exited: %v", err)
	}
	if _, err := p.Write(ctx, []byte("more\n")); err == nil {
		t.Error("a write to closed input was taken")
	}
}
