package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
)

func (f *peerFixture) sharedEntry(t *testing.T) memstore.Entry {
	t.Helper()
	return f.sharedEntryWithDevice(t, "phone")
}

func (f *peerFixture) sharedEntryWithDevice(t *testing.T, deviceID string) memstore.Entry {
	t.Helper()
	w := personWrite(memstore.KindContext, "queue", "Use the short queue.")
	w.WorkspaceID = f.r.Workspace
	e := mustPut(t, f.DB, f.r.To, w)
	entry, err := f.DB.SetMemoryShare(t.Context(), f.r.To, e.ID, memstore.ShareShareable, e.Version, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// A reply can use an observation without citing it. Its cached copy
// depends on the same observation as the original.
func (f *peerFixture) derivedAnswers(t *testing.T, method, target, version string) []string {
	t.Helper()
	ctx := t.Context()
	f.r.Kind = "decision"
	id := f.reserve(t)
	reads, answer := f.evidence()
	reads = append(reads, peer.Read{Method: method, Target: target, Version: version, AsMember: f.b.Member, At: f.now})
	if err := f.Finish(ctx, f.b, id, reads, answer); err != nil {
		t.Fatal(err)
	}
	f.r.Key = "repeat"
	reuse, fresh, err := f.Reserve(ctx, f.b, f.r)
	if err != nil || fresh || reuse.Answer == nil || reuse.ID == id {
		t.Fatalf("reused answer %+v, fresh %t, %v", reuse, fresh, err)
	}
	return []string{id, reuse.ID}
}

func (f *peerFixture) checkWithdrawn(t *testing.T, ids []string) {
	t.Helper()
	f.count(t, "peer_answer", 0)
	for _, id := range ids {
		var revoked bool
		if err := f.DB.db.QueryRow("SELECT revoked FROM peer_request WHERE id=?", id).Scan(&revoked); err != nil || !revoked {
			t.Fatalf("revoked %s = %t, %v", id, revoked, err)
		}
		got, err := f.Result(t.Context(), f.b, id)
		if err != nil || got != (PeerReceipt{ID: id, State: "unavailable"}) {
			t.Fatalf("result %+v, %v", got, err)
		}
	}
	got, fresh, err := f.Reserve(t.Context(), f.b, f.r)
	if err != nil || fresh || got != (PeerReceipt{ID: ids[1], State: "unavailable"}) {
		t.Fatalf("retry %+v, fresh %t, %v", got, fresh, err)
	}
}

func TestForgetPurgesEveryDerivedAnswerWithTeamOff(t *testing.T) {
	for _, change := range []string{"unshare", "edit", "retire", "forget", "tombstone", "workspace access"} {
		t.Run(change, func(t *testing.T) {
			f := newPeerFixture(t)
			ctx := t.Context()
			e := f.sharedEntry(t)
			ids := f.derivedAnswers(t, "assistant.memory.shared", e.ID, strconv.Itoa(e.Version))
			var err error
			switch change {
			case "unshare":
				_, err = f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareMine, e.Version, "phone")
			case "edit":
				_, _, err = f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("Use the long queue.")})
			case "retire":
				_, err = f.DB.ReviewMemoryEntry(ctx, f.r.To, e.ID, "retire", e.Version, "phone")
			case "forget":
				_, _, err = f.DB.ForgetMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.PurgeForget, "phone", noPurgeCommit)
			case "tombstone":
				_, err = f.DB.ApplyPreferenceTombstones(ctx, []string{e.ID}, nil)
			case "workspace access":
				err = f.DB.RevokeWorkspaceGrant(ctx, f.r.Workspace, f.r.To, "")
			}
			if err != nil {
				t.Fatal(err)
			}
			f.checkWithdrawn(t, ids)
		})
	}
}

func TestPeerSourceRevocationCommitsWithForget(t *testing.T) {
	f := newPeerFixture(t)
	e := f.sharedEntry(t)
	ids := f.derivedAnswers(t, "assistant.memory.shared", e.ID, strconv.Itoa(e.Version))
	stop := errors.New("cancel forget")
	f.DB.RegisterMemoryPurgeHook(func(_ context.Context, tx *sql.Tx, _ domain.MemberID, _ []memstore.PurgedEntry) error {
		var rows int
		if err := tx.QueryRow("SELECT count(*) FROM peer_answer").Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("answers in forget transaction: %d, %v", rows, err)
		}
		return stop
	})
	if _, _, err := f.DB.ForgetMemoryEntry(t.Context(), f.r.To, e.ID, e.Version, memstore.PurgeForget, "phone", noPurgeCommit); !errors.Is(err, stop) {
		t.Fatalf("forget: %v", err)
	}
	for _, id := range ids {
		if got, err := f.Result(t.Context(), f.b, id); err != nil || got.Answer == nil {
			t.Fatalf("answer after rollback %+v, %v", got, err)
		}
	}
}

