package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestCarriedPullRequestReadsAsTheLineOutsideItsTree: the Assistant of a
// member the owner shares their account with reads the line in place of a
// carried session's pull request title, and no head branch its agent
// named, in run.pr.feedback and run.get; that member reads both as a
// person.
func TestCarriedPullRequestReadsAsTheLineOutsideItsTree(t *testing.T) {
	c := newCarryPREnv(t, true)
	ctx := t.Context()
	const head = "aether/run-x-do-things"
	c.github.snap.Title = "quokka title"
	c.openCarriedPR(t)
	c.srv.cfg.Carry = carry.NewService(c.db, &carrytest.Marks{}, nil)
	if err := c.db.SetRunBranch(ctx, c.run.ID, head, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	if _, err := c.store.ShareAccount(ctx, c.member.ID, eve.ID); err != nil {
		t.Fatalf("the owner shares their account with Eve: %v", err)
	}
	params := repoParams(t, map[string]any{"run_id": string(c.run.ID)})
	feedback := func(who string, local *Local) *protocol.RunPullRequest {
		t.Helper()
		raw, perr := local.Call(ctx, protocol.MethodRunPRFeedback, params)
		var out protocol.RunPRFeedbackResult
		if perr != nil || json.Unmarshal(raw, &out) != nil || out.PullRequest == nil {
			t.Fatalf("%s: run.pr.feedback = %s, %v", who, raw, perr)
		}
		return out.PullRequest
	}
	recorded := func(who string, local *Local) protocol.RecordedPullRequest {
		t.Helper()
		raw, perr := local.Call(ctx, protocol.MethodRunGet, params)
		var out protocol.RunResult
		if perr != nil || json.Unmarshal(raw, &out) != nil || len(out.PullRequests) != 1 {
			t.Fatalf("%s: run.get = %s, %v", who, raw, perr)
		}
		return out.PullRequests[0]
	}

	if pr := feedback("Eve's Assistant", c.srv.AssistantLocal(eve.ID)); pr.Title != carry.HiddenLineNoName || pr.HeadBranch != "" {
		t.Errorf("Eve's Assistant reads the pull request %+v in run.pr.feedback, want the line as its title and no head branch", pr)
	}
	if pr := recorded("Eve's Assistant", c.srv.AssistantLocal(eve.ID)); pr.Title != carry.HiddenLineNoName || pr.HeadBranch != "" {
		t.Errorf("Eve's Assistant reads the pull request %+v in run.get, want the line as its title and no head branch", pr)
	}
	if pr := feedback("Eve", c.srv.Local(eve.ID)); pr.Title != "quokka title" || pr.HeadBranch != head {
		t.Errorf("Eve reads the pull request %+v in run.pr.feedback, want its title and head branch", pr)
	}
	if pr := recorded("Eve", c.srv.Local(eve.ID)); pr.Title != "Fix it" && pr.Title != "quokka title" {
		t.Errorf("Eve reads the pull request %+v in run.get, want its title", pr)
	}
}
