package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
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

// TestABrokenWaitsConditionReadsAsItsSessionsText: the reason of a broken
// wait or a stall is the session's text when it names a condition its agent
// chose, and the server's when it names none.
func TestABrokenWaitsConditionReadsAsItsSessionsText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	ago := now.Add(-2 * time.Hour)
	unread := WaitCondition{Spec: checksSpec, State: waitPending, CreatedAt: ago}
	ready := checking(now.Add(-30 * time.Second))
	ready.ReadySince = ago
	stranded := func(conditions ...WaitCondition) string {
		t.Helper()
		_, text, _ := classifyWait(conditions, time.Time{}, now)
		return text
	}
	left := func(state string) WaitCondition {
		return WaitCondition{Spec: checksSpec, State: state, Summary: "merged", ResolvedAt: ago}
	}
	owed := func(mail store.OwedMail) string {
		mail.CreatedAt = ago
		return owedText("run-self", &mail, ago, now)
	}
	for _, tc := range []struct {
		name, text string
		wrote      bool
	}{
		{"a resolved condition", stranded(left(waitResolved)), true},
		{"an expired condition", stranded(left("expired")), true},
		{"a failed condition", stranded(left("error")), true},
		{"an unread condition", stranded(unread), true},
		{"a ready pull request and an unread condition", stranded(ready, unread), true},
		{"a notice of a condition", owed(store.OwedMail{From: "run-self", Key: "wait:1", Body: domain.WaitNoticeLead + checksSpec + " resolved: merged."}), true},
		{"a ready pull request", stranded(ready), false},
		{"unread conditions", conditionsUnread, false},
		{"mail from another session", owed(store.OwedMail{From: "run-peer"}), false},
		{"mail from a subsession", owed(store.OwedMail{From: "run-child", FromChild: true}), false},
		{"a notice", owed(store.OwedMail{From: "run-self"}), false},
	} {
		reason := publicRunStatusReason(waitBrokenReasonPrefix + tc.text)
		if got := carry.SessionReason(reason, domain.ActivityNeedsYou); tc.text == "" || got != tc.wrote {
			t.Errorf("%s: %q reads as the session's text %v, want %v", tc.name, reason, got, tc.wrote)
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
