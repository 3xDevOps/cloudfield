package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func newSuggestion(t *testing.T) (*peerPolicyFixture, memstore.Entry) {
	t.Helper()
	f := newPeerMemory(t)
	if err := f.DB.EnableAssistantTeam(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindContext, f.r.Topic, "Use the short queue.")
	w.WorkspaceID, w.Reason, w.ReasonBy = f.r.Workspace, "Release schedule", memstore.ByPerson
	e := mustPut(t, f.DB, f.r.To, w)
	f.finishEmptySearch(t)
	return f, e
}

func (f *peerPolicyFixture) finishEmptySearch(t *testing.T) {
	t.Helper()
	got, err := f.policy.AskShared(t.Context(), f.b, f.r, allowQuote)
	if err != nil || got.ID == "" || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("search %+v, %v", got, err)
	}
}

func (f *peerPolicyFixture) checkSuggestions(t *testing.T, want ...memstore.Entry) {
	t.Helper()
	got, err := f.policy.Suggestions(t.Context(), f.bDevice, f.r.Workspace)
	if err != nil || len(got) != len(want) {
		t.Fatalf("suggestions = %+v, %v, want %d", got, err, len(want))
	}
	for i, e := range want {
		q := peer.Quote{ID: e.ID, Version: strconv.Itoa(e.Version), Body: e.Body, SourceKind: e.SourceKind,
			WrittenBy: e.WrittenBy, UpdatedAt: e.UpdatedAt, Trust: string(memstore.LevelTeam)}
		if got[i] != (peer.Suggestion{Workspace: e.WorkspaceID, Topic: e.Slug, Quote: q}) {
			t.Fatalf("suggestion = %+v, want %s, %s, %+v", got[i], e.WorkspaceID, e.Slug, q)
		}
	}
}

func TestSuggestionOnlyForEligibleMine(t *testing.T) {
	for _, rule := range []string{"workspace", "all workspaces", "slug", "kind", "person only", "private context", "private", "rule", "quarantined", "expired", "end event", "whole quote", "shared"} {
		t.Run(rule, func(t *testing.T) {
			f := newPeerMemory(t)
			if err := f.DB.EnableAssistantTeam(t.Context()); err != nil {
				t.Fatal(err)
			}
			w := personWrite(memstore.KindContext, f.r.Topic, f.r.Topic)
			w.WorkspaceID = f.r.Workspace
			switch rule {
			case "workspace":
				w.WorkspaceID = mustCreateWorkspace(t, f.DB).ID
			case "all workspaces":
				w.WorkspaceID = ""
			case "slug":
				w.Slug += "-other"
			case "kind":
				w.Kind = memstore.KindLesson
			case "person only":
				w.PersonOnly = true
			case "private context":
				w.TouchedPrivate = true
			case "private":
				f.r.Kind, w.Kind = "why", memstore.KindPrivate
			case "rule":
				f.r.Kind, w.Kind = "why", memstore.KindRule
			case "quarantined":
				w.Trust = memstore.LevelOutside
			case "expired":
				w.UntilAt = f.now.Add(-time.Minute)
			case "end event":
				w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: "run-abcdefghjk"}
			case "whole quote":
				w.Body = strings.Repeat("&", 700)
			case "shared":
				w.Share = memstore.ShareShareable
			}
			mustPut(t, f.DB, f.r.To, w)
			f.finishEmptySearch(t)
			f.checkSuggestions(t)
			f.count(t, "peer_request WHERE suggestion_id IS NOT NULL", 0)
		})
	}
}

func TestSuggestionInvisibleToAskerAndResponder(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	f.count(t, "peer_request WHERE suggestion_id IS NOT NULL", 0)
	for _, d := range []peer.Device{f.a, f.admin, {Member: f.r.To}, {Member: f.r.To, ID: f.a.ID}} {
		got, err := f.policy.Suggestions(ctx, d, ws)
		if len(got) != 0 || err != nil && !errors.Is(err, peer.ErrUnavailable) {
			t.Fatalf("suggestions = %+v, %v", got, err)
		}
	}
	f.signed[f.r.To] = false
	if got, err := f.policy.Suggestions(ctx, f.bDevice, ws); len(got) != 0 || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("signed-out pull = %+v, %v", got, err)
	}
	f.signed[f.r.To] = true
	f.count(t, "peer_request WHERE suggestion_id IS NOT NULL", 0)
	f.checkSuggestions(t, e)
	f.count(t, "peer_request WHERE recipient_visible OR answered_by<>''", 0)
	f.count(t, "peer_read WHERE version<>''", 0)
	f.count(t, "peer_answer", 0)
	f.count(t, "peer_hold", 0)
	f.count(t, "assistant_queue", 0)
	f.count(t, "push_cards", 0)
	f.count(t, "push_digest", 0)
}

