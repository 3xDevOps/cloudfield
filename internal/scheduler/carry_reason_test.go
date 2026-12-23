package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestAnExitedAgentsLastLineReadsAsItsSessionsText: the reason of a failed
// exit is the session's text when it holds the last line the agent printed,
// and the server's when it is the exit code or the stopped sandbox alone.
func TestAnExitedAgentsLastLineReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	for _, code := range []int{-1, 1, 137} {
		if reason := exitIntent(&supervised{}, code, "").Reason; carry.SessionReason(reason, "") {
			t.Errorf("%q reads as the session's text", reason)
		}
		if reason := exitIntent(&supervised{}, code, "linker failed").Reason; !carry.SessionReason(reason, "") {
			t.Errorf("%q reads as the server's", reason)
		}
	}
	for name, e := range map[string]*testEnv{
		"with a reported failure": newTestEnv(t, func(c *Config) { c.Runtime = failedDocker{c.Runtime.(*fakeRuntime)} }),
		"with an unread one":      newTestEnv(t, func(c *Config) { c.Runtime = unreadFailure{c.Runtime.(*fakeRuntime)} }),
	} {
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "build", "fake", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range []int{-1, 137} {
			reason := e.sched.sandboxExit(t.Context(), &supervised{workspaceID: e.ws.ID, runID: run.ID, launchMode: domain.LaunchTUI}, code)
			if reason == "" || carry.SessionReason(reason, "") {
				t.Errorf("%s, exit %d: %q reads as the session's text", name, code, reason)
			}
			for _, note := range cleanupNotes {
				if noted := withCleanupNote(reason, note); carry.SessionReason(noted, "") {
					t.Errorf("%s, exit %d: %q reads as the session's text", name, code, noted)
				}
			}
			if printed := publicRunStatusReason(reason + " linker failed"); !carry.SessionReason(printed, "") {
				t.Errorf("%s, exit %d: %q reads as the server's", name, code, printed)
			}
		}
	}
}

type unreadFailure struct{ *fakeRuntime }

func (unreadFailure) SandboxFailure(context.Context, runtime.ID, int) (runtime.Failure, error) {
	return runtime.Failure{}, errors.New("inspect: not found")
}

// TestAnEnhancedAgentsOutputReadsAsItsSessionsText: the reason of an
// Enhanced session that ended, did not open or whose turn failed is the
// session's text when it holds what the agent printed or answered, also
// once the middle of a long one is left out.
func TestAnEnhancedAgentsOutputReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	cause := errors.New("the agent's ACP server exited with code 1")
	stderr := &tailBuffer{max: acpStderrTail}
	for _, prefix := range []string{acpEndedReason, acpFailedReason} {
		if reason := publicRunStatusReason(prefix + adapterError(cause, stderr).Error()); carry.SessionReason(reason, domain.ActivityDisconnected) {
			t.Errorf("%q reads as the session's text", reason)
		}
	}
	for range 40 {
		_, _ = stderr.Write([]byte("linker failed\n"))
		for _, prefix := range []string{acpEndedReason, acpFailedReason, acpFailedReason + "open the agent conversation: "} {
			if reason := publicRunStatusReason(prefix + adapterError(cause, stderr).Error()); !carry.SessionReason(reason, domain.ActivityDisconnected) {
				t.Fatalf("%q reads as the server's", reason)
			}
		}
	}
	if !carry.SessionReason(acpTurnFailedReason+"linker failed", domain.ActivityFailed) || !carry.SessionReason(appServerFailedReason+"codex app-server: initialize: linker failed", domain.ActivityWaiting) {
		t.Error("a failed turn's or app-server's answer reads as the server's")
	}
}

