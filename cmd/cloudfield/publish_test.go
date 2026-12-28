package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func publishControl(t *testing.T, found *protocol.RunPullRequest) (*protocol.Client, map[string]*fakeReply) {
	t.Helper()
	replies := map[string]*fakeReply{
		protocol.MethodRunGet: {result: protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "running", WorkspaceID: "ws1", BaseBranch: "main", BaseCommit: "base000"}}},
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{
			{ID: "ws1", Name: "api", BaseBranch: "main", Origin: "https://github.com/me/api.git"}}}},
		protocol.MethodRunGitStatus: {result: protocol.RunGitStatusResult{Branch: "cloudfield/run-x", Head: "1a2b3c4d5e6f", HeadSubject: "add a health check",
			Remotes: []protocol.RunGitRemote{{Name: "origin", PushURLs: []string{"https://github.com/me/api.git"}}},
			Changes: []protocol.RunGitChange{{Path: "notes.txt", Untracked: true}}}},
		protocol.MethodWorkspaceMirrorStatus: {result: protocol.WorkspaceMirrorResult{SourceURL: "https://github.com/acme/api.git"}},
		protocol.MethodRunPRStatus:           {result: protocol.RunPRStatusResult{Identity: "alice", PullRequest: found}},
		protocol.MethodRunGitPush: {result: protocol.RunGitPushResult{Pushed: true, Head: "1a2b3c4d5e6f",
			Target: protocol.RunGitPushTarget{Remote: "origin", Repository: "https://github.com/me/api.git", HeadBranch: "cloudfield/run-x"}}},
	}
	if found == nil {
		replies[protocol.MethodRunPRCreate] = &fakeReply{result: protocol.RunPRCreateResult{Created: true,
			PullRequest: &protocol.RunPullRequest{Number: 12, URL: "https://github.com/acme/api/pull/12"}}}
	}
	return fakeControlMethods(t, replies), replies
}