func TestShareSuggestionChecksDeviceAndVersion(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	resolve := func(d peer.Device, ws domain.WorkspaceID, version int, action string) {
		t.Helper()
		if err := f.policy.ResolveSuggestion(ctx, d, ws, e.ID, version, action); err == nil {
			t.Fatalf("accepted %s from %+v in %s at %d", action, d, ws, version)
		}
	}
	resolve(f.bDevice, ws, e.Version, "share")
	f.checkSuggestions(t, e)
	for _, action := range []string{"share", "dismiss"} {
		resolve(f.a, ws, e.Version, action)
		resolve(peer.Device{Member: f.r.To, ID: f.a.ID}, ws, e.Version, action)
		resolve(f.bDevice, "other", e.Version, action)
		resolve(f.bDevice, ws, -1, action)
		resolve(f.bDevice, ws, e.Version+1, action)
	}
	resolve(f.bDevice, ws, e.Version, "")
	f.checkSuggestions(t, e)
	_, next, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("New text")})
	if err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_request WHERE suggestion_id IS NOT NULL OR suggestion_version IS NOT NULL OR suggestion_disposition IS NOT NULL", 0)
	f.checkSuggestions(t)
	resolve(f.bDevice, ws, e.Version, "share")
	resolve(f.bDevice, ws, next.Version, "share")
}

func TestSuggestionRequiresCurrentPermission(t *testing.T) {
	for _, rule := range []string{"team off", "memory off", "owner signed out", "asker signed out", "device", "temporary", "mute", "ask", "workspace", "access", "retention"} {
		t.Run(rule, func(t *testing.T) {
			f, e := newSuggestion(t)
			ctx, ws := t.Context(), f.r.Workspace
			f.checkSuggestions(t, e)
			var err error
			switch rule {
			case "team off":
				f.DB.memory.team.Store(false)
			case "memory off":
				f.DB.SetAssistantMemory(false)
			case "owner signed out":
				f.signed[f.r.To] = false
			case "asker signed out":
				f.signed[f.b.Member] = false
			case "device":
				err = f.DB.RevokeDevice(ctx, f.bDevice.ID, domain.DeviceApproved)
			case "temporary":
				err = f.DB.SetAssistantTemporary(ctx, f.r.To, true)
			case "mute":
				err = f.policy.SetMute(ctx, f.bDevice, ws, f.b.Member, 0, true)
			case "ask":
				err = f.policy.SetMember(ctx, f.bDevice, ws, 1, "ask", false)
			case "workspace":
				err = f.policy.SetWorkspace(ctx, f.admin, ws, 0, false)
			case "access":
				err = f.DB.RevokeWorkspaceGrant(ctx, ws, f.b.Member, "")
			case "retention":
				f.now = f.now.Add(peerRetention)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"share", "dismiss"} {
				if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, action); !errors.Is(err, peer.ErrUnavailable) {
					t.Fatalf("%s: %v", action, err)
				}
			}
			if got, err := f.policy.Suggestions(ctx, f.bDevice, ws); len(got) != 0 || err != nil && !errors.Is(err, peer.ErrUnavailable) {
				t.Fatalf("suggestions = %+v, %v", got, err)
			}
			f.count(t, "assistant_memory_versions", 1)
		})
	}
}