// TestABrokenWaitsReasonIsTheServersText: the reason of a broken wait or a
// stall names its conditions by their kind, whichever that is, in words the
// server wrote. One of an earlier release named what the agent chose.
func TestABrokenWaitsReasonIsTheServersText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	ago := now.Add(-2 * time.Hour)
	unread := WaitCondition{Spec: checksSpec, Kind: protocol.WaitKindPRChecks, State: waitPending, CreatedAt: ago}
	ready := checking(now.Add(-30 * time.Second))
	ready.ReadySince = ago
	stranded := func(conditions ...WaitCondition) string {
		t.Helper()
		_, text, _ := classifyWait(conditions, time.Time{}, now)
		return text
	}
	left := func(state string) WaitCondition {
		return WaitCondition{Spec: checksSpec, Kind: protocol.WaitKindPRChecks, State: state, ResolvedAt: ago}
	}
	owed := func(mail store.OwedMail) string {
		mail.CreatedAt = ago
		return owedText("run-self", &mail, ago, now)
	}
	for kind := range waitName {
		c := left(waitResolved)
		c.Kind = kind
		pending := unread
		pending.Kind = kind
		for _, text := range []string{stranded(c), stranded(pending), stranded(c, unread)} {
			if reason := waitBrokenReasonPrefix + text; text == "" || carry.SessionReason(reason, domain.ActivityNeedsYou) {
				t.Errorf("%s: %q reads as the session's text", kind, reason)
			}
		}
	}
	if !carry.SessionReason(waitBrokenReasonPrefix+checksSpec+" resolved, but the agent was not woken", domain.ActivityNeedsYou) {
		t.Error("a reason that names a condition reads as the server's")
	}
	for _, tc := range []struct {
		name, text string
	}{
		{"a resolved condition", stranded(left(waitResolved))},
		{"an expired condition", stranded(left("expired"))},
		{"a failed condition", stranded(left("error"))},
		{"an unread condition", stranded(unread)},
		{"a ready pull request and an unread condition", stranded(ready, unread)},
		{"a notice of a condition", owed(store.OwedMail{From: "run-self", Key: "wait:1", Body: domain.WaitNoticeLead + checksSpec + " resolved: merged."})},
		{"a ready pull request", stranded(ready)},
		{"unread conditions", conditionsUnread},
		{"mail from another session", owed(store.OwedMail{From: "run-peer"})},
		{"mail from a subsession", owed(store.OwedMail{From: "run-child", FromChild: true})},
		{"a notice", owed(store.OwedMail{From: "run-self"})},
	} {
		reason := publicRunStatusReason(waitBrokenReasonPrefix + tc.text)
		if got := carry.SessionReason(reason, domain.ActivityNeedsYou); tc.text == "" || got {
			t.Errorf("%s: %q reads as the session's text", tc.name, reason)
		}
	}
	for _, enhanced := range []bool{true, false} {
		if reason := stalledReason(domain.RunLiveness{Phase: domain.PhaseToolRunning}, enhanced, time.Hour); carry.SessionReason(reason, domain.ActivityWaiting) {
			t.Errorf("%q reads as the session's text", reason)
		}
	}
}

// TestATurnsStopReasonReadsAsItsSessionsText: the reason of a turn that
// stopped short is the session's text when its agent gave a stop reason the
// protocol does not define, and the server's when it gave one it does.
func TestATurnsStopReasonReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	for _, stop := range []acp.StopReason{acp.StopReasonEndTurn, acp.StopReasonMaxTokens, acp.StopReasonMaxTurnRequests,
		acp.StopReasonRefusal, acp.StopReasonCancelled, "interrupted", "error"} {
		for _, reason := range []string{acpIdleReason(string(stop)), acpStoppedReason + string(stop)} {
			if carry.SessionReason(publicRunStatusReason(reason), domain.ActivityNeedsYou) {
				t.Errorf("%q reads as the session's text", reason)
			}
		}
	}
	for _, stop := range []string{"linker failed", "max_tokens: linker failed", "MAX_TOKENS", "the setup script stopped", strings.Repeat("linker failed ", 40)} {
		if reason := publicRunStatusReason(acpIdleReason(stop)); !carry.SessionReason(reason, domain.ActivityNeedsYou) {
			t.Errorf("%q reads as the server's", reason)
		}
	}
}