func TestPublishContinuedBranchNeedsAChoiceAndPushOnlySkipsGitHub(t *testing.T) {
	_, replies := publishControl(t, nil)
	replies[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", Branch: "cloudfield/run-x", WorkingBranch: "main", BaseCommit: "abcdef"}})
	target := protocol.RunGitPushTarget{Remote: "origin", Repository: "https://github.com/me/api.git", HeadBranch: "main"}
	replies[protocol.MethodRunGitStatus].answer(protocol.RunGitStatusResult{Branch: "main", Head: "abcdef", Remotes: []protocol.RunGitRemote{{Name: target.Remote, PushURLs: []string{target.Repository}}}})
	replies[protocol.MethodRunGitPush].answer(protocol.RunGitPushResult{Pushed: true, Head: "abcdef", Target: target})
	fakeLinkedServer(t, replies)
	if err := runPublish([]string{"r1"}); err == nil || !strings.Contains(err.Error(), "--push-only") || replies[protocol.MethodRunGitPush].params() != nil {
		t.Fatalf("publish without a choice: %v; push %s", err, replies[protocol.MethodRunGitPush].params())
	}
	out, err := captureStdout(t, func() error { return runPublish([]string{"r1", "--push-only"}) })
	if err != nil || !strings.Contains(out, "pushed commit abcdef to https://github.com/me/api.git as branch main") {
		t.Fatalf("publish --push-only: %q, %v", out, err)
	}
	var push protocol.RunGitPushParams
	if err := json.Unmarshal(replies[protocol.MethodRunGitPush].params(), &push); err != nil || push.Target != target || push.Expected != (protocol.RunGitExpected{Branch: "main", Head: "abcdef"}) {
		t.Fatalf("push = %+v, %v", push, err)
	}
	for _, method := range []string{protocol.MethodWorkspaceMirrorStatus, protocol.MethodRunPRStatus, protocol.MethodRunPRCreate} {
		if replies[method].params() != nil {
			t.Errorf("publish --push-only called %s", method)
		}
	}
}

func TestPublishPRUsesOnlyItsRecordedForkAndOpenRequest(t *testing.T) {
	const fork = "git@github.com:contributor/api.git"
	c, replies := publishControl(t, nil)
	replies[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", Branch: "cloudfield/run-x", WorkingBranch: "fix",
		StartPR: &protocol.BranchPR{Number: 42, HeadRepository: "Contributor/api", HeadBranch: "fix", Repository: "upstream/api", BaseBranch: "release"}}})
	st := protocol.RunGitStatusResult{Branch: "fix", Head: "abcdef", Remotes: []protocol.RunGitRemote{{Name: "origin", PushURLs: []string{"https://github.com/me/api.git"}}}}
	replies[protocol.MethodRunGitStatus].answer(st)
	var out, notes bytes.Buffer
	for _, opts := range []publishOptions{{}, {pushOnly: true}} {
		if err := publish(c, &out, &notes, "r1", opts); err == nil || !strings.Contains(err.Error(), "Contributor/api:fix") || replies[protocol.MethodRunGitPush].params() != nil {
			t.Fatalf("missing fork remote: %v; push %s", err, replies[protocol.MethodRunGitPush].params())
		}
	}
	st.Remotes = append(st.Remotes, protocol.RunGitRemote{Name: "fork", PushURLs: []string{fork}})
	st.Branch = "other"
	replies[protocol.MethodRunGitStatus].answer(st)
	if err := publish(c, &out, &notes, "r1", publishOptions{}); err == nil || !strings.Contains(err.Error(), "other") || replies[protocol.MethodRunGitPush].params() != nil {
		t.Fatalf("switched branch: %v; push %s", err, replies[protocol.MethodRunGitPush].params())
	}
	c2, changed := publishControl(t, nil)
	changed[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", Branch: "backup", StartPR: &protocol.BranchPR{Number: 42, HeadBranch: "fix", HeadRepository: "Contributor/api"}}})
	changed[protocol.MethodRunGitStatus].answer(st)
	if err := publish(c2, &out, &notes, "r1", publishOptions{pushOnly: true}); err != nil {
		t.Fatal(err)
	}
	var switched protocol.RunGitPushParams
	if err := json.Unmarshal(changed[protocol.MethodRunGitPush].params(), &switched); err != nil || switched.Target.HeadBranch != "other" || switched.Target.Remote != "origin" || changed[protocol.MethodRunPRStatus].params() != nil {
		t.Fatalf("current branch inherited an unrelated PR: %+v, %v", switched, err)
	}
	st.Branch = "fix"
	st.Upstream = &protocol.RunGitUpstream{Remote: "origin", Branch: "fix"}
	replies[protocol.MethodRunGitStatus].answer(st)
	for _, pr := range []*protocol.RunPullRequest{nil, {Number: 42, State: "closed"}, {Number: 42, State: "merged"}, {Number: 49, State: "open"}} {
		replies[protocol.MethodRunPRStatus].answer(protocol.RunPRStatusResult{Identity: "alice", PullRequest: pr})
		if err := publish(c, &out, &notes, "r1", publishOptions{}); err == nil || !strings.Contains(err.Error(), "#42") || replies[protocol.MethodRunGitPush].params() != nil {
			t.Fatalf("stale PR %+v: %v; push %s", pr, err, replies[protocol.MethodRunGitPush].params())
		}
	}
	changed[protocol.MethodRunGitStatus].answer(st)
	if err := publish(c2, &out, &notes, "r1", publishOptions{pushOnly: true}); err != nil {
		t.Fatal(err)
	}
	var forkPush protocol.RunGitPushParams
	if err := json.Unmarshal(changed[protocol.MethodRunGitPush].params(), &forkPush); err != nil || forkPush.Target != (protocol.RunGitPushTarget{Remote: "fork", Repository: fork, HeadBranch: "fix"}) || changed[protocol.MethodRunPRStatus].params() != nil {
		t.Fatalf("--push-only inherited the upstream instead of the fork: %+v, %v", forkPush, err)
	}
	replies[protocol.MethodRunPRStatus].answer(protocol.RunPRStatusResult{PullRequest: &protocol.RunPullRequest{Number: 42, State: "open"}})
	if err := publish(c, &out, &notes, "r1", publishOptions{}); err != nil {
		t.Fatal(err)
	}
	var status protocol.RunPRStatusParams
	if err := json.Unmarshal(replies[protocol.MethodRunPRStatus].params(), &status); err != nil || status.Target != (protocol.RunPRTarget{Repository: "upstream/api", BaseBranch: "release", HeadRepository: "Contributor/api", HeadBranch: "fix"}) {
		t.Fatalf("PR lookup = %+v, %v", status, err)
	}
	var push protocol.RunGitPushParams
	if err := json.Unmarshal(replies[protocol.MethodRunGitPush].params(), &push); err != nil || push.Target != (protocol.RunGitPushTarget{Remote: "fork", Repository: fork, HeadBranch: "fix"}) || replies[protocol.MethodRunPRCreate].params() != nil {
		t.Fatalf("push = %+v, %v; PR creation %s", push, err, replies[protocol.MethodRunPRCreate].params())
	}
}