func TestSuggestionRequiresCommittedEmptySearch(t *testing.T) {
	f := newPeerMemory(t)
	ctx := t.Context()
	if err := f.DB.EnableAssistantTeam(ctx); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
	w.WorkspaceID = f.r.Workspace
	mustPut(t, f.DB, f.r.To, w)
	id := f.reserve(t)
	_, reads := f.lookup(t, id)
	f.checkSuggestions(t)
	if err := f.Finish(ctx, f.b, id, reads, nil); err != nil {
		t.Fatal(err)
	}
	f.checkSuggestions(t)
	f.r.Key, f.now = "next", f.now.Add(time.Hour)
	id = f.reserve(t)
	_, reads = f.lookup(t, id)
	err := f.DB.inTx(ctx, func(tx *sql.Tx) error {
		p, err := f.pending(ctx, tx, f.b, id, nil)
		if err != nil {
			return err
		}
		if err := savePeerReads(ctx, tx, p, reads[:1], f.now); err != nil {
			return err
		}
		if err := markPeerEmpty(ctx, tx, p); err != nil {
			return err
		}
		return closePeer(ctx, tx, p, f.now, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.checkSuggestions(t)
}

func TestSuggestionNeverWaitsOrReplays(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	receipt, fresh, err := f.Reserve(ctx, f.b, f.r)
	if err != nil || fresh || receipt.ID == "" || receipt != (PeerReceipt{ID: receipt.ID, State: "unavailable"}) {
		t.Fatalf("receipt = %+v, %t, %v", receipt, fresh, err)
	}
	f.checkSuggestions(t, e)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); err != nil {
		t.Fatal(err)
	}
	f.checkSuggestions(t)
	f.count(t, "peer_request WHERE suggestion_id IS NOT NULL", 0)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("second share = %v", err)
	}
	if got, fresh, err := f.Reserve(ctx, f.b, f.r); err != nil || fresh || got != receipt {
		t.Fatalf("retry = %+v, %t, %v", got, fresh, err)
	}
	if got, err := f.Result(ctx, f.b, receipt.ID); err != nil || got != receipt {
		t.Fatalf("result = %+v, %v", got, err)
	}
	f.count(t, "peer_request", 1)
	f.count(t, "assistant_memory_versions WHERE change='share' AND changed_by='person'", 1)
	f.r.Key, f.now = "next", f.now.Add(time.Hour)
	f.lookup(t, f.reserve(t), e.ID)
}

func TestSuggestionDismissalFollowsVersion(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	f.r.Key, f.now = "second", f.now.Add(time.Hour)
	f.finishEmptySearch(t)
	f.checkSuggestions(t, e)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "dismiss"); err != nil {
		t.Fatal(err)
	}
	f.r.Key, f.now = "third", f.now.Add(time.Hour)
	f.finishEmptySearch(t)
	f.checkSuggestions(t)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("dismissed version = %v", err)
	}
	f.DB.memory.team.Store(false)
	if _, _, err := f.DB.ForgetMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.PurgeForget, string(f.bDevice.ID), noPurgeCommit); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_suggestion_dismissal", 0)
	f.count(t, "peer_request WHERE suggestion_id IS NOT NULL OR suggestion_version IS NOT NULL OR suggestion_disposition IS NOT NULL", 0)
}

func TestSuggestionDismissalStaysWithNote(t *testing.T) {
	for _, transition := range []string{"mute", "workspace", "member", "request expiry"} {
		t.Run(transition, func(t *testing.T) {
			f, e := newSuggestion(t)
			ctx, ws := t.Context(), f.r.Workspace
			f.checkSuggestions(t, e)
			if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "dismiss"); err != nil {
				t.Fatal(err)
			}
			f.count(t, "peer_request WHERE suggestion_disposition IS NOT NULL", 0)
			if transition == "request expiry" {
				f.now = f.now.Add(peerRetention + time.Hour)
				if err := f.Prune(ctx); err != nil {
					t.Fatal(err)
				}
				f.count(t, "peer_request", 0)
			} else {
				for i, stopped := range []bool{true, false} {
					var err error
					switch transition {
					case "mute":
						err = f.policy.SetMute(ctx, f.bDevice, ws, f.b.Member, int64(i), stopped)
					case "workspace":
						err = f.policy.SetWorkspace(ctx, f.admin, ws, int64(i), !stopped)
					case "member":
						err = f.policy.SetMember(ctx, f.bDevice, ws, int64(i+1), []string{"ask", "automatic"}[i], false)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			f.r.Key, f.now = "again", f.now.Add(time.Hour)
			f.finishEmptySearch(t)
			f.checkSuggestions(t)
			f.count(t, "peer_suggestion_dismissal", 1)
			body := "Use the standard queue."
			_, next, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: &body, ChangedBy: memstore.ByPerson})
			if err != nil {
				t.Fatal(err)
			}
			f.count(t, "peer_suggestion_dismissal", 0)
			f.checkSuggestions(t)
			f.r.Key, f.now = "updated", f.now.Add(time.Hour)
			f.finishEmptySearch(t)
			f.checkSuggestions(t, next)
		})
	}
}

