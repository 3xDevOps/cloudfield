package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestACarriedSessionsStatusReasonReadsByKind: in run.get, run.children,
// insights.get, changes.list, workspace.timeline and attention.list another
// member's Assistant reads the marked line in place of a carried session's
// status reason that holds the session's words, and one the server wrote as
// written. People, the owner's Assistant and every reader of an ordinary
// session read each reason as written.
func TestACarriedSessionsStatusReasonReadsByKind(t *testing.T) {
	const line = carry.HiddenLineNoName
	for _, tc := range []struct {
		name, reason string
		status       domain.RunStatus
		activity     domain.RunActivity
		wrote        bool
	}{
		{"an exit with the agent's last line", "agent exited 2: quokka boom", domain.RunFailed, "", true},
		{"an exit code alone", "agent exited 2", domain.RunFailed, "", false},
		{"a restore error that names a conversation", "enhanced session failed: open the agent conversation: restore conversation quokka: EOF", domain.RunNeedsAttention, domain.ActivityDisconnected, true},
		{"a broken wait's condition", "wait broken: pr:acme/quokka#7:checks resolved, but the agent was not woken", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"a stall on a condition", "wait broken: pr:acme/quokka#7:checks resolved; the agent was told at 2026-11-29 03:12 UTC and started no turn", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"a stall on mail", "wait broken: mail from another session arrived at 2026-11-29 03:12 UTC and started no turn", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
		{"a stall behind a turn", "Stalled: a queued message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
		{"a turn's stop reason of the agent's own", "turn ended: quokka", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"a turn's stop reason of the protocol's", "turn ended: max_tokens", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
		{"a restore error with the agent's output", "Usage limit reached on Ada's account; the session is on Grace's account and its conversation could not be restored: EOF; stderr: quokka panic", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"a restore error of the server's", "Usage limit reached on Ada's account; the session is on Grace's account and its conversation could not be restored: EOF", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newChangesEnv(t, "")
			ctx := t.Context()
			e.srv.cfg.Carry = carry.NewService(e.db, &carrytest.Marks{}, nil)
			_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
			now := time.Now().UTC()
			var finished *time.Time
			if tc.status.Terminal() {
				finished = &now
			}
			session := func(carried bool) *domain.Run {
				t.Helper()
				run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
				if err := e.store.CreateRun(ctx, run); err != nil {
					t.Fatal(err)
				}
				if carried {
					if _, err := e.db.AdoptCarriedTrees(ctx, e.member.ID, []domain.RunID{run.ID}, "dev-test", now); err != nil {
						t.Fatalf("carry the tree: %v", err)
					}
				}
				if _, err := e.store.UpdateRunStatus(ctx, run.ID, tc.status, tc.reason, tc.activity, nil, finished); err != nil {
					t.Fatal(err)
				}
				e.publish(t, e.ws.ID, run.ID, events.RunStatusPayload{From: domain.RunRunning, To: tc.status, Activity: tc.activity, Reason: tc.reason})
				return run
			}
			carried, ordinary := session(true), session(false)
			for _, r := range []struct {
				who     string
				local   *Local
				outside bool
			}{
				{"the owner", e.srv.Local(e.member.ID), false},
				{"the owner's Assistant", e.srv.AssistantLocal(e.member.ID), false},
				{"Bob", e.srv.Local(bob.ID), false},
				{"Bob's Assistant", e.srv.AssistantLocal(bob.ID), true},
			} {
				call := func(method string, params, out any) {
					t.Helper()
					raw, err := json.Marshal(params)
					if err != nil {
						t.Fatal(err)
					}
					res, perr := r.local.Call(ctx, method, raw)
					if perr != nil {
						t.Fatalf("%s: %s: %v", r.who, method, perr)
					}
					if err = json.Unmarshal(res, out); err != nil {
						t.Fatal(err)
					}
				}
				for _, run := range []*domain.Run{carried, ordinary} {
					want, marked := tc.reason, false
					if run == carried && r.outside && tc.wrote {
						want, marked = line, true
					}
					check := func(method, got string, redacted bool) {
						t.Helper()
						if got != want || redacted != marked {
							t.Errorf("%s reads the reason (carried %v) in %s as %q (redacted %v), want %q (%v)", r.who, run == carried, method, got, redacted, want, marked)
						}
					}
					var got protocol.RunResult
					call(protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)}, &got)
					check(protocol.MethodRunGet, got.Run.Reason, got.Run.ReasonRedacted)

					e.srv.cfg.Services.Children = listedChildren{children: []protocol.Child{{RunID: string(run.ID), Error: tc.reason}}}
					var children protocol.RunChildrenResult
					call(protocol.MethodRunChildren, protocol.RunChildrenParams{RunID: string(run.ID)}, &children)
					check(protocol.MethodRunChildren, children.Children[0].Error, children.Children[0].ErrorRedacted)

					var changes protocol.ChangesListResult
					call(protocol.MethodChangesList, protocol.ChangesListParams{RunID: string(run.ID), Kinds: []string{protocol.ChangeKindStatus}}, &changes)
					if len(changes.Changes) != 1 || changes.Changes[0].Untrusted == nil {
						t.Fatalf("%s: changes.list = %+v, want the one status change", r.who, changes.Changes)
					}
					check(protocol.MethodChangesList, changes.Changes[0].Untrusted.Reason, changes.Changes[0].Untrusted.ReasonRedacted)

					var history protocol.WorkspaceTimelineResult
					call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), RunID: string(run.ID)}, &history)
					var status events.RunStatusPayload
					if len(history.Events) != 1 || json.Unmarshal(history.Events[0].Payload, &status) != nil {
						t.Fatalf("%s: workspace.timeline = %+v, want the one status event", r.who, history.Events)
					}
					check(protocol.MethodWorkspaceTimeline, status.Reason, status.ReasonRedacted)

					if finished == nil {
						continue
					}
					var insights protocol.InsightsResult
					call(protocol.MethodInsightsGet, protocol.InsightsParams{Scope: protocol.InsightsScopeEveryone, TimeZone: "UTC",
						From: now.Add(-time.Hour).Format(time.RFC3339), To: now.Add(time.Hour).Format(time.RFC3339)}, &insights)
					found := false
					for _, recent := range insights.Recent {
						if recent.RunID == string(run.ID) {
							found = true
							check(protocol.MethodInsightsGet, recent.Reason, recent.ReasonRedacted)
						}
					}
					if !found {
						t.Errorf("%s: insights.get lists no row of the session: %+v", r.who, insights.Recent)
					}
				}
			}

			written := attentionItems(t, e.testEnv, e.member.ID, protocol.AttentionListParams{})
			agent, _ := assistantItems(t, e.testEnv, e.member.ID)
			if finished != nil {
				if len(written)+len(agent) != 0 {
					t.Fatalf("ended sessions appear in attention: %+v, %+v", written, agent)
				}
				return
			}
			for _, run := range []*domain.Run{carried, ordinary} {
				if strings.Contains(written[run.ID].Reason, "quokka") != tc.wrote || agent[run.ID].Reason != written[run.ID].Reason {
					t.Errorf("the owner reads the item %q and their Assistant %q, want both as written", written[run.ID].Reason, agent[run.ID].Reason)
				}
				if err := e.db.TransferRun(ctx, run.ID, bob.ID); err != nil {
					t.Fatal(err)
				}
			}
			person := attentionItems(t, e.testEnv, bob.ID, protocol.AttentionListParams{})
			agent, _ = assistantItems(t, e.testEnv, bob.ID)
			for _, run := range []*domain.Run{carried, ordinary} {
				want := written[run.ID].Reason
				if person[run.ID].Reason != want {
					t.Errorf("Bob reads the item %q (carried %v), want %q", person[run.ID].Reason, run == carried, want)
				}
				if run == carried && tc.wrote {
					want = line
				}
				if want == "" || agent[run.ID].Reason != want {
					t.Errorf("Bob's Assistant reads the item %q (carried %v), want %q", agent[run.ID].Reason, run == carried, want)
				}
			}
		})
	}
}