// cloudfield publish pushes where the dashboard's Publish does, then opens the
// pull request into the workspace source, a fork's upstream here.
func TestPublishPushesThenOpensAPullRequest(t *testing.T) {
	c, replies := publishControl(t, nil)
	var out, notes bytes.Buffer
	if err := publish(c, &out, &notes, "r1", publishOptions{}); err != nil {
		t.Fatal(err)
	}
	want := "pushed commit 1a2b3c4d to https://github.com/me/api.git as branch cloudfield/run-x (never a force push)\n" +
		"opened pull request #12 into acme/api:main: https://github.com/acme/api/pull/12\n"
	if got := out.String(); got != want {
		t.Fatalf("publish printed %q\nwant %q", got, want)
	}
	if got := notes.String(); got != named("1 uncommitted change is not pushed; cloudfield message r1 asks the agent to commit them\n") {
		t.Fatalf("publish notes = %q", got)
	}
	expected := `"expected":{"branch":"cloudfield/run-x","head":"1a2b3c4d5e6f"}`
	for method, want := range map[string]string{
		protocol.MethodRunGitPush: `{"run_id":"r1",` + expected + `,"target":{"remote":"origin","repository":"https://github.com/me/api.git","head_branch":"cloudfield/run-x"}}`,
		protocol.MethodRunPRCreate: `{"run_id":"r1",` + expected + `,"target":{"repository":"acme/api","base_branch":"main","head_repository":"me/api","head_branch":"cloudfield/run-x"},` +
			`"title":"add a health check","body":"","expected_login":"alice"}`,
	} {
		if got := string(replies[method].params()); got != want {
			t.Errorf("%s params = %s\nwant %s", method, got, want)
		}
	}
}

func TestPublishShowsAnOpenPullRequestInsteadOfOpeningAnother(t *testing.T) {
	c, _ := publishControl(t, &protocol.RunPullRequest{Number: 3, State: "OPEN", URL: "https://github.com/acme/api/pull/3"})
	var out bytes.Buffer
	if err := publish(c, &out, &bytes.Buffer{}, "r1", publishOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasSuffix(got, "pull request #3 is open: https://github.com/acme/api/pull/3\n") {
		t.Fatalf("publish printed %q", got)
	}
}

func TestPublishOpensANewPullRequestWhenTheFoundOneWasClosed(t *testing.T) {
	_, replies := publishControl(t, &protocol.RunPullRequest{Number: 3, State: "closed", URL: "https://github.com/acme/api/pull/3"})
	replies[protocol.MethodRunPRCreate] = &fakeReply{result: protocol.RunPRCreateResult{Created: true,
		PullRequest: &protocol.RunPullRequest{Number: 4, URL: "https://github.com/acme/api/pull/4"}}}
	c := fakeControlMethods(t, replies)
	var out bytes.Buffer
	if err := publish(c, &out, &bytes.Buffer{}, "r1", publishOptions{}); err != nil {
		t.Fatal(err)
	}
	if replies[protocol.MethodRunPRCreate].params() == nil {
		t.Fatal("run.pr.create was not called")
	}
	if got := out.String(); !strings.HasSuffix(got, "opened pull request #4 into acme/api:main: https://github.com/acme/api/pull/4\n") {
		t.Fatalf("publish printed %q", got)
	}
}

func TestPublishAlreadyMergedTipDoesNotRecreateBranchOrPR(t *testing.T) {
	c, replies := publishControl(t, nil)
	replies[protocol.MethodRunPRStatus].answer(protocol.RunPRStatusResult{PullRequest: &protocol.RunPullRequest{
		Number: 12, State: "merged", URL: "https://github.com/acme/api/pull/12", HeadOID: "1a2b3c4d5e6f",
	}})
	var out bytes.Buffer
	if err := publish(c, &out, &bytes.Buffer{}, "r1", publishOptions{}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "pull request #12 is merged: https://github.com/acme/api/pull/12\n" || replies[protocol.MethodRunGitPush].params() != nil || replies[protocol.MethodRunPRCreate].params() != nil {
		t.Fatalf("publish printed %q; push %s, create %s", out.String(), replies[protocol.MethodRunGitPush].params(), replies[protocol.MethodRunPRCreate].params())
	}
}

func TestPublishRestoredTipOpensNewPRAfterMerge(t *testing.T) {
	c, replies := publishControl(t, nil)
	replies[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running",
		Branch: "cloudfield/backup", WorkingBranch: "cloudfield/run-x", BaseBranch: "main", BaseCommit: "1a2b3c4d5e6f"}})
	replies[protocol.MethodRunPRStatus].answer(protocol.RunPRStatusResult{Identity: "alice", PullRequest: &protocol.RunPullRequest{Number: 3, State: "merged", HeadOID: "123456789abc"}})
	var out bytes.Buffer
	if err := publish(c, &out, &bytes.Buffer{}, "r1", publishOptions{pr: true}); err != nil {
		t.Fatal(err)
	}
	var create protocol.RunPRCreateParams
	if err := json.Unmarshal(replies[protocol.MethodRunPRCreate].params(), &create); err != nil || create.Expected.Head != "1a2b3c4d5e6f" || create.Target.HeadBranch != "cloudfield/run-x" || create.Title != "add a health check" || !strings.Contains(out.String(), "opened pull request #12") {
		t.Fatalf("publish restored tip: %+v, %v; output %q", create, err, out.String())
	}
}

