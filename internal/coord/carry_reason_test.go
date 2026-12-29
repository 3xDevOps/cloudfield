package coord

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestACarriedPeersStatusReasonReadsByTheReadRule: in coord.status, in
// child.list and in the refusal of mail to a finished session, a session
// outside a carried session's tree reads the line in place of a status
// reason that holds the session's words, and one the server wrote as
// written. A session of the tree reads both as written, and so does every
// session while the tree is not carried.
func TestACarriedPeersStatusReasonReadsByTheReadRule(t *testing.T) {
	for _, tc := range []struct {
		reason   string
		status   domain.RunStatus
		activity domain.RunActivity
		wrote    bool
	}{
		{"agent exited 2: quokka boom", domain.RunFailed, "", true},
		{"agent exited 2", domain.RunFailed, "", false},
		{"enhanced session failed: open the agent conversation: restore conversation quokka: EOF", domain.RunNeedsAttention, domain.ActivityDisconnected, true},
		{"wait broken: pr:acme/quokka#7:checks resolved, but the agent was not woken", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"wait broken: mail from another session arrived at 2026-11-29 03:12 UTC and started no turn", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
		{"turn ended: quokka", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"turn ended: max_tokens", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
		{"Usage limit reached on Ada's account; the session is on Grace's account and its conversation could not be restored: EOF; stderr: quokka panic", domain.RunNeedsAttention, domain.ActivityNeedsYou, true},
		{"Usage limit reached on Ada's account; the session is on Grace's account and its conversation could not be restored: EOF", domain.RunNeedsAttention, domain.ActivityNeedsYou, false},
	} {
		for _, carried := range []bool{true, false} {
			h := newHarness(t, 2)
			ctx := t.Context()
			peer, outside := h.run(0), h.run(1)
			h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
			if carried {
				if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{peer}, "dev-test", time.Now()); err != nil {
					t.Fatalf("carry the tree: %v", err)
				}
			}
			h.start()
			h.peers.pair(outside, peer, "src/auth.go")
			if _, err := h.db.UpdateRunStatus(ctx, peer, tc.status, tc.reason, tc.activity, nil, nil); err != nil {
				t.Fatal(err)
			}
			want, hidden := tc.reason, carried && tc.wrote
			if hidden {
				want = carry.HiddenLineNoName
			}
			if tc.status.Terminal() {
				_, perr := h.svc.Send(ctx, outside, sendParams(peer, "one more thing"))
				refusal := "coord.send: session " + string(peer) + " has finished (failed: " + want + ") and reads no mail"
				if perr == nil || perr.Message != refusal {
					t.Errorf("carried %v: send to the finished session = %v, want %q", carried, perr, refusal)
				}
			} else {
				st, perr := h.svc.Status(ctx, outside)
				if perr != nil {
					t.Fatalf("status: %v", perr)
				}
				i := slices.IndexFunc(st.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(peer) })
				if i < 0 || st.Peers[i].Reason != want || st.Peers[i].ReasonRedacted != hidden {
					t.Errorf("carried %v: coord.status = %+v, want the peer's reason %q (redacted %v)", carried, st.Peers, want, hidden)
				}
			}
			for _, r := range []struct {
				who    string
				reader domain.RunID
				want   string
				hidden bool
			}{{"a session outside the tree", outside, want, hidden}, {"a session of the tree", peer, tc.reason, false}} {
				list := protocol.ChildListResult{Children: []protocol.Child{{RunID: string(peer), Error: tc.reason}}}
				read, perr := h.svc.readResult(ctx, r.reader, protocol.MethodChildList, socketMethods[protocol.MethodChildList], list)
				if perr != nil {
					t.Fatal(perr)
				}
				got := read.(protocol.ChildListResult)
				if got.Children[0].Error != r.want || got.Children[0].ErrorRedacted != r.hidden {
					t.Errorf("carried %v: %s reads the error %q (redacted %v) in child.list, want %q (%v)", carried, r.who,
						got.Children[0].Error, got.Children[0].ErrorRedacted, r.want, r.hidden)
				}
			}
		}
	}
}

// A pull request's check names, returned in the report of a session outside
// the carried tree that wrote them, read as that session's text.
func TestAResolvedPullRequestsDetailReadsByTheReadRule(t *testing.T) {
	h := newHarness(t, 2)
	writer, outside := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(t.Context(), h.runs[0].MemberID, []domain.RunID{writer}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	for reader, want := range map[domain.RunID]string{outside: carry.HiddenLineNoName, writer: "failing checks: quokka"} {
		result := protocol.CoordReportResult{Resolved: []protocol.WaitCondition{{Repo: "acme/app", Number: 7, Detail: "failing checks: quokka", SourceRunID: string(writer)}}}
		out, perr := h.svc.readResult(t.Context(), reader, protocol.MethodCoordReport, socketMethods[protocol.MethodCoordReport], result)
		if perr != nil {
			t.Fatal(perr)
		}
		if got := out.(protocol.CoordReportResult).Resolved[0].Detail; got != want {
			t.Errorf("%s reads %q, want %q", reader, got, want)
		}
	}
}
