package store

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRunPullRequestsKeepTheirOwningRepoWorkspace(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunCompleted)
	extra := mustCreateWorkspace(t, db)
	if err := db.SetRunRepos(ctx, run.ID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	for _, pr := range []*RunPullRequest{
		{RunID: run.ID, Repository: "acme/app", Number: 1, URL: "u1", State: "open", ObservedAt: time.Now()},
		{RunID: run.ID, RepoWorkspace: extra.ID, Repository: "acme/lib", Number: 2, URL: "u2", State: "open", ObservedAt: time.Now()},
	} {
		if err := db.RecordRunPullRequest(ctx, pr); err != nil {
			t.Fatal(err)
		}
	}
	prs, err := db.RunPullRequests(ctx, run.ID)
	if err != nil || len(prs) != 2 || prs[0].RepoWorkspace != extra.ID || prs[1].RepoWorkspace != "" {
		t.Fatalf("pull requests = %+v, %v", prs, err)
	}
	ids, err := db.RunsWithExtraRepo(ctx, extra.ID)
	if err != nil || len(ids) != 1 || ids[0] != run.ID {
		t.Fatalf("RunsWithExtraRepo = %v, %v", ids, err)
	}
}

// A read that did not see a pull request's title, branches or draft state
// keeps the recorded ones.
func TestRunPullRequestsKeepTheirTitleBranchesAndDraftOverEmptyReads(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	draft, ready := true, false
	read := func() RunPullRequest {
		t.Helper()
		prs, err := db.RunPullRequests(ctx, run.ID)
		if err != nil || len(prs) != 1 || prs[0].Draft == nil {
			t.Fatalf("pull requests = %+v, %v", prs, err)
		}
		return *prs[0]
	}
	pr := func(title, head, base string, draft *bool) *RunPullRequest {
		return &RunPullRequest{RunID: run.ID, Repository: "acme/app", Number: 7, URL: "u", State: "open", ObservedAt: time.Now(),
			Title: title, HeadBranch: head, BaseBranch: base, Draft: draft}
	}
	if err := db.RecordRunPullRequest(ctx, pr("Fix login", "fix-login", "main", &draft)); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordRunPullRequest(ctx, pr("", "", "", nil)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Title != "Fix login" || got.HeadBranch != "fix-login" || got.BaseBranch != "main" || !*got.Draft {
		t.Fatalf("after an empty record = %+v, want the recorded title, branches and draft", got)
	}
	if err := db.ObserveRunPullRequest(ctx, pr("", "", "", nil)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Title != "Fix login" || got.HeadBranch != "fix-login" || got.BaseBranch != "main" || !*got.Draft {
		t.Fatalf("after an empty observation = %+v, want the recorded title, branches and draft", got)
	}
	if err := db.ObserveRunPullRequest(ctx, pr("Fix the login", "fix-login-2", "release", &ready)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Title != "Fix the login" || got.HeadBranch != "fix-login-2" || got.BaseBranch != "release" || *got.Draft {
		t.Fatalf("after a full observation = %+v, want the observed title, branches and draft", got)
	}
}

func TestRunPullRequestKeepsOnlyTheHeadSeenMerged(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	pr := &RunPullRequest{RunID: run.ID, Repository: "acme/app", Number: 7, URL: "u", State: "open", HeadSHA: "before", ObservedAt: time.Now()}
	if err := db.RecordRunPullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	pr.State, pr.HeadSHA = "merged", ""
	if err := db.ObserveRunPullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.RunPullRequests(ctx, run.ID); err != nil || len(rows) != 1 || rows[0].HeadSHA != "" {
		t.Fatalf("open head carried into merge: %+v, %v", rows, err)
	}
	pr.HeadSHA = "merged-head"
	if err := db.RecordRunPullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	pr.State, pr.HeadSHA = "open", "late"
	if err := db.ObserveRunPullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.RunPullRequests(ctx, run.ID); err != nil || len(rows) != 1 || rows[0].HeadSHA != "merged-head" {
		t.Fatalf("merged head lost: %+v, %v", rows, err)
	}
}
