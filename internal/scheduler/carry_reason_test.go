package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
