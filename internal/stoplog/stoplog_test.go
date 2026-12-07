package stoplog

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func TestStepNamesASlowStepWhileItStillRuns(t *testing.T) {
	var logged lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	failed := errors.New("failed")
	if err := Step("fast", "nothing", func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("Step returned %v, want the step's error", err)
	}
	if got := logged.String(); !strings.Contains(got, `level=INFO msg="stop: step done" step=fast took=`) {
		t.Fatalf("a fast step logged %q", got)
	}
	logged.Reset()

	_ = Step("slow", "the guest", func() error {
		time.Sleep(Slow + 200*time.Millisecond)
		if got := logged.String(); !strings.Contains(got, `level=WARN msg="stop: still in a step" step=slow waits_on="the guest"`) {
			t.Errorf("a step still running after %s logged %q", Slow, got)
		}
		return nil
	})
	if got := logged.String(); !strings.Contains(got, `level=WARN msg="stop: slow step done" step=slow took=3.`) {
		t.Fatalf("a slow step logged %q when it ended", got)
	}
}
