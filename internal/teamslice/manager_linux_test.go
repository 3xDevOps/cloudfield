package teamslice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The slice's state can take long to read. A reading that says frozen and
// comes back after the limit is not a freeze confirmed in time.
func TestFreezeRefusesAReadingThatComesLate(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	events := filepath.Join(dir, "cgroup.events")
	if err := os.Remove(events); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(events, 0o644); err != nil {
		t.Fatal(err)
	}
	// The read of a pipe waits for its writer, which answers late.
	wrote := make(chan error, 1)
	go func() {
		pipe, err := os.OpenFile(events, os.O_WRONLY, 0)
		if err != nil {
			wrote <- err
			return
		}
		time.Sleep(2 * m.confirm)
		_, err = pipe.WriteString("populated 0\nfrozen 1\n")
		wrote <- errors.Join(err, pipe.Close())
	}()
	err := m.Freeze(ctx, teamA)
	if werr := <-wrote; werr != nil {
		t.Fatal(werr)
	}
	if !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("Freeze = %v, want ErrNotFrozen", err)
	}
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q after an unconfirmed freeze", got)
	}
}
