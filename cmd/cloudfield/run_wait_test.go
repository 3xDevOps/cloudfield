package main

import (
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A launch the server keeps for want of room is asked after until its
// session exists, and the refusal is said once each time it changes.
func TestLaunchWaitsForRoomAndSaysWhy(t *testing.T) {
	answers := []protocol.RunLaunchResult{
		{Waiting: &protocol.LaunchWaiting{ID: "run-w", ExpiresAt: "2026-11-29T00:00:00Z", Refusal: "scheduler: insufficient host memory headroom: 1 available bytes"}},
		{Waiting: &protocol.LaunchWaiting{ID: "run-w", ExpiresAt: "2026-11-29T00:00:00Z", Refusal: "scheduler: insufficient host memory headroom: 1 available bytes"}},
		{Waiting: &protocol.LaunchWaiting{ID: "run-w", ExpiresAt: "2026-11-29T00:00:00Z", Refusal: "scheduler: insufficient host memory headroom: 2 available bytes"}},
		{Waiting: &protocol.LaunchWaiting{ID: "run-w", ExpiresAt: "2026-11-29T00:00:00Z", Refusal: "scheduler: insufficient disk space: 3 available bytes"}},
		// Its session exists and is not provisioned yet: not the answer.
		{Run: protocol.Run{ID: "run-w", Status: "provisioning"}, Replayed: true},
		{Run: protocol.Run{ID: "run-w", Status: "running"}, Replayed: true},
	}
	calls := 0
	launch := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.RunLaunchParams
		if err := json.Unmarshal(raw, &p); err != nil || !p.Wait || p.IdempotencyKey != "k-w" {
			t.Errorf("run.launch params = %s, want the same key and wait each time", raw)
		}
		calls++
		return answers[calls-1]
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch})
	var said strings.Builder
	res, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-w", Wait: true}, &said, time.Millisecond, "cloudfield session --idempotency-key k-w -- wait")
	if err != nil || res.Run.ID != "run-w" || res.Run.Status != "running" || res.Replayed || calls != 6 {
		t.Fatalf("launchWaiting = %+v, %v after %d calls; want the running session, as this command's own launch, after six", res, err, calls)
	}
	if got := strings.Count(said.String(), "waiting for room on the server"); got != 2 ||
		!strings.Contains(said.String(), "1 available bytes") || !strings.Contains(said.String(), "insufficient disk space: 3 available bytes") || !strings.Contains(said.String(), "launch run-w, until 2026-11-29T00:00:00Z") {
		t.Fatalf("said %d times, want once for each kind of refusal:\n%s", got, said.String())
	}
}

// A session that started after the wait and failed is an error, not a
// session line and exit 0.
func TestAWaitedLaunchThatFailsIsAnError(t *testing.T) {
	answers := []protocol.RunLaunchResult{
		{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}},
		{Run: protocol.Run{ID: "run-w", Status: "failed", Reason: "image pull failed"}, Replayed: true},
	}
	calls := 0
	launch := &fakeReply{byParams: func(json.RawMessage) any { calls++; return answers[calls-1] }}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch})
	var said strings.Builder
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, &said, time.Millisecond, "cloudfield session -- wait")
	if err == nil || !strings.Contains(err.Error(), "run-w") || !strings.Contains(err.Error(), "ended failed: image pull failed") {
		t.Fatalf("a waited launch that failed = %v, want an error naming the session and why", err)
	}
}

// When asking after a waiting launch fails, the command says the launch may
// still be waiting and how to follow or cancel it.
func TestALostWaitSaysHowToFollowTheLaunch(t *testing.T) {
	calls := 0
	launch := &fakeReply{byParams: func(json.RawMessage) any {
		calls++
		return protocol.RunLaunchResult{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}}
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch})
	go func() {
		for launch.params() == nil {
			time.Sleep(time.Millisecond)
		}
		launch.mu.Lock()
		launch.err = &protocol.Error{Code: protocol.CodeInternal, Message: "store: database is locked"}
		launch.mu.Unlock()
	}()
	var said strings.Builder
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, &said, 20*time.Millisecond, "cloudfield session --idempotency-key k -- wait")
	if err == nil || !strings.Contains(err.Error(), "database is locked") || !strings.Contains(err.Error(), "the launch may still be waiting") || !strings.Contains(err.Error(), "cloudfield session --idempotency-key k -- wait") {
		t.Fatalf("a failed look at a waiting launch = %v, want the error, that it may still wait, and the command to follow it", err)
	}
}

// An interrupt while the launch waits cancels it on the server, and the
// command ends as one interrupted with nothing started.
func TestInterruptCancelsAWaitingLaunch(t *testing.T) {
	skipWithoutSelfInterrupt(t)
	launch := &fakeReply{byParams: func(json.RawMessage) any {
		return protocol.RunLaunchResult{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}}
	}}
	cancelled := &fakeReply{result: protocol.LaunchWaiting{ID: "run-w", State: "cancelled"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch, protocol.MethodLaunchWaitingCancel: cancelled})
	// The wait line is printed once the command knows the launch waits:
	// only then does an interrupt cancel it.
	said := make(firstWrite)
	go func() {
		<-said
		interruptSelf(t)
	}()
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, said, time.Hour, "cloudfield session -- wait")
	var ended *errWaitEnded
	if !errors.As(err, &ended) || !strings.Contains(err.Error(), "run-w") || !strings.Contains(err.Error(), "nothing started") {
		t.Fatalf("an interrupted wait = %v, want the launch cancelled", err)
	}
	if !strings.Contains(string(cancelled.params()), `"run-w"`) {
		t.Fatalf("launch.waiting.cancel params = %s, want the waiting launch", cancelled.params())
	}
	var status *exitStatusError
	if exit := launchError(err, protocol.RunLaunchParams{}, false); !errors.As(exit, &status) || status.code != 130 {
		t.Fatalf("exit of a cancelled wait = %v, want status 130", exit)
	}
}

