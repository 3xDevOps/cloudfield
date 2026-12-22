package contain

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &out
}

func indexPast() {
	var items []int
	_ = items[len(items)]
}

func TestRunLogsAFailureAndTellsItsOwner(t *testing.T) {
	log := logged(t)
	var mu sync.Mutex
	var told []error
	fail := func() {
		Run("count items", "run-1", func() {
			mu.Lock()
			defer mu.Unlock()
			indexPast()
		}, func(err error) {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, err)
		})
	}
	fail()
	if len(told) != 1 || !strings.Contains(told[0].Error(), "index out of range") {
		t.Fatalf("told %v, want the failure once", told)
	}
	for _, want := range []string{"level=ERROR", `work="count items"`, "id=run-1", "index out of range", "contain.indexPast"} {
		if n := strings.Count(log.String(), want); n == 0 {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if n := strings.Count(log.String(), "level=ERROR"); n != 1 {
		t.Errorf("logged %d times, want 1", n)
	}
	fail()
	if n := strings.Count(log.String(), "level=ERROR"); n != 2 || len(told) != 2 {
		t.Errorf("after a second failure: logged %d and told %d times, want 2 and 2", n, len(told))
	}
}

func TestRunLeavesWorkThatSucceedsAlone(t *testing.T) {
	log := logged(t)
	ran := 0
	Run("count items", "run-1", func() { ran++ }, func(err error) { t.Errorf("told %v", err) })
	if ran != 1 || log.Len() != 0 {
		t.Fatalf("ran %d times and logged %q", ran, log)
	}
}

func TestRunContainsItsOwnersFailure(t *testing.T) {
	log := logged(t)
	Run("count items", "run-1", func() { indexPast() }, func(error) { indexPast() })
	if n := strings.Count(log.String(), "level=ERROR"); n != 2 {
		t.Fatalf("logged %d times, want 2:\n%s", n, log)
	}
}

func TestGoexitPassesThrough(t *testing.T) {
	log := logged(t)
	done := make(chan bool, 1)
	go func() {
		returned := false
		defer func() { done <- returned }()
		Run("count items", "run-1", runtime.Goexit, func(err error) { t.Errorf("told %v", err) })
		returned = true
	}()
	if <-done || log.Len() != 0 {
		t.Fatalf("Run returned after Goexit, or logged %q", log)
	}
}

func TestAbortHandlerPassesThrough(t *testing.T) {
	log := logged(t)
	defer func() {
		if value := recover(); value != http.ErrAbortHandler || log.Len() != 0 {
			t.Fatalf("passed on %v and logged %q", value, log)
		}
	}()
	Run("count items", "run-1", func() { panic(http.ErrAbortHandler) }, nil)
}

func TestAFailureLeavesAGuardedLockFree(t *testing.T) {
	log := logged(t)
	var mu sync.Mutex
	defer Guard(&mu)()
	told := false
	Run("count items", "run-1", func() {
		mu.Lock()
		defer mu.Unlock()
		indexPast()
	}, func(error) { told = mu.TryLock() })
	if !told {
		t.Fatalf("the owner did not find the lock free:\n%s", log)
	}
}

func TestAGuardedLockLeftLockedEndsTheProcess(t *testing.T) {
	if os.Getenv("CONTAIN_LEAVE_LOCKED") != "" {
		freeWithin = 10 * time.Millisecond
		var mu sync.Mutex
		Guard(&mu)
		Run("count items", "run-1", func() {
			mu.Lock()
			indexPast()
		}, func(error) { t.Error("told of the failure") })
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAGuardedLockLeftLockedEndsTheProcess$")
	cmd.Env = append(os.Environ(), "CONTAIN_LEAVE_LOCKED=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "count items left a lock every session needs locked: runtime error: index out of range") {
		t.Fatalf("err = %v, output:\n%s", err, out)
	}
}

func TestCallReturnsTheErrorOrTheFailure(t *testing.T) {
	logged(t)
	want := errors.New("not found")
	if err := Call("count items", "run-1", func() error { return want }); err != want {
		t.Errorf("err = %v, want %v", err, want)
	}
	if err := Call("count items", "run-1", func() error { return nil }); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
	var failure runtime.Error
	if err := Call("count items", "run-1", func() error { indexPast(); return nil }); !errors.As(err, &failure) {
		t.Errorf("err = %v, want the run-time error", err)
	}
	if err := Call("count items", "run-1", func() error { panic("no items") }); err == nil || err.Error() != "no items" {
		t.Errorf("err = %v, want no items", err)
	}
}
