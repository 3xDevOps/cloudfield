package sshd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// TestAHeldCarriedSessionsStatusTimeIsItsHoldOnlyInsideItsReaders: run.get
// and run.list give a carried session held for its owner the time its
// hold began for its owner and another member in person and for the
// owner's Assistant; another member's Assistant and connector read the
// time of its last status change.
func TestAHeldCarriedSessionsStatusTimeIsItsHoldOnlyInsideItsReaders(t *testing.T) {
	e := newChangesEnv(t, "")
	ctx := t.Context()
	e.srv.cfg.Carry = carry.NewService(e.db, &carrytest.Marks{}, nil)
	if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{e.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, e.testEnv, "Eve", domain.RoleCollaborator, false)
	stamp, err := e.db.HoldRunForOwner(ctx, e.run.ID, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+"held",
		domain.ActivityNeedsYou, nil, nil, "machine")
	if err != nil || stamp.HeldSince == nil {
		t.Fatalf("hold the session: %+v, %v", stamp, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err = e.db.UpdateRunStatus(ctx, e.run.ID, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+"still held",
		domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	run, err := e.db.GetRun(ctx, e.run.ID)
	if err != nil || run.StatusChangedAt == nil {
		t.Fatalf("the held session: %+v, %v", run, err)
	}
	heldAt, changedAt := stamp.HeldSince.UTC().Format(time.RFC3339), run.StatusChangedAt.UTC().Format(time.RFC3339)
	if heldAt == changedAt {
		t.Fatalf("the hold and the status change share the time %s", heldAt)
	}
	for _, c := range []struct {
		who   string
		local *Local
		want  string
	}{
		{"the owner", e.srv.Local(e.member.ID), heldAt},
		{"Eve", e.srv.Local(eve.ID), heldAt},
		{"the owner's Assistant", e.srv.AssistantLocal(e.member.ID), heldAt},
		{"Eve's Assistant", e.srv.AssistantLocal(eve.ID), changedAt},
		{"Eve's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: eve.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}), changedAt},
	} {
		for method, params := range map[string]any{
			protocol.MethodRunGet:  protocol.RunIDParams{RunID: string(e.run.ID)},
			protocol.MethodRunList: protocol.RunListParams{IDs: []string{string(e.run.ID)}},
		} {
			raw, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			reply, perr := c.local.Call(ctx, method, raw)
			if perr != nil {
				t.Fatalf("%s: %s: %+v", c.who, method, perr)
			}
			var out struct {
				Run  *protocol.Run  `json:"run"`
				Runs []protocol.Run `json:"runs"`
			}
			if err = json.Unmarshal(reply, &out); err != nil {
				t.Fatal(err)
			}
			if out.Run != nil {
				out.Runs = append(out.Runs, *out.Run)
			}
			i := slices.IndexFunc(out.Runs, func(r protocol.Run) bool { return r.ID == string(e.run.ID) })
			if i < 0 || out.Runs[i].StatusChangedAt == nil || *out.Runs[i].StatusChangedAt != c.want {
				t.Errorf("%s reads the held session in %s as %s; want its status time %s", c.who, method, reply, c.want)
			}
		}
	}
}