// Before the server's first answer the session may be provisioning, so an
// interrupt ends the command at once, as it does for a launch that never
// waits, and names the command that follows or cancels the launch.
func TestInterruptBeforeTheAnswerEndsAtOnce(t *testing.T) {
	skipWithoutSelfInterrupt(t)
	asked, answer := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(answer) })
	launch := &fakeReply{byParams: func(json.RawMessage) any {
		close(asked)
		<-answer
		return protocol.RunLaunchResult{}
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch})
	go func() {
		<-asked
		interruptSelf(t)
	}()
	var said strings.Builder
	params := protocol.RunLaunchParams{Harness: "claude", WorkspaceID: "ws_1", Task: "wait", IdempotencyKey: "k-w", Wait: true}
	_, err := launchWaiting(c, params, &said, time.Hour, "cloudfield session -- wait")
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("an interrupt before the answer = %v, want the command interrupted", err)
	}
	var status *exitStatusError
	if exit := launchError(err, params, false); !errors.As(exit, &status) || status.code != 130 ||
		!strings.Contains(exit.Error(), "cancel it with Ctrl-C while it waits for room") || !strings.Contains(exit.Error(), "--idempotency-key k-w") {
		t.Fatalf("exit = %v, want status 130 and the command that follows the launch", exit)
	}
}

// A process cannot send itself os.Interrupt on Windows, so the tests that
// interrupt this one skip there. The command's own handling is the same
// code on every system: Ctrl-C arrives as os.Interrupt through
// signal.Notify.
func skipWithoutSelfInterrupt(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself os.Interrupt on Windows")
	}
}

func interruptSelf(t *testing.T) {
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Error(err)
		return
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Error(err)
	}
}

// firstWrite is a writer that says when it was first written to.
type firstWrite chan struct{}

func (w firstWrite) Write(p []byte) (int, error) {
	select {
	case <-w:
	default:
		close(w)
	}
	return len(p), nil
}

// A cancel the server refuses leaves the launch waiting: the command says
// so and still names the command that follows it.
func TestARefusedCancelSaysHowToFollowTheLaunch(t *testing.T) {
	skipWithoutSelfInterrupt(t)
	launch := &fakeReply{result: protocol.RunLaunchResult{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}}}
	refused := &fakeReply{err: &protocol.Error{Code: protocol.CodeInternal, Message: "store: database is locked"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch, protocol.MethodLaunchWaitingCancel: refused})
	said := make(firstWrite)
	go func() {
		<-said
		interruptSelf(t)
	}()
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, said, time.Hour, "cloudfield session --idempotency-key k -- wait")
	var status *exitStatusError
	if exit := launchError(err, protocol.RunLaunchParams{Wait: true}, false); !errors.As(exit, &status) || status.code != 130 ||
		!strings.Contains(exit.Error(), "database is locked") || !strings.Contains(exit.Error(), "may still be waiting") || !strings.Contains(exit.Error(), "cloudfield session --idempotency-key k -- wait") {
		t.Fatalf("an interrupt whose cancel was refused = %v, want status 130, the error, and the command that follows the launch", exit)
	}
}

// A launch that did not ask to wait is not said to be waiting when it is
// interrupted.
func TestAnInterruptedLaunchThatDoesNotWaitIsNotSaidToWait(t *testing.T) {
	params := protocol.RunLaunchParams{Harness: "claude", WorkspaceID: "ws_1", Task: "now", IdempotencyKey: "k-1"}
	if exit := launchError(errInterrupted, params, false); strings.Contains(exit.Error(), "waits for room") || !strings.Contains(exit.Error(), "--no-wait --idempotency-key k-1") {
		t.Fatalf("an interrupted launch that does not wait = %v, want no word of waiting and its own retry", exit)
	}
	params.Wait = true
	if exit := launchError(errInterrupted, params, false); !strings.Contains(exit.Error(), "waits for room") {
		t.Fatalf("an interrupted launch that may wait = %v, want it to say the launch may be waiting", exit)
	}
}

// A launch that started before the cancel reached the server is a session:
// the command names it and how to stop it, and does not say it still waits.
func TestACancelThatMeetsAStartedLaunchNamesTheSession(t *testing.T) {
	skipWithoutSelfInterrupt(t)
	launch := &fakeReply{result: protocol.RunLaunchResult{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}}}
	started := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidState, Message: "launch.waiting.cancel: launch run-w has started; stop session run-w instead"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch, protocol.MethodLaunchWaitingCancel: started})
	said := make(firstWrite)
	go func() {
		<-said
		interruptSelf(t)
	}()
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, said, time.Hour, "cloudfield session -- wait")
	var ended *errWaitEnded
	if !errors.As(err, &ended) || ended.code != 130 || !strings.Contains(err.Error(), named("session run-w has started: cloudfield kill run-w")) || strings.Contains(err.Error(), "may still be waiting") {
		t.Fatalf("a cancel that met a started launch = %v, want the session and how to stop it", err)
	}
}