func TestPublishRefusesAFinishedRunAndNamesReopen(t *testing.T) {
	c, replies := publishControl(t, nil)
	replies[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "completed", WorkspaceID: "ws1"}})
	err := publish(c, &bytes.Buffer{}, &bytes.Buffer{}, "r1", publishOptions{})
	if err == nil || !strings.Contains(err.Error(), named("cloudfield resume r1, then cloudfield publish r1")) || !strings.Contains(err.Error(), named("cloudfield pull r1")) {
		t.Fatalf("publish error = %v", err)
	}
	for _, m := range []string{protocol.MethodRunGitStatus, protocol.MethodRunGitPush, protocol.MethodRunPRCreate} {
		if replies[m].params() != nil {
			t.Errorf("%s was called for a finished session", m)
		}
	}
}

func TestPublishWithNoCommitBeyondBaseNamesUncommittedChanges(t *testing.T) {
	for _, tc := range []struct {
		changes []protocol.RunGitChange
		want    string
	}{
		{[]protocol.RunGitChange{{Path: "a.go", Worktree: "M"}, {Path: "notes.txt", Untracked: true}},
			named(`session r1's branch cloudfield/run-x has no commit beyond its base base000, and 2 changes are uncommitted; publish pushes commits only. Ask the agent to commit (cloudfield message r1 "commit your changes"), then run cloudfield publish r1 again`)},
		{nil, "session r1's branch cloudfield/run-x has no commit beyond its base base000; nothing to publish"},
	} {
		c, replies := publishControl(t, nil)
		replies[protocol.MethodRunGitStatus].answer(protocol.RunGitStatusResult{Branch: "cloudfield/run-x", Head: "base000", Changes: tc.changes})
		err := publish(c, &bytes.Buffer{}, &bytes.Buffer{}, "r1", publishOptions{})
		if err == nil || err.Error() != tc.want {
			t.Errorf("publish error = %v\nwant %s", err, tc.want)
		}
		if replies[protocol.MethodRunGitPush].params() != nil {
			t.Error("run.git.push was called with no commit to push")
		}
	}
}

// An extra repository opens its pull request into the base branch the run
// captured for it, not its workspace's current base.
func TestPublishExtraRepoTargetsItsCapturedBase(t *testing.T) {
	c, replies := publishControl(t, nil)
	replies[protocol.MethodRunGet].answer(protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "running", WorkspaceID: "ws0", BaseBranch: "main", BaseCommit: "base000",
		Repos: []protocol.RunRepo{{WorkspaceID: "ws0", Primary: true, BaseBranch: "main"}, {WorkspaceID: "ws1", Name: "api", BaseBranch: "release"}}}})
	var out, notes bytes.Buffer
	if err := publish(c, &out, &notes, "r1", publishOptions{repo: "api"}); err != nil {
		t.Fatal(err)
	}
	if got := string(replies[protocol.MethodRunPRCreate].params()); !strings.Contains(got, `"base_branch":"release"`) || !strings.Contains(got, `"repo":"ws1"`) {
		t.Fatalf("run.pr.create params = %s, want base release on repo ws1", got)
	}
}
