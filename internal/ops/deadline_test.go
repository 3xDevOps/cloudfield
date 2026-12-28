package ops

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// stuck makes calls of method ignore their context until release, as a
// server call that does not watch its deadline does, and counts them.
func stuck(f *fakeServer, method string, release <-chan struct{}, calls *atomic.Int32, saw func(context.Context)) Call {
	return func(ctx context.Context, m string, params, out any) error {
		if m == method {
			calls.Add(1)
			<-release
			if saw != nil {
				saw(ctx)
			}
		}
		return f.call(ctx, m, params, out)
	}
}

func fails(err error) func(json.RawMessage) (any, error) {
	return func(json.RawMessage) (any, error) { return nil, err }
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
	}
}

func shorten(t *testing.T, d *time.Duration, to time.Duration) {
	t.Helper()
	was := *d
	*d = to
	t.Cleanup(func() { *d = was })
}

// A message whose delivery takes long, as one to a session that has to wake,
// is answered accepted with its key instead of running into the client's
// timeout. The delivery goes on, on a context the tool's deadline does not
// cancel; a repeat joins it instead of sending again; and the read by key
// says it is still being delivered, then what became of it.
func TestMessageStillBeingDeliveredAnswersAccepted(t *testing.T) {
	shorten(t, &messageWait, 50*time.Millisecond)
	shorten(t, &toolTimeout, time.Second)
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://cloudfield.example", Member: protocol.Member{ID: "mem-slow"}})
	f.answers[protocol.MethodRunInject] = returns(protocol.RunRoomPostResult{Message: protocol.RoomMessage{State: protocol.RoomMessageSent, Kind: protocol.RoomMessageSteerRequest}})
	f.answers[protocol.MethodRunRoomList] = returns(protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{}, ByKey: true})
	release := make(chan struct{})
	var injects atomic.Int32
	live := make(chan bool, 1)
	cs := callSession(t, stuck(f, protocol.MethodRunInject, release, &injects, func(ctx context.Context) {
		_, bounded := ctx.Deadline()
		live <- ctx.Err() == nil && bounded
	}), ScopeWrite)

	args := map[string]any{"run_id": "run-1", "message": "wake up", "idempotency_key": "k-slow"}
	for range 2 {
		text, out := run(t, cs, "cloudfield_message_session", args)
		if out["state"] != "accepted" || out["write"] != writePending || out["idempotency_key"] != "k-slow" ||
			!strings.Contains(text, "cloudfield_get_session with run_id and idempotency_key k-slow") || !strings.Contains(text, "do not send it again") {
			t.Fatalf("a message still being delivered = %q %v, want accepted with the key and the read", text, out)
		}
	}
	if n := injects.Load(); n != 1 {
		t.Fatalf("%d run.inject calls for one key while its delivery runs, want 1", n)
	}
	text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1", "idempotency_key": "k-slow"})
	if m := out["message"].(map[string]any); m["state"] != "accepted" || m["write"] != writePending || !strings.Contains(text, "still being delivered") {
		t.Fatalf("the read by key during the delivery = %q %v, want accepted", text, out)
	}
	// Past the tool's deadline the delivery still has a live context.
	time.Sleep(2 * toolTimeout)
	close(release)
	if !<-live {
		t.Fatal("the delivery ran on a cancelled context or one with no bound")
	}
	waitUntil(t, func() bool { running, _ := delivering(deliveryID("mem-slow", "run-1", "k-slow")); return !running })
	messageWait = 10 * time.Second
	if _, out := run(t, cs, "cloudfield_message_session", args); out["state"] != "sent" || out["write"] != writeDone {
		t.Fatalf("the same call after the delivery ended = %v, want the stored message", out)
	}
}

