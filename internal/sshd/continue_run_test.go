package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func (f *fakeRuns) ContinueBase(_ context.Context, run domain.RunID) (string, string, error) {
	return "c0ffee", "cloudfield/run-old", f.record(fmt.Sprintf("continue.base:%s", run))
}

func (f *fakeRuns) ContinueBrief(_ context.Context, run domain.RunID) (string, error) {
	return "brief of " + string(run), f.record(fmt.Sprintf("continue.brief:%s", run))
}

func (f *fakeRuns) CloseContinued(_ context.Context, run domain.RunID, actor domain.MemberID, next domain.RunID, agent string) error {
	return f.record(fmt.Sprintf("continue.close:%s:%s:%s", run, actor, agent))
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
	if len(opts) != 1 || opts[0].FromCommit != "c0ffee" || opts[0].FromBranch != "cloudfield/run-old" {
		t.Fatalf("launch options = %+v, want one launch from c0ffee on cloudfield/run-old", opts)
	}
	calls := e.runs.Calls()
	base := slices.Index(calls, "continue.base:"+string(old.ID))
	launch := slices.IndexFunc(calls, func(c string) bool { return len(c) > 7 && c[:7] == "launch:" })
	closed := slices.Index(calls, fmt.Sprintf("continue.close:%s:%s:codex", old.ID, e.member.ID))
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
