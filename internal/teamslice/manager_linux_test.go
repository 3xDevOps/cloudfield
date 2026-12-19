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

// lateEvents makes the cgroup.events of the slice at dir a pipe that says
// frozen only after delay: the read of a pipe waits for its writer. The
// function returned ends the writer and waits for it.
func lateEvents(t *testing.T, dir string, delay time.Duration) func() {
	t.Helper()
	events := filepath.Join(dir, "cgroup.events")
	if err := os.Remove(events); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(events, 0o644); err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() {
		pipe, err := os.OpenFile(events, os.O_WRONLY, 0)
		if err != nil {
			wrote <- err
			return
		}
		time.Sleep(delay)
		_, err = pipe.WriteString("populated 0\nfrozen 1\n")
		wrote <- errors.Join(err, pipe.Close())
	}()
	return func() {
		t.Helper()
		select {
		case err := <-wrote:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * delay):
			// Nobody read the pipe: a reader lets the writer go.
			reader, err := os.OpenFile(events, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				err = errors.Join(<-wrote, reader.Close())
			}
			t.Fatalf("the pipe's writer was still waiting for a reader: %v", err)
		}
	}
}

// The slice's state can take long to read. A reading that says frozen and
// comes back after the limit is not a freeze confirmed in time.
func TestFreezeRefusesAReadingThatComesLate(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	finish := lateEvents(t, dir, 2*m.confirm)
	err := m.Freeze(ctx, teamA)
	finish()
	if !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("Freeze = %v, want ErrNotFrozen", err)
	}
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q after an unconfirmed freeze", got)
	}
}

// When systemd uses up the limit the state is never read, and the test
// above must still end.
func TestLateEventsEndWithNoReader(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	finish := lateEvents(t, dir, 2*m.confirm)
	units.onStart = func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	}
	err := m.Freeze(ctx, teamA)
	finish()
	if !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("Freeze = %v, want ErrNotFrozen", err)
	}
}
