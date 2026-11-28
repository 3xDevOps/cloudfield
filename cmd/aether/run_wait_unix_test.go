//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An interrupt while the launch waits cancels it on the server, and the
// command ends as one interrupted with nothing started.
func TestInterruptCancelsAWaitingLaunch(t *testing.T) {
	launched := make(chan struct{}, 8)
	launch := &fakeReply{byParams: func(json.RawMessage) any {
		launched <- struct{}{}
		return protocol.RunLaunchResult{Waiting: &protocol.LaunchWaiting{ID: "run-w", Refusal: "no room"}}
	}}
	cancelled := &fakeReply{result: protocol.LaunchWaiting{ID: "run-w", State: "cancelled"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunLaunch: launch, protocol.MethodLaunchWaitingCancel: cancelled})
	go func() {
		<-launched
		// launchWaiting is in its wait between two asks by now or soon.
		time.Sleep(50 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	var said strings.Builder
	_, err := launchWaiting(c, protocol.RunLaunchParams{Task: "wait", Wait: true}, &said, time.Hour, "aether session -- wait")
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
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	var said strings.Builder
	params := protocol.RunLaunchParams{Harness: "claude", WorkspaceID: "ws_1", Task: "wait", IdempotencyKey: "k-w", Wait: true}
	_, err := launchWaiting(c, params, &said, time.Hour, "aether session -- wait")
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("an interrupt before the answer = %v, want the command interrupted", err)
	}
	var status *exitStatusError
	if exit := launchError(err, params, false); !errors.As(exit, &status) || status.code != 130 ||
		!strings.Contains(exit.Error(), "cancel it with Ctrl-C while it waits for room") || !strings.Contains(exit.Error(), "--idempotency-key k-w") {
		t.Fatalf("exit = %v, want status 130 and the command that follows the launch", exit)
	}
}
