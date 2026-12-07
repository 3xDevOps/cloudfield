//go:build integration

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestIntegrationCloseCheckReadsASquashMergeFromTheRepository is a session
// whose agent squash-merged its own pull request outside Cloudfield: no pull
// request is recorded, so only main in the server's repository can tell the
// close check that its work landed.
func TestIntegrationCloseCheckReadsASquashMergeFromTheRepository(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	e, srv := newCoordEnv(ctx, t, false)
	ctrl, _ := srv.control(t, e.ada.key)

	dir := t.TempDir()
	env := append(os.Environ(), "GIT_SSH_COMMAND=ssh -i "+e.keyPath+
		" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	git := func(args ...string) string {
		args = append([]string{"-c", "user.name=E2E", "-c", "user.email=e2e@localhost", "-c", "commit.gpgsign=false"}, args...)
		return strings.TrimSpace(runGit(t, dir, env, args...))
	}
	commit := func(file, msg string) {
		writeFile(t, filepath.Join(dir, file), msg+"\n")
		git("add", "-A")
		git("commit", "-q", "-m", msg)
	}
	git("clone", "-q", fmt.Sprintf("ssh://aether@%s/%s.git", srv.addr, e.ws.ID), ".")
	fork := git("rev-parse", "HEAD")
	branch := "cloudfield/run-squash"
	git("checkout", "-q", "-b", branch)
	commit("a.txt", "first change")
	commit("b.txt", "second change")
	tip := git("rev-parse", "HEAD")
	git("push", "-q", "origin", branch)

	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.ada.id, Task: "squash", Harness: "fake", Mode: domain.LaunchHeadless,
		Status: domain.RunCompleted, Branch: branch, BaseBranch: "main", BaseCommit: fork, LastCommit: tip, LastCommitAt: time.Now()}
	if err := srv.srv.Store().CreateRun(ctx, run); err != nil {
		t.Fatalf("create session: %v", err)
	}
	check := func() protocol.RunCloseCheck {
		t.Helper()
		var res protocol.RunCloseCheckResult
		if err := ctrl.Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(run.ID)}}, &res); err != nil {
			t.Fatalf("run.close_check: %v", err)
		}
		if len(res.Runs) != 1 || res.Runs[0].Error != nil {
			t.Fatalf("run.close_check = %+v, want one answer without an error", res.Runs)
		}
		return res.Runs[0]
	}

	before := check()
	want := "Commits on " + branch + " are not merged into main"
	if before.MergedPullRequest || len(before.Warnings) != 1 || before.Warnings[0].Kind != protocol.CloseWarningUnmergedWork || before.Warnings[0].Detail != want {
		t.Fatalf("before the merge: merged %v, warnings %+v; want not merged and one %q warning", before.MergedPullRequest, before.Warnings, want)
	}

	// What GitHub's squash merge or merge queue leaves on main, then a
	// later commit on top.
	git("checkout", "-q", "main")
	git("merge", "-q", "--squash", branch)
	git("commit", "-q", "-m", "squash (#1)")
	commit("c.txt", "later change")
	git("push", "-q", "origin", "main")
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", tip, "main").Run() == nil {
		t.Fatal("the squash left the session's commit in main's history")
	}

	after := check()
	if !after.MergedPullRequest || len(after.Warnings) != 0 {
		t.Fatalf("after the squash merge: merged %v, warnings %+v; want merged and no warnings", after.MergedPullRequest, after.Warnings)
	}
}
