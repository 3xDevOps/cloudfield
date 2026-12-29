//go:build integration

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	git("clone", "-q", fmt.Sprintf("ssh://cloudfield@%s/%s.git", srv.addr, e.ws.ID), ".")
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
	want := "Commits on " + branch + " are not merged into main. The branch stays; merge it or open a pull request"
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

// TestIntegrationCloseCheckFollowsSubsessionWorkToMain is a lead session
// whose ended subsessions forked from its branch, which never holds the
// pull requests they squash-merged into main.
func TestIntegrationCloseCheckFollowsSubsessionWorkToMain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	e, srv := newCoordEnv(ctx, t, false)
	ctrl, _ := srv.control(t, e.ada.key)
	db := srv.srv.db

	dir := t.TempDir()
	env := append(os.Environ(), "GIT_SSH_COMMAND=ssh -i "+e.keyPath+
		" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	git := func(args ...string) string {
		args = append([]string{"-c", "user.name=E2E", "-c", "user.email=e2e@localhost", "-c", "commit.gpgsign=false"}, args...)
		return strings.TrimSpace(runGit(t, dir, env, args...))
	}
	commit := func(file, msg string) string {
		writeFile(t, filepath.Join(dir, file), msg+"\n")
		git("add", "-A")
		git("commit", "-q", "-m", msg)
		return git("rev-parse", "HEAD")
	}
	squash := func(into, branch string) {
		git("checkout", "-q", into)
		git("merge", "-q", "--squash", branch)
		git("commit", "-q", "-m", "squash "+branch)
	}
	push := func() { git("push", "-q", "--force", "origin", "refs/heads/*:refs/heads/*") }

	git("clone", "-q", fmt.Sprintf("ssh://cloudfield@%s/%s.git", srv.addr, e.ws.ID), ".")
	fork := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "cloudfield/lead")
	leadTip := commit("lead.txt", "lead work")
	lead := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.ada.id, Task: "lead", Harness: "fake", Mode: domain.LaunchHeadless,
		Status: domain.RunCompleted, Branch: "cloudfield/lead", BaseBranch: "main", BaseCommit: fork, LastCommit: leadTip, LastCommitAt: time.Now()}
	if err := db.CreateRun(ctx, lead); err != nil {
		t.Fatalf("create session: %v", err)
	}
	child := func(name, working string) *domain.Run {
		t.Helper()
		git("checkout", "-q", "-b", "cloudfield/"+name, leadTip)
		tip := commit(name+".txt", name+" work")
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: string(lead.ID),
			WorkspaceID: e.ws.ID, OwnerID: e.ada.id, AccountID: e.ada.id, Harness: "fake", Mode: domain.LaunchHeadless,
			Purpose: name, Task: name, IdempotencyKey: name, RequestHash: name})
		if err != nil {
			t.Fatalf("reserve subsession: %v", err)
		}
		r := &domain.Run{ID: c.RunID, WorkspaceID: e.ws.ID, MemberID: e.ada.id, Task: name, Harness: "fake", Mode: domain.LaunchHeadless,
			Status: domain.RunCompleted, Branch: "cloudfield/" + name, WorkingBranch: working, BaseBranch: lead.Branch, BaseCommit: leadTip,
			LastCommit: tip, LastCommitAt: time.Now()}
		if err = db.CreateRunWithID(ctx, r); err != nil {
			t.Fatalf("create subsession: %v", err)
		}
		if err = db.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
			t.Fatalf("start subsession: %v", err)
		}
		return r
	}
	// warned lists the sessions the lead's check warns of unmerged work for.
	warned := func() []string {
		t.Helper()
		var res protocol.RunCloseCheckResult
		if err := ctrl.Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(lead.ID)}}, &res); err != nil {
			t.Fatalf("run.close_check: %v", err)
		}
		if len(res.Runs) != 1 || res.Runs[0].Error != nil {
			t.Fatalf("run.close_check = %+v, want one answer without an error", res.Runs)
		}
		out := []string{}
		for _, w := range res.Runs[0].Warnings {
			if w.Kind == protocol.CloseWarningUnmergedWork {
				out = append(out, w.Subsession)
			} else if w.Kind != protocol.CloseWarningSubsessions {
				t.Fatalf("warning %+v, want unmerged work only", w)
			}
		}
		return out
	}

	direct := child("direct", "")
	shared := child("shared", "feature")
	through := child("through", "")
	push()
	if got, want := warned(), []string{"", string(direct.ID), string(shared.ID), string(through.ID)}; !slices.Equal(got, want) {
		t.Fatalf("before any merge the check warns of %q, want %q", got, want)
	}

	squash("main", "cloudfield/direct")
	push()
	if got, want := warned(), []string{string(shared.ID), string(through.ID)}; !slices.Equal(got, want) {
		t.Fatalf("after a squash into main the check warns of %q, want %q", got, want)
	}

	// One goes into the lead's branch, whose own pull request takes it to
	// main; then main moves on and the lead's branch is used for something
	// else.
	squash("cloudfield/lead", "cloudfield/through")
	squash("main", "cloudfield/lead")
	commit("through.txt", "main moved on")
	git("checkout", "-q", "cloudfield/lead")
	git("reset", "-q", "--hard", leadTip)
	commit("next.txt", "the lead moves on")
	push()
	if got, want := warned(), []string{string(shared.ID)}; !slices.Equal(got, want) {
		t.Fatalf("once main holds the lead's squash the check warns of %q, want %q", got, want)
	}

	lost := child("lost", "")
	squash("main", "cloudfield/shared")
	push()
	if got, want := warned(), []string{string(lost.ID)}; !slices.Equal(got, want) {
		t.Fatalf("with one subsession's work merged nowhere the check warns of %q, want %q", got, want)
	}
}