func TestTeamNoteDeletePurgesStoredQuotes(t *testing.T) {
	for _, change := range []string{"delete", "supersede", "bulk", "session", "pinned session"} {
		t.Run(change, func(t *testing.T) {
			f := newPeerFixture(t)
			ctx := t.Context()
			run := mustCreateRun(t, f.DB, f.r.Workspace, f.r.To, domain.RunCompleted)
			m := mustAddNote(t, f.DB, &Memory{WorkspaceID: f.r.Workspace, RunID: run.ID, AuthorID: f.r.To, Kind: MemoryDecision, Body: "Use the short queue."})
			if change == "pinned session" {
				if _, err := f.DB.PinMemory(ctx, f.r.Workspace, m.ID, f.r.To, "", nil); err != nil {
					t.Fatal(err)
				}
			}
			ids := f.derivedAnswers(t, "memory.search", m.ID, strconv.FormatInt(m.UpdatedAt.UnixNano(), 10))
			var err error
			switch change {
			case "delete":
				err = f.DB.DeleteMemory(ctx, f.r.Workspace, m.ID, f.r.To, nil)
			case "supersede":
				next := &Memory{WorkspaceID: f.r.Workspace, AuthorID: f.r.To, Source: MemoryFromMember, Kind: MemoryDecision, Body: "Use the long queue."}
				_, _, err = f.DB.SupersedeMemory(ctx, m.ID, next, false, nil, nil)
			case "bulk":
				_, err = f.DB.DeleteMemoryByRun(ctx, f.r.Workspace, run.ID, f.r.To, nil)
			case "session", "pinned session":
				err = f.DB.DeleteRun(ctx, run.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.checkWithdrawn(t, ids)
		})
	}
}

func TestTeamShareRequiresSelectedVersion(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx := t.Context()
	w := personWrite(memstore.KindContext, f.r.Topic, "Short queue")
	w.WorkspaceID = f.r.Workspace
	e := mustPut(t, f.DB, f.r.To, w)
	_, next, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("Long queue")})
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{-1, 0, e.Version} {
		if _, shareErr := f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareShareable, version, string(f.bDevice.ID)); !errors.Is(shareErr, ErrConflict) {
			t.Fatalf("version %d = %v", version, shareErr)
		}
	}
	f.count(t, "assistant_memory_versions WHERE change='share'", 0)
	if _, err = f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareShareable, next.Version, string(f.bDevice.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestChangedBodyNeedsNewShare(t *testing.T) {
	for _, change := range []string{"edit", "put", "workspace", "restore"} {
		t.Run(change, func(t *testing.T) {
			f := newPeerPolicyFixture(t)
			ctx := t.Context()
			f.DB.SetAssistantMemory(true)
			enableTeamForTest(t, f.DB)
			e := f.sharedEntryWithDevice(t, string(f.bDevice.ID))
			var updated memstore.Entry
			var err error
			switch change {
			case "edit":
				_, updated, err = f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("Change queues.")})
			case "put":
				w := personWrite(e.Kind, e.Slug, "Use the long queue.")
				w.WorkspaceID, w.ExpectedVersion = f.r.Workspace, e.Version
				updated, err = f.DB.PutMemoryEntry(ctx, f.r.To, w)
			case "workspace":
				other := &domain.Workspace{Name: "second"}
				if err = f.DB.CreateWorkspace(ctx, other); err != nil {
					t.Fatal(err)
				}
				if err = f.DB.GrantWorkspace(ctx, other.ID, f.r.To, ""); err != nil {
					t.Fatal(err)
				}
				_, updated, err = f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{WorkspaceID: &other.ID})
			case "restore":
				shared, shareErr := f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareShareable, e.Version, string(f.bDevice.ID))
				if shareErr != nil {
					t.Fatal(shareErr)
				}
				updated, err = f.DB.UndoMemoryWrite(ctx, f.r.To, e.ID, shared.Version, "phone")
			}
			if err != nil || updated.Share != memstore.ShareMine {
				t.Fatalf("new version share = %s, %v", updated.Share, err)
			}
			versions, err := f.DB.MemoryVersions(ctx, f.r.To, e.ID)
			if err != nil || len(versions) == 0 || versions[0].Share != memstore.ShareMine {
				t.Fatalf("version history %+v, %v", versions, err)
			}
		})
	}
}

