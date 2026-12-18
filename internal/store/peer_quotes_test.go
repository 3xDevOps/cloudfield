package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func allowQuote(_ context.Context, _ *sql.Tx, b peer.Binding, p peer.Record, _, _ permissions.Actor, _ []peer.Read) error {
	if b != p.Binding {
		return peer.ErrUnavailable
	}
	return nil
}

func TestTeamOffSkipsSharedLookup(t *testing.T) {
	f := newPeerMemory(t)
	f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	deny := func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		t.Fatal("read while off")
		return nil
	}
	for _, rule := range []string{"team off", "no caller", "memory off"} {
		var check PeerCheck = deny
		switch rule {
		case "no caller":
			enableTeamForTest(t, f.DB)
			check = nil
		case "memory off":
			f.DB.SetAssistantMemory(false)
		}
		got, err := f.policy.AskShared(t.Context(), f.b, f.r, check)
		if err != nil || got.State != "unavailable" || got.Answer != nil {
			t.Fatalf("%s: %+v %v", rule, got, err)
		}
		f.count(t, "peer_request", 0)
	}
}

func TestResponderOffUsesOnlyQuotes(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	f.r.Kind = "why"
	f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	got, err := f.policy.AskShared(t.Context(), f.b, f.r, allowQuote)
	if err != nil || got.State != "answered" || got.AnsweredBy != "server" || got.Answer == nil || !strings.Contains(string(got.Answer.Facts), `"body":"Queue"`) {
		t.Fatalf("answer %+v, %v", got, err)
	}
	f.count(t, "peer_read", 2)
	f.count(t, "assistant_queue", 0)
}

func TestUnshareRacingReplyAndReplay(t *testing.T) {
	for _, before := range []bool{true, false} {
		f := newPeerMemory(t)
		ctx := t.Context()
		enableTeamForTest(t, f.DB)
		e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
		unshare := func() {
			if _, err := f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareMine, e.Version, string(f.bDevice.ID)); err != nil {
				t.Fatal(err)
			}
		}
		if before {
			id := f.reserve(t)
			a, reads := f.lookup(t, id, e.ID)
			unshare()
			if err := f.Finish(ctx, f.b, id, reads, &a); err != nil {
				t.Fatal(err)
			}
		} else {
			got, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
			if err != nil || got.Answer == nil {
				t.Fatalf("initial: %+v %v", got, err)
			}
			unshare()
		}
		got, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
		if err != nil || got.State != "unavailable" || got.Answer != nil {
			t.Fatalf("before=%t: %+v %v", before, got, err)
		}
		f.count(t, "peer_answer", 0)
	}
}

func TestSharedLookupDeadlineClosesWithoutWaiting(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	check := func(ctx context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("expected lookup deadline")
		}
		if len(reads) > 0 {
			f.now = f.now.Add(5 * time.Second)
		}
		return nil
	}
	got, err := f.policy.AskShared(t.Context(), f.b, f.r, check)
	if err != nil || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("%+v, %v", got, err)
	}
	f.count(t, "peer_answer", 0)
	f.count(t, "push_cards", 0)
}

func TestSharedLookupChargesAuthorizedTurns(t *testing.T) {
	for _, recipient := range []string{"participant", "absent"} {
		t.Run(recipient, func(t *testing.T) {
			f := newPeerMemory(t)
			enableTeamForTest(t, f.DB)
			f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
			if recipient == "absent" {
				f.r.To = "other"
			}
			deny := func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
				return peer.ErrUnavailable
			}
			got, err := f.policy.AskShared(t.Context(), f.b, f.r, deny)
			if err != nil || got != (PeerReceipt{State: "unavailable"}) {
				t.Fatalf("declined turn = %+v, %v", got, err)
			}
			f.count(t, "peer_request", 0)
			f.count(t, "audit WHERE method IN ('assistant.peer.pending','assistant.peer.unavailable')", 0)
			got, err = f.policy.AskShared(t.Context(), f.b, f.r, allowQuote)
			if err != nil || got.ID == "" || (got.Answer != nil) != (recipient == "participant") {
				t.Fatalf("authorized turn = %+v, %v", got, err)
			}
			f.count(t, "peer_request", 1)
		})
	}
}

func TestSharedLookupCallerOwnsOnlyTheirTurn(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	ctx := t.Context()
	got, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
	if err != nil || got.Answer == nil {
		t.Fatalf("initial %+v, %v", got, err)
	}
	other := f.b
	other.Turn = "other"
	got, err = f.policy.AskShared(ctx, other, f.r, allowQuote)
	if err != nil || got.Answer != nil || got.State != "unavailable" {
		t.Fatalf("other turn %+v, %v", got, err)
	}
	got, err = f.policy.AskShared(ctx, f.b, f.r, allowQuote)
	if err != nil || got.Answer == nil {
		t.Fatalf("original turn %+v, %v", got, err)
	}
}

func TestSharedLookupEmptyReturnsUnavailable(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	got, err := f.policy.AskShared(t.Context(), f.b, f.r, allowQuote)
	if err != nil || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("%+v, %v", got, err)
	}
	f.count(t, "peer_read", 2)
	f.count(t, "peer_answer", 0)
}

func TestPeerPreviewChecksParticipationBeforeSignIn(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.DB.SetAssistantMemory(true)
	enableTeamForTest(t, f.DB)
	f.policy.SignedIn = func(context.Context, *sql.Tx, domain.MemberID) (bool, error) {
		t.Fatal("checked an unenrolled member's sign-in")
		return false, nil
	}
	q, err := f.policy.PreviewMemory(t.Context(), f.bDevice, f.r.Workspace, "mem-a", 1)
	if q != nil || err != nil {
		t.Fatalf("preview = %+v, %v", q, err)
	}
}

func TestSharedLookupAuthorizesTurnBeforeKeyResult(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx := t.Context()
	first, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
	if err != nil || first.State != "unavailable" || first.ID == "" {
		t.Fatalf("empty lookup: %+v, %v", first, err)
	}
	deny := func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return peer.ErrUnavailable
	}
	other := f.b
	other.Turn = "other"
	for _, b := range []peer.Binding{f.b, other} {
		for _, use := range []string{"same", "changed", "new"} {
			req := f.r
			switch use {
			case "changed":
				req.Topic = "next"
			case "new":
				req.Key = "another"
			}
			got, askErr := f.policy.AskShared(ctx, b, req, deny)
			if askErr != nil || got != (PeerReceipt{State: "unavailable"}) {
				t.Errorf("turn %s, key %s: %+v, %v", b.Turn, use, got, askErr)
			}
		}
	}
	f.count(t, "peer_request", 1)
}