// TestAMovedSessionsRestoreErrorReadsAsItsSessionsText: the reason of a
// session moved to another account, for a usage limit or a revoked share,
// whose conversation did not open there is the session's text when the error
// holds what its agent printed or answered, also once the middle of a long
// one is left out, and the server's when it holds neither.
func TestAMovedSessionsRestoreErrorReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	printed := func(text string) error {
		stderr := &tailBuffer{max: acpStderrTail}
		_, _ = stderr.Write([]byte(text))
		return adapterError(errors.New("open the agent conversation: EOF"), stderr)
	}
	for _, tc := range []struct {
		name  string
		err   error
		wrote bool
	}{
		{"error output", printed("linker failed"), true},
		{"long error output", printed(strings.Repeat("linker failed ", 40)), true},
		{"an answered error", fmt.Errorf("acphost: session/load: %w", &acp.RequestError{Code: -32603, Message: "linker failed"}), true},
		{"the server's own error", errors.New("exec: no such file"), false},
	} {
		for _, revoked := range []bool{false, true} {
			e, rt, _ := newFallbackEnv(t, enhancedClaude)
			e.share(t)
			var run *domain.Run
			if revoked {
				run = e.launchOnGrace(t)
			} else {
				var err error
				if run, err = e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			}
			rt.mu.Lock()
			rt.startErr = tc.err
			rt.mu.Unlock()
			lead := "Usage limit reached on Ada's account; the session is on "
			if revoked {
				lead = "account share revoked: Grace revoked access to their account; the session is on "
				e.revoke(t)
			} else {
				_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil)
			}
			var got *domain.Run
			waitFor(t, "the moved session's reason", func() bool {
				row, err := e.db.GetRun(t.Context(), run.ID)
				got = row
				return err == nil && strings.HasPrefix(row.Reason, lead)
			})
			if carry.SessionReason(got.Reason, got.Activity) != tc.wrote {
				t.Errorf("%s: %q reads as the session's text %v, want %v", tc.name, got.Reason, !tc.wrote, tc.wrote)
			}
			off := accountMove{revoked: true, offLogin: "Grace turned use for shares off for login work"}.stopped("Grace")
			if reason := publicRunStatusReason(off + "the session is on " + strings.TrimPrefix(got.Reason, lead)); carry.SessionReason(reason, got.Activity) != tc.wrote {
				t.Errorf("%s: %q reads as the session's text %v, want %v", tc.name, reason, !tc.wrote, tc.wrote)
			}
		}
	}
}

// TestAShortenedReasonReadsAsItsSessionsText: a reason whose middle is left
// out is the session's text where the words that mark its agent's part may
// be left out with it, and the server's for a launch that failed before its
// agent ran.
func TestAShortenedReasonReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("linker failed ", 40)
	for _, note := range append([]string{""}, cleanupNotes...) {
		for _, tc := range []struct {
			reason string
			wrote  bool
		}{
			{appServerFailedReason + "codex app-server: initialize: " + long, true},
			{acpEndedReason + "EOF; stderr: " + long, true},
			{exitedFailedReasonPrefix + "1: " + long, true},
			{domain.SandboxNotStartedReasonPrefix + "vm runtime: set up the checkouts of VM run-8xmp4s47n1: guest: set up checkouts: rpc error: code = Unknown desc = checkout run-8xmp4s47n1: " +
				domain.ResetFailed + ": " + long, true},
			{"provisioning: runtime: create container: " + long, false},
			{"provisioning: runtime: setup script exited 3: " + long, false},
		} {
			if reason := publicRunStatusReason(withCleanupNote(tc.reason, note)); carry.SessionReason(reason, "") != tc.wrote {
				t.Errorf("%q reads as the session's text %v, want %v", reason, !tc.wrote, tc.wrote)
			}
		}
	}
}

// TestARestoreReasonThatNamesAConversationReadsAsItsSessionsText: the
// reason of an Enhanced session whose conversation was not restored or
// taken up is the session's text when it names the conversation, whose id
// its agent chose, and the server's when it names none.
func TestARestoreReasonThatNamesAConversationReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	in, out := io.Pipe()
	defer in.Close()  //nolint:errcheck // a test pipe
	defer out.Close() //nolint:errcheck // a test pipe
	_, unadopted := acphost.Start(t.Context(), in, out, acphost.Config{LogPath: filepath.Join(t.TempDir(), "run.items.jsonl"), Cwd: "/workspace",
		Adopt: &acphost.Adoption{Initialize: []byte(`{"protocolVersion":1}`), Session: []byte(`[]`), SessionID: "linker-failed"}})
	if unadopted == nil || !strings.Contains(unadopted.Error(), "linker-failed") {
		t.Fatalf("adopt = %v, want an error that names the conversation", unadopted)
	}
	for _, tc := range []struct {
		err   error
		wrote bool
	}{
		{&acphost.RestoreError{SessionID: "linker-failed", Err: fmt.Errorf("acphost: session/load: %w", context.DeadlineExceeded)}, true},
		{unadopted, true},
		{context.DeadlineExceeded, false},
	} {
		e, rt := newACPEnv(t)
		rt.startErr = fmt.Errorf("open the agent conversation: %w", tc.err)
		run := e.launchACP(t, "say pong")
		var got *domain.Run
		waitFor(t, "the failed open's reason", func() bool {
			row, err := e.db.GetRun(t.Context(), run.ID)
			got = row
			return err == nil && strings.HasPrefix(row.Reason, acpFailedReason)
		})
		if carry.SessionReason(got.Reason, got.Activity) != tc.wrote {
			t.Errorf("%q reads as the session's text %v, want %v", got.Reason, !tc.wrote, tc.wrote)
		}
	}
}