func TestSuggestionRequiresCurrentEligibility(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	f.signed[f.b.Member] = false
	f.checkSuggestions(t)
	f.signed[f.b.Member] = true
	f.checkSuggestions(t, e)
	if err := f.DB.SetAssistantTemporary(ctx, f.b.Member, true); err != nil {
		t.Fatal(err)
	}
	f.checkSuggestions(t)
	for _, action := range []string{"share", "dismiss"} {
		if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, action); !errors.Is(err, peer.ErrUnavailable) {
			t.Fatalf("%s = %v", action, err)
		}
	}
	if err := f.DB.SetAssistantTemporary(ctx, f.b.Member, false); err != nil {
		t.Fatal(err)
	}
	f.checkSuggestions(t, e)
}

func TestSuggestionOffLeavesMemoryAndLookupUnchanged(t *testing.T) {
	f := newPeerMemory(t)
	ctx, ws := t.Context(), f.r.Workspace
	w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
	w.WorkspaceID = ws
	e := mustPut(t, f.DB, f.r.To, w)
	if got, err := f.policy.Suggestions(ctx, f.bDevice, ws); len(got) != 0 || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("off = %+v, %v", got, err)
	}
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("off = %v", err)
	}
	f.count(t, "peer_request", 0)
	f.count(t, "assistant_memory_versions", 1)
	f.count(t, "audit", 2)
}

func TestSuggestionShareRequiresWholePublishedQuote(t *testing.T) {
	f, e := newSuggestion(t)
	ctx, ws := t.Context(), f.r.Workspace
	stamp := e.UpdatedAt.Truncate(time.Second)
	q := peer.Quote{ID: e.ID, Version: "9", Body: "q", SourceKind: e.SourceKind,
		WrittenBy: e.WrittenBy, UpdatedAt: stamp, Trust: string(memstore.LevelTeam)}
	var facts quoteFacts
	raw, _, err := facts.add(q)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("q", 4096-len(raw)+1)
	for e.Version < 9 {
		_, e, err = f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: &body, ChangedBy: memstore.ByPerson})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.DB.db.Exec("UPDATE assistant_memory SET updated_at=? WHERE id=?", stamp.UnixMilli(), e.ID); err != nil {
		t.Fatal(err)
	}
	e.UpdatedAt = stamp
	f.checkSuggestions(t, e)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("share = %v", err)
	}
	f.count(t, "assistant_memory_versions WHERE change='share'", 0)
	f.checkSuggestions(t, e)
}

func TestSuggestionStopsWithMute(t *testing.T) {
	f, e := newSuggestion(t)
	f.checkSuggestions(t, e)
	for i, muted := range []bool{true, false} {
		if err := f.policy.SetMute(t.Context(), f.bDevice, f.r.Workspace, f.b.Member, int64(i), muted); err != nil {
			t.Fatal(err)
		}
	}
	f.checkSuggestions(t)
	f.count(t, "peer_request WHERE suggestion_disposition IS NOT NULL", 0)
}

func TestSuggestionExcludesLateAndDeclinedSearches(t *testing.T) {
	for _, late := range []bool{true, false} {
		f := newPeerMemory(t)
		enableTeamForTest(t, f.DB)
		w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
		w.WorkspaceID = f.r.Workspace
		mustPut(t, f.DB, f.r.To, w)
		check := func(_ context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, reads []peer.Read) error {
			if len(reads) == 0 {
				return nil
			}
			if !late {
				return peer.ErrUnavailable
			}
			f.now = f.now.Add(6 * time.Second)
			return nil
		}
		got, err := f.policy.AskShared(t.Context(), f.b, f.r, check)
		if err != nil || got.State != "unavailable" || got.ExpiresAt != nil {
			t.Fatalf("receipt %+v, %v", got, err)
		}
		f.checkSuggestions(t)
		f.count(t, "peer_request WHERE suggestion_disposition IS NOT NULL", 0)
		f.count(t, "peer_request WHERE state='pending'", 0)
	}
}

func TestSuggestionChecksParticipationBeforeSignIn(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.DB.SetAssistantMemory(true)
	enableTeamForTest(t, f.DB)
	f.policy.SignedIn = func(context.Context, *sql.Tx, domain.MemberID) (bool, error) {
		t.Fatal("checked an unenrolled member's sign-in")
		return false, nil
	}
	f.checkSuggestions(t)
}
