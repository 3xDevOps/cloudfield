package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func (f *fakeRuns) ContinueBase(_ context.Context, run domain.RunID, _ domain.MemberID) (string, string, func() error, error) {
	resume := func() error { return f.record(fmt.Sprintf("continue.resume:%s", run)) }
	return "c0ffee", "main", resume, f.record(fmt.Sprintf("continue.base:%s", run))
}

func (f *fakeRuns) ContinueBrief(_ context.Context, run domain.RunID) (string, error) {
	return "brief of " + string(run), f.record(fmt.Sprintf("continue.brief:%s", run))
}

func (f *fakeRuns) CloseContinued(_ context.Context, run domain.RunID, actor, owner domain.MemberID, next domain.RunID, agent string) error {
	if err := f.record(fmt.Sprintf("continue.close:%s:%s:%s:%s", run, actor, owner, agent)); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.continueCloseErr
}

func continueParams(t *testing.T, e *testEnv, old domain.RunID, wait bool) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "codex", ContinueRunID: string(old), Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRunLaunchContinuesASessionFromItsWorkAndClosesIt(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)

	result, perr := e.srv.runLaunch(ctx, e.member.ID, continueParams(t, e, old.ID, true))
	if perr != nil {
		t.Fatalf("run.launch continuing %s: %+v", old.ID, perr)
	}
	res := result.(protocol.RunLaunchResult)
	if res.Waiting != nil || res.ContinueError != "" {
		t.Fatalf("result waiting=%v continue_error=%q, want a started session and the old one closed", res.Waiting, res.ContinueError)
	}
	opts := e.runs.LaunchOptions()
	if len(opts) != 1 || opts[0].FromCommit != "c0ffee" || opts[0].FromBranch != "main" {
		t.Fatalf("launch options = %+v, want one launch from c0ffee with base branch main", opts)
	}
	calls := e.runs.Calls()
	base := slices.Index(calls, "continue.base:"+string(old.ID))
	launch := slices.IndexFunc(calls, func(c string) bool { return len(c) > 7 && c[:7] == "launch:" })
	closed := slices.Index(calls, fmt.Sprintf("continue.close:%s:%s:%s:codex", old.ID, e.member.ID, old.MemberID))
	if base < 0 || launch < base || closed < launch {
		t.Fatalf("calls = %v, want the old session's work published, then the launch, then the old session closed", calls)
	}
}

func TestRunLaunchContinueNeedsTheRightToCloseTheSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)
	_, other := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	if err := e.store.GrantWorkspace(ctx, e.ws.ID, other.ID, ""); err != nil {
		t.Fatal(err)
	}

	if _, perr := e.srv.runLaunch(ctx, other.ID, continueParams(t, e, old.ID, false)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("continuing another member's session = %+v, want denied", perr)
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return len(c) > 9 && c[:9] == "continue." }) {
		t.Fatalf("calls = %v, want the other member's session left alone", calls)
	}
}

func TestRunLaunchContinueRefusedResumesTheSessionAndClosesNothing(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)
	e.setRoom(false)

	if _, perr := e.srv.runLaunch(ctx, e.member.ID, continueParams(t, e, old.ID, true)); perr == nil {
		t.Fatal("run.launch with no room = nil error, want the refusal")
	}
	calls := e.runs.Calls()
	if !slices.Contains(calls, "continue.resume:"+string(old.ID)) || slices.ContainsFunc(calls, func(c string) bool { return len(c) > 15 && c[:15] == "continue.close:" }) {
		t.Fatalf("calls = %v, want the continued session resumed and not closed", calls)
	}
}

func TestRunLaunchContinueRefusesTheSameAgentAndTheAssistant(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)

	same, err := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: old.Harness, ContinueRunID: string(old.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.runLaunch(ctx, e.member.ID, same); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("continuing %s in its own agent = %+v, want invalid params", old.Harness, perr)
	}
	assistant := context.WithValue(ctx, assistantCallKey{}, true)
	if _, perr := e.srv.runLaunch(assistant, e.member.ID, continueParams(t, e, old.ID, false)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("the assistant continuing a session = %+v, want denied", perr)
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return len(c) > 9 && c[:9] == "continue." }) {
		t.Fatalf("calls = %v, want the session left alone", calls)
	}
}

func TestRunLaunchContinueReplayOfAFailedLaunchLeavesTheSessionOpen(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)
	e.runs.admitInto = e.store
	launch := func() *protocol.Error {
		raw, err := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "codex", ContinueRunID: string(old.ID), IdempotencyKey: "k-continue"})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.runLaunch(ctx, e.member.ID, raw)
		return perr
	}

	e.runs.mu.Lock()
	e.runs.failAdmitted = errors.New("provision: image pull failed")
	e.runs.mu.Unlock()
	if perr := launch(); perr == nil {
		t.Fatal("failed launch = nil error, want the launch error")
	}
	e.runs.mu.Lock()
	e.runs.failAdmitted = nil
	e.runs.mu.Unlock()
	if perr := launch(); perr != nil {
		t.Fatalf("replay = %+v, want the failed launch's session", perr)
	}
	calls := e.runs.Calls()
	if !slices.Contains(calls, "continue.resume:"+string(old.ID)) || slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "continue.close:") }) {
		t.Fatalf("calls = %v, want the session resumed and never closed for a launch that did not start", calls)
	}
}

func TestRunLaunchContinueClosesOnlyForTheOwnerItWasAuthorizedFor(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)
	_, grace := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	started, release := make(chan struct{}, 1), make(chan struct{})
	e.runs.mu.Lock()
	e.runs.launchStarted, e.runs.launchRelease = started, release
	e.runs.mu.Unlock()
	done := make(chan *protocol.Error, 1)
	go func() {
		_, perr := e.srv.runLaunch(ctx, e.member.ID, continueParams(t, e, old.ID, false))
		done <- perr
	}()
	<-started
	if err := e.store.TransferRun(ctx, old.ID, grace.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if perr := <-done; perr != nil {
		t.Fatalf("run.launch = %+v", perr)
	}
	want := fmt.Sprintf("continue.close:%s:%s:%s:codex", old.ID, e.member.ID, e.member.ID)
	if calls := e.runs.Calls(); !slices.Contains(calls, want) {
		t.Fatalf("calls = %v, want the close to check against the owner the launch was authorized for, %s", calls, want)
	}
}

func TestRunLaunchContinueResumesTheSessionWhenItsCloseFails(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	old := createRunWithStatus(t, e, domain.RunRunning)
	e.runs.mu.Lock()
	e.runs.continueCloseErr = errors.New("session was handed to another member")
	e.runs.mu.Unlock()

	result, perr := e.srv.runLaunch(ctx, e.member.ID, continueParams(t, e, old.ID, false))
	if perr != nil {
		t.Fatalf("run.launch = %+v", perr)
	}
	if res := result.(protocol.RunLaunchResult); !strings.Contains(res.ContinueError, "still open") {
		t.Fatalf("continue_error = %q, want why the session is still open", res.ContinueError)
	}
	if calls := e.runs.Calls(); !slices.Contains(calls, "continue.resume:"+string(old.ID)) {
		t.Fatalf("calls = %v, want the session resumed after its close failed", calls)
	}
}
