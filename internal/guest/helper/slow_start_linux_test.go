package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// A process whose working directory holds a FIFO named startGate starts as
// one does in a guest short of CPU or still loading its memory: its helper
// binary runs, leaves startHeld with its PID beside the FIFO and gets no
// further until the test opens the FIFO.
const (
	startGate = "start-gate"
	startHeld = "start-held"
)

func holdSlowStart(dir string) {
	gate := filepath.Join(dir, startGate)
	if _, err := os.Lstat(gate); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, startHeld), []byte(strconv.Itoa(os.Getpid())), 0o600)
	if f, err := os.Open(gate); err == nil {
		_ = f.Close()
	}
}

// slowStart spawns a process named id that writes the file ran in its
// working directory, and returns that directory, the spawn's result and a
// function that lets the held start go on. It returns once the start is
// held.
func slowStart(t *testing.T, client *guest.Client, id string) (dir string, spawned <-chan error, release func()) {
	t.Helper()
	dir = t.TempDir()
	gate := filepath.Join(dir, startGate)
	if err := unix.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := client.Spawn(testContext(t), guest.ProcessSpec{
			ID: id, User: self, Dir: dir, Argv: []string{"touch", "ran"}, Env: []string{"PATH=" + os.Getenv("PATH")},
		})
		result <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, startHeld)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slow start never began")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return dir, result, func() {
		// Opening both ends never waits for the other.
		f, err := os.OpenFile(gate, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
	}
}

// One start that takes its time must not hold up every other process of the
// VM: a wake starts several, and each one behind a slow start ran into the
// start limit too.
func TestASlowStartHoldsUpNoOtherProcess(t *testing.T) {
	_, client := startHelper(t)
	slowID := commandID(t, "slow")
	_, slow, release := slowStart(t, client, slowID)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	fast, err := client.Spawn(ctx, guest.ProcessSpec{ID: commandID(t, "fast"), User: self, Argv: []string{"true"}, Env: []string{"PATH=" + os.Getenv("PATH")}})
	if err != nil {
		t.Fatalf("a process started while another's start was slow: %v", err)
	}
	if code, err := fast.Wait(ctx); err != nil || code != 0 {
		t.Fatalf("the process started beside the slow one exited %d, %v", code, err)
	}
	freeze, cancelFreeze := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelFreeze()
	if err := testProcs.refuseSessionSpawns(freeze); err == nil {
		t.Fatal("the session could freeze while one of its processes was still starting, which would never run")
	}

	release()
	if err := <-slow; err != nil {
		t.Fatalf("the slow start, once it went on: %v", err)
	}
	if code, err := client.Process(slowID).Wait(testContext(t)); err != nil || code != 0 {
		t.Fatalf("the slowly started process exited %d, %v", code, err)
	}
}

// A start the helper gives up on says so apart from a program that cannot
// run, and nothing of the program runs later.
func TestAStartGivenUpOnTimesOut(t *testing.T) {
	limit := startupTimeout
	startupTimeout = 300 * time.Millisecond
	t.Cleanup(func() { startupTimeout = limit })
	_, client := startHelper(t)
	dir, slow, release := slowStart(t, client, commandID(t, "slow"))

	err := <-slow
	var start *guest.StartError
	if !errors.As(err, &start) || !start.TimedOut || start.Code != 126 {
		t.Fatalf("a start past the limit = %v (%+v), want a start error that timed out", err, start)
	}
	release()
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("the program the helper gave up on ran later")
	}

	var missing *guest.StartError
	if _, err := client.Spawn(testContext(t), guest.ProcessSpec{ID: commandID(t, "missing"), User: self, Argv: []string{"/no/such/program"}}); !errors.As(err, &missing) || missing.TimedOut {
		t.Fatalf("a missing program = %v, want a start error that did not time out", err)
	}
}