func TestPeerOffKeepsMemoryShareOnEdit(t *testing.T) {
	f := newPeerFixture(t)
	f.DB.SetAssistantMemory(true)
	e := f.sharedEntry(t)
	_, edited, err := f.DB.EditMemoryEntry(t.Context(), f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("Change queues.")})
	if err != nil || edited.Share != memstore.ShareShareable || edited.Version != e.Version+1 {
		t.Fatalf("memory edit %+v, %v", edited, err)
	}
	f.count(t, "peer_read", 0)
	f.count(t, "peer_request", 0)
}

func enableTeamForTest(t *testing.T, db *DB) {
	t.Helper()
	if err := db.EnableAssistantTeam(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTeamReenableAfterOfflineEdit(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.DB.SetAssistantMemory(true)
	ctx := t.Context()
	e := f.sharedEntryWithDevice(t, string(f.bDevice.ID))
	_, edited, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{Body: ptr("Try another queue.")})
	if err != nil || edited.Share != memstore.ShareShareable {
		t.Fatalf("Team off: %s, %v", edited.Share, err)
	}
	enableTeamForTest(t, f.DB)
	got, err := f.DB.GetMemoryEntry(ctx, f.r.To, e.ID, memstore.AudiencePage)
	if err != nil || got.Share != memstore.ShareMine {
		t.Fatalf("Team on: %s, %v", got.Share, err)
	}
	if _, err = f.DB.SetMemoryShare(ctx, f.r.To, got.ID, memstore.ShareShareable, got.Version, string(f.a.ID)); err == nil {
		t.Fatal("share requires the owner's device")
	}
	shared, err := f.DB.SetMemoryShare(ctx, f.r.To, got.ID, memstore.ShareShareable, got.Version, string(f.bDevice.ID))
	if err != nil {
		t.Fatal(err)
	}
	enableTeamForTest(t, f.DB)
	got, err = f.DB.GetMemoryEntry(ctx, f.r.To, e.ID, memstore.AudiencePage)
	if err != nil || got.Share != memstore.ShareShareable || got.Version != shared.Version {
		t.Fatalf("current personal share: %s, version %d, %v", got.Share, got.Version, err)
	}
}

func TestTeamRulesStayPersonalAcrossPreferenceEdits(t *testing.T) {
	f := newPeerPolicyFixture(t)
	ctx := t.Context()
	p := Preference{MemberID: f.r.To, WorkspaceID: string(f.r.Workspace), Text: "Prefer table output", Enabled: true, Source: "settings"}
	if err := f.DB.AddPreference(ctx, &p); err != nil {
		t.Fatal(err)
	}
	f.DB.SetAssistantMemory(true)
	if err := f.DB.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	shared, err := f.DB.SetMemoryShare(ctx, f.r.To, p.ID, memstore.ShareShareable, 1, string(f.bDevice.ID))
	if err != nil {
		t.Fatal(err)
	}
	enableTeamForTest(t, f.DB)
	if _, err = f.DB.SetMemoryShare(ctx, f.r.To, p.ID, memstore.ShareShareable, shared.Version, string(f.bDevice.ID)); err == nil {
		t.Fatal("rules stay personal")
	}
	if _, _, err = f.DB.UpdatePreference(ctx, f.r.To, p.ID, func(v *Preference) error {
		v.Text = "Prefer short tables"
		return nil
	}, noCommit); err != nil {
		t.Fatal(err)
	}
	edited, err := f.DB.GetMemoryEntry(ctx, f.r.To, p.ID, memstore.AudiencePage)
	if err != nil || edited.Body != "Prefer short tables" || edited.Share != memstore.ShareMine {
		t.Fatalf("edited preference %+v, %v", edited, err)
	}
}

func TestTeamDisabledAtRestartLeavesNoPendingNeed(t *testing.T) {
	f := newPeerFixture(t)
	id := f.reserve(t)
	if err := f.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Result(t.Context(), f.b, id)
	if err != nil || got.State != "unavailable" || got.Answer != nil || got.ExpiresAt != nil {
		t.Fatalf("restart receipt = %+v, %v", got, err)
	}
}