// A delivery that ends in an error before the server stored the message has
// no stored state. The read by key says it was not sent, with the error.
func TestAcceptedMessageThatFailedUnstoredIsNotSent(t *testing.T) {
	shorten(t, &messageWait, 50*time.Millisecond)
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: "https://cloudfield.example", Member: protocol.Member{ID: "mem-fail"}})
	f.answers[protocol.MethodRunInject] = fails(&protocol.Error{Code: protocol.CodeInvalidState, Message: "wake the session: " + injection})
	f.answers[protocol.MethodRunRoomList] = returns(protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{}, ByKey: true})
	release := make(chan struct{})
	var injects atomic.Int32
	cs := callSession(t, stuck(f, protocol.MethodRunInject, release, &injects, nil), ScopeWrite)
	if _, out := run(t, cs, "cloudfield_message_session", map[string]any{"run_id": "run-1", "message": "wake up", "idempotency_key": "k-fail"}); out["state"] != "accepted" {
		t.Fatalf("a slow message = %v, want accepted", out)
	}
	close(release)
	waitUntil(t, func() bool { running, _ := delivering(deliveryID("mem-fail", "run-1", "k-fail")); return !running })
	text, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1", "idempotency_key": "k-fail"})
	failure, _ := out["untrusted"].(map[string]any)["failure"].(map[string]any)
	if m := out["message"].(map[string]any); m["state"] != noMessage || !strings.Contains(text, "so that call sent nothing") || strings.Contains(text, injection) ||
		!strings.Contains(failure["message"].(string), injection) {
		t.Fatalf("the read by key after a delivery that stored nothing = %q %v, want not sent with the error under untrusted", text, out)
	}
}

// A server call that ignores its context kept a tool from answering at its
// deadline, and the client gave up with nothing said. Every tool answers by
// its deadline and says what the caller can rely on.
func TestToolAnswersByItsDeadline(t *testing.T) {
	shorten(t, &toolTimeout, 50*time.Millisecond)
	shorten(t, &answerGrace, 50*time.Millisecond)
	for _, tc := range []struct {
		tool, stuckOn string
		args          map[string]any
		want          string
	}{
		{"cloudfield_list_workspaces", protocol.MethodWorkspaceList, nil, "it changed nothing, so call it again shortly"},
		{"cloudfield_pause_session", protocol.MethodRunPause, map[string]any{"run_id": "run-1"}, "check before calling it again: cloudfield_get_session shows a session's state"},
		{"cloudfield_message_session", protocol.MethodServerInfo, map[string]any{"run_id": "run-1", "message": "hi", "idempotency_key": "k-late"}, "repeat the call with idempotency_key k-late, which does it at most once"},
	} {
		f := newFake(t)
		f.answers[protocol.MethodRunPause] = returns(struct{}{})
		// The released call ends at once, so that it reads none of the limits
		// this test shortens after the test has put them back.
		if tc.stuckOn == protocol.MethodServerInfo {
			f.answers[protocol.MethodServerInfo] = fails(&protocol.Error{Code: protocol.CodeUnavailable, Message: "too late"})
		}
		release := make(chan struct{})
		var calls atomic.Int32
		cs := callSession(t, stuck(f, tc.stuckOn, release, &calls, nil), ScopeWrite)
		started := time.Now()
		text, _, failed := try(t, cs, tc.tool, tc.args)
		took := time.Since(started)
		close(release)
		if !failed || !strings.Contains(text, tc.tool+" was not answered in time") || !strings.Contains(text, tc.want) {
			t.Fatalf("%s whose server call ignores its deadline = %q (failed %v), want %q", tc.tool, text, failed, tc.want)
		}
		if took > 5*time.Second {
			t.Fatalf("%s answered after %s, want it at its deadline", tc.tool, took)
		}
	}
}

// cloudfield_get_session waited for the pull request lookup, which runs gh
// inside the session for up to two minutes. Its slow reads have a limit of
// their own and the session is answered without them.
func TestGetSessionAnswersWithoutItsSlowParts(t *testing.T) {
	shorten(t, &slowLimit, 50*time.Millisecond)
	f := newFake(t)
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	cs := callSession(t, stuck(f, protocol.MethodRunPRStatus, release, &calls, nil))
	started := time.Now()
	_, out := run(t, cs, "cloudfield_get_session", map[string]any{"run_id": "run-1"})
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("cloudfield_get_session answered after %s, want it without the stuck pull request lookup", took)
	}
	if out["run"] == nil || out["pr_error"] != "run.pr.status was not answered in 50ms" {
		t.Fatalf("cloudfield_get_session with a stuck pull request lookup = %v, want the session and pr_error", out)
	}
}
