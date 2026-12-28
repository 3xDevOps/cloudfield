package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestSessionBranchStartRetry(t *testing.T) {
	launch := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidParams, Message: "branch unavailable"}}
	info := &fakeReply{result: protocol.ServerInfoResult{ServerVersion: "old"}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}},
		protocol.MethodServerInfo:    info,
		protocol.MethodRunLaunch:     launch,
	})
	if err := runRun([]string{"fix it", "--agent", "claude", "--pr", "42"}); err == nil || !strings.Contains(err.Error(), "update the server") || launch.params() != nil {
		t.Fatalf("--pr on an older server: %v, sent %s", err, launch.params())
	}
	info.answer(protocol.ServerInfoResult{Features: []string{protocol.FeatureBranchStart}})
	for _, tc := range []struct {
		args            []string
		from, branch    string
		cont, workspace bool
		pr              int
		retry           string
	}{
		{[]string{"--from", "release/v2", "--branch", "fix/backport"}, "release/v2", "fix/backport", false, false, 0, "--from release/v2 --branch fix/backport"},
		{[]string{"--continue-branch", "team/$fix", "--from-workspace"}, "team/$fix", "", true, true, 0, "--continue-branch 'team/$fix' --from-workspace"},
		{[]string{"--pr", "042"}, "", "", false, false, 42, "--pr 42"},
	} {
		args := append([]string{"fix it", "--agent", "claude", "--idempotency-key", "retry-1"}, tc.args...)
		if err := runRun(args); err == nil || !strings.Contains(err.Error(), "branch unavailable") {
			t.Fatalf("session %q: %v", args, err)
		}
		var sent protocol.RunLaunchParams
		if err := json.Unmarshal(launch.params(), &sent); err != nil || sent.FromBranch != tc.from || sent.Branch != tc.branch || sent.ContinueBranch != tc.cont || sent.FromWorkspace != tc.workspace || sent.PullRequest != tc.pr {
			t.Fatalf("session %q sent %s, %v", args, launch.params(), err)
		}
		err := launchError(errors.New("lost reply"), sent, false)
		if !strings.Contains(err.Error(), tc.retry+" --no-wait --idempotency-key retry-1 -- 'fix it'") {
			t.Errorf("session %q lost its starting point or key on retry: %v", args, err)
		}
	}
}

func TestSessionRejectsAmbiguousBranchStart(t *testing.T) {
	unlinked(t)
	for _, flags := range [][]string{
		{"--pr", "0"}, {"--pr", "-4"}, {"--pr="}, {"--from", " "}, {"--continue-branch="},
		{"--pr", "12", "--branch", "other"}, {"--pr", "12", "--from-workspace"}, {"--from-workspace"},
		{"--continue-branch", "main", "--branch", "new"}, {"--continue-branch", "main", "--from", "main"},
		{"--from", "topic", "--cached-base", "abcdef"},
	} {
		if err := runRun(append([]string{"fix it", "--agent", "codex"}, flags...)); err == nil || !strings.HasPrefix(err.Error(), "--") {
			t.Errorf("session %q: %v; want a flag error before connecting", flags, err)
		}
	}
}

// --branch reaches run.launch as typed, the server's refusal is the
// command's error, and the retry command carries the name.
func TestSessionBranchIsSentAndItsRefusalShown(t *testing.T) {
	const refusal = `cannot name the branch "main": it is a protected branch name. Choose another name.`
	launch := &fakeReply{err: &protocol.Error{Code: protocol.CodeInvalidParams, Message: refusal}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}},
		protocol.MethodServerInfo:    {result: protocol.ServerInfoResult{}},
		protocol.MethodRunLaunch:     launch,
	})
	err := runRun([]string{"fix it", "--agent", "claude", "--branch", "main"})
	if err == nil || err.Error() != "rpc error -32602: "+refusal {
		t.Fatalf("cloudfield session --branch main = %v, want the server's refusal %q", err, refusal)
	}
	var sent protocol.RunLaunchParams
	if err := json.Unmarshal(launch.params(), &sent); err != nil || sent.Branch != "main" {
		t.Fatalf("run.launch params = %s, want branch main", launch.params())
	}
	if err := runRun([]string{"fix it", "--agent", "claude", "--branch", "   "}); err == nil {
		t.Fatal("cloudfield session --branch '   ' returned no error from the failing launch")
	}
	if sent := string(launch.params()); strings.Contains(sent, `"branch"`) {
		t.Fatalf("run.launch params for a blank --branch = %s, want no branch", sent)
	}
	if retry := launchCommand(protocol.RunLaunchParams{Harness: "claude", WorkspaceID: "ws-1", Task: "t", Branch: "fix/Login page"}, false); !strings.Contains(retry, " --branch 'fix/Login page' ") {
		t.Fatalf("retry command = %s, want the branch quoted", retry)
	}
}
