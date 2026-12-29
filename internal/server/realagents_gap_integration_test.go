//go:build integration

package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The #2120 gap counts only OpenCode 2's refusal of a turn on one of
// OpenCode's own models; any other error in the logs still fails the case.
func TestOpenCodeFirstModelRefusalsMatchOnlyThatError(t *testing.T) {
	for _, tc := range []struct {
		name, log string
		want      int
	}{
		{name: "the gap", log: `level=ERROR message="Failed to drain Session" cause="SessionRunnerModel.ModelUnavailableError: Model unavailable: opencode/subq-savant-1.4-free"`, want: 1},
		{name: "the configured provider's model unavailable", log: `cause="SessionRunnerModel.ModelUnavailableError: Model unavailable: anthropic/mock-model"`},
		{name: "a connection error", log: `error="Cannot connect to API: ECONNREFUSED"`},
		{name: "the mailbox helper failing", log: `[cloudfield mailbox] Command failed: /usr/local/bin/cloudfield-internal hook opencode context`},
		{name: "no log"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.log != "" {
				dir := filepath.Join(home, ".local", "share", "opencode", "log")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "opencode.log"), []byte(tc.log+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := openCodeFirstModelRefusals(home); got != tc.want {
				t.Fatalf("openCodeFirstModelRefusals = %d, want %d", got, tc.want)
			}
		})
	}
	if got := openCodeFirstModelRefusals(""); got != 0 {
		t.Fatalf("with no home: %d, want 0", got)
	}
}

// The #2097 and #2092 gaps excuse only a session that is still live and
// working; an agent that exited, failed or parked still fails the case.
func TestOpenCode1GapsExcuseOnlyALiveWorkingSession(t *testing.T) {
	run := func(status domain.RunStatus, activity domain.RunActivity) protocol.Run {
		return protocol.Run{Status: string(status), Activity: string(activity)}
	}
	for _, tc := range []struct {
		name      string
		run       protocol.Run
		compacted bool
		finished  bool
		starting  bool
		stopped   bool
	}{
		{name: "running and working after compacting", run: run(domain.RunRunning, domain.ActivityWorking), compacted: true, starting: true, stopped: true},
		{name: "the model got the turn's final request but the run never settled", run: run(domain.RunRunning, domain.ActivityWorking), compacted: true, finished: true, starting: true},
		{name: "running and working, never compacted", run: run(domain.RunRunning, domain.ActivityWorking), starting: true},
		{name: "the agent exited", run: run(domain.RunCompleted, ""), compacted: true},
		{name: "the agent crashed", run: run(domain.RunFailed, ""), compacted: true},
		{name: "parked after a failed turn", run: run(domain.RunNeedsAttention, domain.ActivityFailed), compacted: true},
		{name: "parked waiting", run: run(domain.RunNeedsAttention, domain.ActivityWaiting), compacted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stillStarting(tc.run); got != tc.starting {
				t.Errorf("stillStarting = %v, want %v", got, tc.starting)
			}
			if got := stoppedAfterCompacting(tc.run, tc.compacted, tc.finished); got != tc.stopped {
				t.Errorf("stoppedAfterCompacting = %v, want %v", got, tc.stopped)
			}
		})
	}
}

// The suite's wakes all come from one sender, more than its send burst. A
// refusal by that limit is waited out at the rate it states; any other
// failure, including another conflict or another limit, still fails the
// send at once.
func TestSendRateWaitTakesOnlyTheSendLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want time.Duration
	}{
		{name: "the send limit", err: &protocol.Error{Code: protocol.CodeConflict, Message: "coord.send: rate limit exceeded (burst 5, 1 message per 5s)"}, want: 5 * time.Second},
		{name: "the inbox limit", err: &protocol.Error{Code: protocol.CodeConflict, Message: "coord.inbox: rate limit exceeded (burst 5, 1 read per 2s)"}},
		{name: "another conflict", err: &protocol.Error{Code: protocol.CodeConflict, Message: "coord.send: idempotency key reused with different params"}},
		{name: "another code", err: &protocol.Error{Code: protocol.CodeUnavailable, Message: "coord.send: rate limit exceeded (burst 5, 1 message per 5s)"}},
		{name: "a local error", err: errors.New("rate limit exceeded (burst 5, 1 message per 5s)")},
		{name: "no error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sendRateWait(tc.err); got != tc.want {
				t.Fatalf("sendRateWait = %s, want %s", got, tc.want)
			}
		})
	}
}
