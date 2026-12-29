package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/forgewrite"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestCarryCreateRecordsUnexpectedHeadWithoutReportingSuccess: a pull
// request GitHub has at another head than the one pushed is recorded, so a
// later view finds it, and is never answered as created at the pushed head.
func TestCarryCreateRecordsUnexpectedHeadWithoutReportingSuccess(t *testing.T) {
	other := strings.Repeat("4", 40)
	answer := func(c carryPREnv) {
		c.carry.forwarded = carryHead
		c.forge.answer = &forgewrite.PR{Number: 12, URL: "https://github.com/acme/app/pull/12", State: "open", Title: "Fix it", HeadOID: other,
			HeadBranch: "cloudfield/run-x-do-things", BaseBranch: "main", Created: true}
		c.forge.err = fmt.Errorf("github.com opened #12 at %s, not %s: %w", other, carryHead, forgewrite.ErrOtherHead)
	}
	recorded := func(t *testing.T, c carryPREnv) {
		t.Helper()
		prs, err := c.store.RunPullRequests(t.Context(), c.run.ID)
		if err != nil || len(prs) != 1 || prs[0].Number != 12 || prs[0].URL != "https://github.com/acme/app/pull/12" {
			t.Fatalf("recorded = %+v, %v; want #12", prs, err)
		}
	}

	t.Run("session", func(t *testing.T) {
		c := newCarryPREnv(t, true)
		answer(c)
		opened, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"})
		if perr == nil || perr.Code != protocol.CodeInvalidState || opened.Created || !strings.Contains(perr.Message, "#12") ||
			!strings.Contains(perr.Message, "not the one you pushed") {
			t.Fatalf("create: %+v, %+v", opened, perr)
		}
		recorded(t, c)
		c.forge.answer, c.forge.err = nil, nil
		if viewed, perr := c.session(t, protocol.MethodCarryPRView, protocol.CarryPRViewParams{}); perr != nil || viewed.Number != 12 {
			t.Fatalf("view after the create: %+v, %+v", viewed, perr)
		}
	})

	t.Run("run.pr.create", func(t *testing.T) {
		c := newCarryPREnv(t, true)
		answer(c)
		value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRCreate, repoParams(t, map[string]any{"run_id": string(c.run.ID), "title": "Fix it",
			"body": "Text", "expected": map[string]string{"branch": "cloudfield/run-x-do-things", "head": carryHead}}))
		if perr != nil {
			t.Fatal(perr)
		}
		var result protocol.RunPRCreateResult
		if err := json.Unmarshal(value, &result); err != nil {
			t.Fatal(err)
		}
		if result.Created || result.Error == "" || result.PullRequest == nil || result.PullRequest.Number != 12 || result.PullRequest.HeadOID != other {
			t.Fatalf("result = %+v; want #12 at %s, not created, with the error", result, other)
		}
		recorded(t, c)
	})
}
