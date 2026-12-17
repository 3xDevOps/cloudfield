package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestAStoredHoldTimeOfACarriedSessionReadsOnlyInsideItsReaders: a
// carried session's status event, replayed from the log by
// workspace.timeline, carries the time its hold began for its owner and
// another member in person and for the owner's Assistant; another
// member's Assistant and a connector of another member read it without.
func TestAStoredHoldTimeOfACarriedSessionReadsOnlyInsideItsReaders(t *testing.T) {
	e := newChangesEnv(t, "")
	ctx := t.Context()
	e.srv.cfg.Carry = carry.NewService(e.db, &carrytest.Marks{}, nil)
	if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{e.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, e.testEnv, "Eve", domain.RoleCollaborator, false)
	held := time.Now().Add(-time.Hour).UTC()
	e.publish(t, e.ws.ID, e.run.ID, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention,
		Reason: domain.SandboxNotStartedReasonPrefix + "held", HeldSince: &held})
	params, err := json.Marshal(protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID)})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who   string
		local *Local
		shown bool
	}{
		{"the owner", e.srv.Local(e.member.ID), true},
		{"Eve", e.srv.Local(eve.ID), true},
		{"the owner's Assistant", e.srv.AssistantLocal(e.member.ID), true},
		{"Eve's Assistant", e.srv.AssistantLocal(eve.ID), false},
		{"Eve's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: eve.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}), false},
	} {
		raw, perr := c.local.Call(ctx, protocol.MethodWorkspaceTimeline, params)
		if perr != nil {
			t.Fatalf("%s: workspace.timeline: %+v", c.who, perr)
		}
		var out struct {
			Events []json.RawMessage `json:"events"`
		}
		if err = json.Unmarshal(raw, &out); err != nil || len(out.Events) == 0 {
			t.Fatalf("%s: workspace.timeline = %s, %v; want the status event", c.who, raw, err)
		}
		if got := strings.Contains(string(raw), `"held_since"`); got != c.shown {
			t.Errorf("%s reads the stored hold time: %v, want %v: %s", c.who, got, c.shown, raw)
		}
	}
}
