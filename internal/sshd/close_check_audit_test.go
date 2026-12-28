package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A call's audit entry names the first workspace its handler resolved. The
// sessions checked side by side each resolve theirs, so this runs with the
// note a dispatch installs, for the race detector too.
func TestCloseChecksNoteTheFirstSessionsWorkspace(t *testing.T) {
	t.Parallel()
	gh := newPRAnswers(map[int]string{})
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	ctx := t.Context()
	workspaces := []domain.WorkspaceID{e.ws.ID}
	for i := range 3 {
		ws := &domain.Workspace{Name: fmt.Sprintf("other-%d", i), BaseBranch: "main", OwnerID: e.member.ID}
		if err := e.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
		workspaces = append(workspaces, ws.ID)
	}
	ids := []string{"run-missing"}
	number := 0
	for i := range 16 {
		lead := &domain.Run{WorkspaceID: workspaces[(i+1)%len(workspaces)], MemberID: e.member.ID, Task: "lead", Title: fmt.Sprintf("lead-%d", i), Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunCompleted, Branch: fmt.Sprintf("cloudfield/lead-%d", i), BaseBranch: "main"}
		if err := e.db.CreateRun(ctx, lead); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.db.SetRunReview(ctx, lead.ID, domain.ReviewReady, ""); err != nil {
			t.Fatal(err)
		}
		kid := endedSubsession(t, e, lead, fmt.Sprintf("kid-%d", i), "c1", nil)
		number++
		gh.answers[number] = "open"
		recordPR(t, e, kid, number, "open", kid.Branch, "main", time.Now().Add(-time.Hour))
		ids = append(ids, string(lead.ID))
	}
	many, err := json.Marshal(protocol.RunCloseCheckParams{RunIDs: ids})
	if err != nil {
		t.Fatal(err)
	}

	// run.close_check answers in the order asked for.
	note := &auditNote{}
	if _, perr := e.srv.runCloseCheck(context.WithValue(ctx, auditNoteKey{}, note), e.member.ID, many); perr != nil {
		t.Fatal(perr)
	}
	if note.workspace != workspaces[1] {
		t.Errorf("run.close_check noted %q, want the first session's, %q", note.workspace, workspaces[1])
	}
	if _, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodRunCloseCheck, many); perr != nil {
		t.Fatal(perr)
	}

	connector := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, connector: "conn-1", connectorClient: "ChatGPT",
		scopes: []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}})
	raw, perr := e.srv.dispatch(connector, e.member.ID, protocol.MethodRunReviewFinished, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var check protocol.RunReviewFinishedResult
	if err = json.Unmarshal(raw, &check); err != nil || len(check.Runs) != 16 {
		t.Fatalf("run.review_finished = %d sessions (%v), want 16", len(check.Runs), err)
	}
	entries, err := e.db.ListAudit(ctx, store.AuditQuery{ConnectorID: "conn-1", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].WorkspaceID != check.Runs[0].WorkspaceID {
		t.Errorf("audit = %+v, want one entry in the first session's workspace, %q", entries, check.Runs[0].WorkspaceID)
	}
}
