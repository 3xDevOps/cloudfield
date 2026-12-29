package store

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/peer"
)

func TestPeerRevocationClosesPendingWork(t *testing.T) {
	for _, rule := range []string{"asker off", "recipient off", "recipient ask", "mute", "workspace off"} {
		t.Run(rule, func(t *testing.T) {
			ctx := t.Context()
			f := newPeerPolicyFixture(t)
			f.enroll(t)
			ws := f.r.Workspace
			original := f.r
			id := f.answer(t)
			f.r.Key = "cached"
			hit, fresh, err := f.Reserve(ctx, f.b, f.r)
			if err != nil || fresh || hit.ID == id || hit.Answer == nil {
				t.Fatalf("cached receipt = %+v, fresh = %t, err = %v", hit, fresh, err)
			}
			f.r.Key, f.r.Topic = "open", "build"
			pending := f.reserve(t)

			reverse := *f.peerFixture
			reverse.b.Member, reverse.r.To = f.r.To, f.b.Member
			reverse.r.Topic = "release"
			reverseID := reverse.answer(t)

			for rev, restore := range []bool{false, true} {
				switch rule {
				case "mute":
					err = f.policy.SetMute(ctx, f.bDevice, ws, f.b.Member, int64(rev), !restore)
				case "workspace off":
					err = f.policy.SetWorkspace(ctx, f.admin, ws, int64(rev), restore)
				default:
					device, mode := f.bDevice, "off"
					if rule == "asker off" {
						device = f.a
					}
					if rule == "recipient ask" {
						mode = "ask"
					}
					if restore {
						mode = "automatic"
					}
					err = f.policy.SetMember(ctx, device, ws, int64(rev+1), mode, false)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !restore {
					var closed bool
					err = f.DB.db.QueryRowContext(ctx, `SELECT state='unavailable' AND expires_at IS NULL AND closed_at IS NOT NULL
						FROM peer_request WHERE id=?`, pending).Scan(&closed)
					if err != nil || !closed {
						t.Fatalf("closed at policy change = %t, err = %v", closed, err)
					}
				}
			}

			err = f.Snapshot(ctx, f.b, pending, func(*sql.Tx, peer.Record) error {
				t.Fatal("only pending work can start a read")
				return nil
			})
			if !errors.Is(err, peer.ErrUnavailable) {
				t.Fatalf("closed request = %v, want unavailable", err)
			}
			for _, request := range []string{id, hit.ID, pending} {
				got, resultErr := f.Result(ctx, f.b, request)
				if resultErr != nil || got != (PeerReceipt{ID: request, State: "unavailable"}) {
					t.Fatalf("result = %+v, err = %v, want unavailable", got, resultErr)
				}
			}
			got, fresh, err := f.Reserve(ctx, f.b, original)
			if err != nil || fresh || got != (PeerReceipt{ID: id, State: "unavailable"}) {
				t.Fatalf("retry = %+v, fresh = %t, err = %v, want unavailable", got, fresh, err)
			}
			next := f.b
			next.Turn = "turn-b"
			original.Key = "new"
			if _, _, err = f.Reserve(ctx, next, original); !errors.Is(err, peer.ErrUnavailable) {
				t.Fatalf("request during cooldown = %v, want unavailable", err)
			}
			back, err := reverse.Result(ctx, reverse.b, reverseID)
			if err != nil {
				t.Fatal(err)
			}
			if rule == "mute" || rule == "recipient ask" {
				if back.Answer == nil {
					t.Fatalf("reverse direction = %+v, want answer", back)
				}
			} else if back != (PeerReceipt{ID: reverseID, State: "unavailable"}) {
				t.Fatalf("reverse direction = %+v, want unavailable", back)
			}
			f.count(t, "peer_answer", 2)
			f.count(t, "peer_read", 2)
			var answered int
			err = f.DB.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM peer_request WHERE state='answered'").Scan(&answered)
			if err != nil || answered != 3 {
				t.Fatalf("answered history = %d, err = %v, want 3", answered, err)
			}
		})
	}
}

func TestPeerMuteBetweenLookupAndFinish(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	ctx := t.Context()
	id := f.reserve(t)
	var reads []peer.Read
	var answer *peer.Answer
	if err := f.Snapshot(ctx, f.b, id, func(_ *sql.Tx, _ peer.Record) error {
		reads, answer = f.evidence()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetMute(ctx, f.bDevice, f.r.Workspace, f.b.Member, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := f.Finish(ctx, f.b, id, reads, answer); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetMute(ctx, f.bDevice, f.r.Workspace, f.b.Member, 1, false); err != nil {
		t.Fatal(err)
	}
	got, err := f.Result(ctx, f.b, id)
	if err != nil || got != (PeerReceipt{ID: id, State: "unavailable"}) {
		t.Fatalf("result %+v, %v", got, err)
	}
	f.count(t, "peer_read", 1)
	f.count(t, "peer_answer", 0)
}
