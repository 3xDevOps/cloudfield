package coord

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarriedMailReadsAsTheLineOutsideItsTree: mail a carried session
// sends reads as the line in the inbox of a session outside its tree, even
// one of its owner's; an uncarried session's mail reads as sent.
func TestCarriedMailReadsAsTheLineOutsideItsTree(t *testing.T) {
	h := newHarness(t, 3)
	ctx := t.Context()
	carried, outside, plain := h.run(0), h.run(1), h.run(2)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	for from, body := range map[domain.RunID]string{carried: "quokka findings", plain: "plain findings"} {
		if _, err := h.svc.Send(ctx, from, sendParams(outside, body)); err != nil {
			t.Fatalf("send from %s: %v", from, err)
		}
	}
	got, err := h.svc.Inbox(ctx, outside, protocol.CoordInboxParams{})
	if err != nil {
		t.Fatalf("inbox: %v", err)
	}
	want := map[string]string{string(carried): carry.HiddenLineNoName, string(plain): "plain findings"}
	if len(got.Messages) != 2 {
		t.Fatalf("inbox = %+v, want both messages", got.Messages)
	}
	for _, m := range got.Messages {
		if m.Body != want[m.FromRunID] {
			t.Errorf("mail from %s reads %q, want %q", m.FromRunID, m.Body, want[m.FromRunID])
		}
	}
}

// TestARelayedNoticeReadsByItsSourceRun: a notice relayed about a carried
// session reads as the line in the inbox of a session outside its tree and
// as written in the session's own; a reply to it never reaches that
// session.
func TestARelayedNoticeReadsByItsSourceRun(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	carried, outside := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	const notice = "Cloudfield: watch relays a notice: quokka finished"
	for _, to := range []domain.RunID{outside, carried} {
		if _, err := h.svc.NotifyRun(ctx, to, to, carried, notice, "wat-relay", "relay:"+string(to)); err != nil {
			t.Fatalf("relay to %s: %v", to, err)
		}
	}
	for run, want := range map[domain.RunID]string{outside: carry.HiddenLineNoName, carried: notice} {
		got, err := h.svc.Inbox(ctx, run, protocol.CoordInboxParams{})
		if err != nil {
			t.Fatalf("inbox of %s: %v", run, err)
		}
		if len(got.Messages) != 1 || got.Messages[0].Body != want {
			t.Fatalf("inbox of %s = %+v, want one notice reading %q", run, got.Messages, want)
		}
		if run != outside {
			continue
		}
		if _, rerr := h.svc.Reply(ctx, outside, protocol.CoordReplyParams{QuestionID: got.Messages[0].ID, Body: "quokka reply", IdempotencyKey: "relay-reply"}); rerr == nil {
			t.Fatal("a reply to a relayed notice was accepted")
		}
	}
	page, err := h.db.ListRunMessages(ctx, store.RunMessageFilter{WorkspaceID: h.workspace, RunID: carried})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if m.FromRun != carried {
			t.Errorf("session %s wrote %q to the relayed session", m.FromRun, m.Body)
		}
	}
}

type fixedWaits struct{ wait domain.RunWait }

func (f fixedWaits) Wait(domain.RunID, domain.RunActivity) *domain.RunWait {
	w := f.wait
	return &w
}

// TestACarriedPeersWaitReadsAsTheLineOutsideItsTree: in coord.status a
// session outside a carried session's tree reads the line in place of the
// carried session's wait; the carried session reads an uncarried peer's
// wait as written.
func TestACarriedPeersWaitReadsAsTheLineOutsideItsTree(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	carried, outside := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	h.svc.cfg.Waits = fixedWaits{domain.RunWait{Kind: domain.WaitFault, Detail: "pr:acme/quokka#7 errored", Error: "quokka error"}}
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	for _, c := range []struct{ reader, peer domain.RunID }{{outside, carried}, {carried, outside}} {
		st, err := h.svc.Status(ctx, c.reader)
		if err != nil {
			t.Fatalf("status of %s: %v", c.reader, err)
		}
		want := "pr:acme/quokka#7 errored: quokka error"
		if c.peer == carried {
			want = carry.HiddenLineNoName
		}
		i := slices.IndexFunc(st.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(c.peer) })
		if i < 0 || st.Peers[i].Wait != want {
			t.Errorf("%s reads its peer %s as %+v, want the wait %q", c.reader, c.peer, st.Peers, want)
		}
	}
}

// TestACarriedPeersFilesAreLeftOutOfStatusOutsideItsTree: coord.status of
// a session outside a carried session's tree names none of the files the
// two overlap on; the carried session reads an uncarried peer's files.
func TestACarriedPeersFilesAreLeftOutOfStatusOutsideItsTree(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	carried, outside := h.run(0), h.run(1)
	h.peers.pair(carried, outside, "quokka.go")
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	for _, c := range []struct{ reader, peer domain.RunID }{{outside, carried}, {carried, outside}} {
		st, err := h.svc.Status(ctx, c.reader)
		if err != nil {
			t.Fatalf("status of %s: %v", c.reader, err)
		}
		i := slices.IndexFunc(st.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(c.peer) })
		if i < 0 || st.Peers[i].State != protocol.CoordPeerActive {
			t.Fatalf("%s lists %+v, want its overlapping peer %s", c.reader, st.Peers, c.peer)
		}
		p := st.Peers[i]
		named := len(p.Files) == 1 && p.Files[0] == "quokka.go" && p.FileTotal == 1
		if hidden := c.peer == carried; hidden == named || hidden && (len(p.Files) != 0 || p.FileTotal != 0 || p.FilesTruncated) {
			t.Errorf("%s reads its peer %s's files as %v (total %d, truncated %v)", c.reader, c.peer, p.Files, p.FileTotal, p.FilesTruncated)
		}
	}
}

// TestAFinishedCarriedPeerReadsByTheReadRuleInARefusal: mail from a
// session outside a carried session's tree to it once it has finished is
// refused with its reason as the line and no branch its agent named.
func TestAFinishedCarriedPeerReadsByTheReadRuleInARefusal(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	carried, outside := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	h.peers.pair(outside, carried, "src/auth.go")
	if err := h.db.SetRunCheckout(ctx, carried, "/checkouts/carried", "cloudfield/quokka-branch"); err != nil {
		t.Fatalf("set checkout: %v", err)
	}
	if _, err := h.db.UpdateRunStatus(ctx, carried, domain.RunFailed, domain.BlockedReasonPrefix+"quokka reason", "", nil, nil); err != nil {
		t.Fatalf("end the carried session: %v", err)
	}
	_, rpcErr := h.svc.Send(ctx, outside, sendParams(carried, "one more thing"))
	want := "coord.send: session " + string(carried) + " has finished (failed: " + carry.HiddenLineNoName + ") and reads no mail"
	if rpcErr == nil || rpcErr.Code != protocol.CodeUnavailable || rpcErr.Message != want {
		t.Errorf("send from outside the tree = %v, want CodeUnavailable %q", rpcErr, want)
	}
}
