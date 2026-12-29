package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The login owner reads the pull request, but their Assistant is outside the carried tree.
func TestCarriedPullRequestReadsAsTheLineOutsideItsTree(t *testing.T) {
	c := newCarryPREnv(t, true)
	ctx := t.Context()
	const head = "cloudfield/run-x-do-things"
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
	setRunLoginOwner(t, c.store, c.run.ID, eve.ID)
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
