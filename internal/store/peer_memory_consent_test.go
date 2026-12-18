package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
)

func TestPeerShareSelectedVersionAcrossEnable(t *testing.T) {
	for _, choice := range []string{"current", "historical", "selected", "revoked", "expired", "live"} {
		t.Run(choice, func(t *testing.T) {
			f := newPeerMemory(t)
			ctx, owner, device := t.Context(), f.r.To, string(f.bDevice.ID)
			w := personWrite(memstore.KindContext, f.r.Topic, "Short queue")
			w.WorkspaceID = f.r.Workspace
			e := mustPut(t, f.DB, owner, w)
			_, edit, err := f.DB.EditMemoryEntry(ctx, owner, e.ID, e.Version, memstore.Edit{Body: ptr("Long queue")})
			if err != nil {
				t.Fatal(err)
			}
			version := edit.Version
			if choice == "current" {
				version = -1
			}
			if choice == "revoked" {
				if _, err := f.DB.db.ExecContext(ctx, "UPDATE member_devices SET status='revoked' WHERE id=?", device); err != nil {
					t.Fatal(err)
				}
			}
			writeCtx := ctx
			switch choice {
			case "expired":
				writeCtx = WithTeamShareDeadline(ctx, time.Now().Add(-time.Second))
			case "live":
				writeCtx = WithTeamShareDeadline(ctx, time.Now().Add(time.Hour))
			}
			shared, err := f.DB.SetMemoryShare(writeCtx, owner, e.ID, memstore.ShareShareable, version, device)
			if err != nil || shared.Share != memstore.ShareShareable || shared.Version != 3 {
				t.Fatalf("Team off share = %+v, %v", shared, err)
			}
			if choice == "revoked" {
				if _, err := f.DB.db.ExecContext(ctx, "UPDATE member_devices SET status='approved' WHERE id=?", device); err != nil {
					t.Fatal(err)
				}
			}
			if choice == "historical" {
				enableTeamForTest(t, f.DB)
				if _, err = f.DB.db.ExecContext(ctx, `UPDATE assistant_memory_versions SET share_selected=0
					WHERE entry_id=? AND version=?`, e.ID, shared.Version); err != nil {
					t.Fatal(err)
				}
				if q, readErr := f.policy.PreviewMemory(ctx, f.bDevice, f.r.Workspace, e.ID, shared.Version); readErr != nil || q != nil {
					t.Errorf("historical preview = %+v, %v", q, readErr)
				}
			}
			history, err := f.DB.MemoryVersions(ctx, owner, e.ID)
			if err != nil || len(history) != 3 || history[0].Change != memstore.ChangeShare ||
				history[0].Share != memstore.ShareShareable || history[0].Device != device {
				t.Fatalf("share history = %+v, %v", history, err)
			}
			enableTeamForTest(t, f.DB)
			got, err := f.DB.GetMemoryEntry(ctx, owner, e.ID, memstore.AudiencePage)
			if err != nil || got.Version != shared.Version || got.Body != edit.Body {
				t.Fatalf("entry = %+v, %v", got, err)
			}
			id := f.reserve(t)
			if choice == "selected" || choice == "live" {
				f.lookup(t, id, e.ID)
				return
			}
			if got.Share != memstore.ShareMine {
				t.Errorf("Team on share = %s, want mine", got.Share)
			}
			f.lookup(t, id)
			if _, err := f.DB.SetMemoryShare(ctx, owner, e.ID, memstore.ShareShareable, got.Version, device); err != nil {
				t.Fatal(err)
			}
			f.lookup(t, id, e.ID)
		})
	}
}

func TestPeerShareUndoKeepsPersonalHistory(t *testing.T) {
	f := newPeerMemory(t)
	e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Short queue"))
	ctx, owner := t.Context(), f.r.To
	_, edit, err := f.DB.EditMemoryEntry(ctx, owner, e.ID, e.Version, memstore.Edit{Body: ptr("Long queue")})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := f.DB.UndoMemoryWrite(ctx, owner, e.ID, edit.Version, string(f.bDevice.ID))
	if err != nil || restored.Share != memstore.ShareShareable || restored.Body != e.Body {
		t.Fatalf("Team off restore = %+v, %v", restored, err)
	}
	enableTeamForTest(t, f.DB)
	f.lookup(t, f.reserve(t))
}

func TestPeerQuoteTimeAfterSignIn(t *testing.T) {
	for _, stage := range []string{"preview", "lookup", "publication", "cache", "replay"} {
		t.Run(stage, func(t *testing.T) {
			f := newPeerMemory(t)
			enableTeamForTest(t, f.DB)
			ctx := t.Context()
			w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
			w.UntilAt = f.now.Add(time.Minute).Truncate(time.Millisecond)
			f.now = w.UntilAt.Add(-time.Second)
			e := f.share(t, w)
			id := f.reserve(t)
			var answer peer.Answer
			var reads []peer.Read
			if stage != "preview" && stage != "lookup" {
				answer, reads = f.lookup(t, id, e.ID)
				if stage != "publication" {
					if err := f.Finish(ctx, f.b, id, reads, &answer); err != nil {
						t.Fatal(err)
					}
				}
			}
			admission := stage == "lookup" || stage == "cache"
			f.policy.SignedIn = func(_ context.Context, _ *sql.Tx, member domain.MemberID) (bool, error) {
				if member == f.r.To {
					if admission {
						admission = false
					} else {
						f.now = w.UntilAt
					}
				}
				return f.signed[member], nil
			}
			switch stage {
			case "preview":
				if q, err := f.policy.PreviewMemory(ctx, f.bDevice, f.r.Workspace, e.ID, e.Version); err != nil || q != nil {
					t.Fatalf("preview = %+v, %v", q, err)
				}
			case "lookup":
				f.lookup(t, id)
			case "publication":
				if err := f.Finish(ctx, f.b, id, reads, &answer); err != nil {
					t.Fatal(err)
				}
				f.count(t, "peer_answer", 0)
			case "cache", "replay":
				if stage == "cache" {
					f.r.Key = "repeat"
				}
				got, fresh, err := f.Reserve(ctx, f.b, f.r)
				if err != nil || fresh || got.State != "unavailable" || got.Answer != nil {
					t.Fatalf("delivery = %+v, fresh %t, %v", got, fresh, err)
				}
			}
			if !f.now.Equal(w.UntilAt) {
				t.Fatal("expected owner sign-in check at release")
			}
		})
	}
}
