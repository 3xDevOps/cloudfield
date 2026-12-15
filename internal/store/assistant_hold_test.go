package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func setAssistantOff(t *testing.T, db *DB, member domain.MemberID, off bool) {
	t.Helper()
	ctx := context.Background()
	st, err := db.AssistantSettings(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	st.Off = off
	if err = db.PutAssistantSettings(ctx, member, st); err != nil {
		t.Fatal(err)
	}
}

func TestTurningOffWritesTheHold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)

	if h, err := db.AssistantHold(ctx, m.ID); err != nil || h.Held() {
		t.Fatalf("hold before any turn-off = %+v, %v; want none", h, err)
	}
	setAssistantOff(t, db, m.ID, true)
	first, err := db.AssistantHold(ctx, m.ID)
	if err != nil || !first.Held() || first.Generation != 1 {
		t.Fatalf("hold after turning off = %+v, %v; want held at generation 1", first, err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	on, err := db.AssistantHold(ctx, m.ID)
	if err != nil || !on.Held() || on.Generation != 1 || !on.Since.Equal(first.Since) {
		t.Fatalf("hold after storing off again, then on = %+v, %v; want the first hold kept", on, err)
	}
	st, err := db.AssistantSettings(ctx, m.ID)
	if err != nil || st.HeldSince == nil || !st.HeldSince.Equal(first.Since) {
		t.Fatalf("settings held since = %v, %v; want %v", st.HeldSince, err, first.Since)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, on.Digest(), GrantWriter{By: m.ID, Via: "cli"}); err != nil || !ok {
		t.Fatalf("resume = %v, %v; want resumed", ok, err)
	}
	setAssistantOff(t, db, m.ID, true)
	if again, err := db.AssistantHold(ctx, m.ID); err != nil || !again.Held() || again.Generation != 2 {
		t.Fatalf("hold after turning off again = %+v, %v; want generation 2", again, err)
	}
}

func TestAssistantHoldListsRulesGrantsAndAutoApproval(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	rule, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.start", WorkspaceID: string(w.ID)}, "launch in w", "launch")
	if err != nil {
		t.Fatal(err)
	}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	w2 := mustCreateWorkspace(t, db)
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w2.ID, Capabilities: []GrantCapability{CapObserve}, Writer: phone}); err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-time.Hour)
	w3 := &domain.Workspace{Name: "expired"}
	if err = db.CreateWorkspace(ctx, w3); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w3.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		ExpiresAt: &expired, Writer: phone}); err != nil {
		t.Fatal(err)
	}
	st, err := db.AssistantSettings(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	st.AutoApprove, st.Off = true, true
	if err = db.PutAssistantSettings(ctx, m.ID, st); err != nil {
		t.Fatal(err)
	}
	if _, err = db.PauseDelegates(ctx, m.ID, phone); err != nil {
		t.Fatal(err)
	}
	h, err := db.AssistantHold(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !h.AutoApprove || !h.Paused || len(h.Rules) != 1 || h.Rules[0].ID != rule.ID {
		t.Fatalf("hold = %+v; want auto-approval, the Pause and the rule", h)
	}
	if len(h.Grants) != 1 || h.Grants[0].Grant.ID != g.ID || h.Grants[0].Grant.Version != 1 || h.Grants[0].CeilingVersion != 0 ||
		h.Grants[0].WorkspaceName != w.Name {
		t.Fatalf("held grants = %+v; want only the unexpired grant holding answer.questions at v1, in %s", h.Grants, w.Name)
	}
	if h.Digest() == (AssistantHold{Generation: h.Generation}).Digest() {
		t.Fatal("the digest of a hold with items equals the digest of an empty one")
	}
}

func TestResumeComparesAndClearsInOneTransaction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	var resumed, refused int
	for i := 0; i < 200; i++ {
		setAssistantOff(t, db, m.ID, true)
		setAssistantOff(t, db, m.ID, false)
		shown, err := db.AssistantHold(ctx, m.ID)
		if err != nil || !shown.Held() || len(shown.Grants) != 1 {
			t.Fatalf("round %d: hold = %+v, %v", i, shown, err)
		}
		before := shown.Grants[0].Grant.Version

		var wg sync.WaitGroup
		var got AssistantHold
		var ok bool
		var resumeErr, grantErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			got, ok, resumeErr = db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), phone)
		}()
		go func() {
			defer wg.Done()
			g, grantErr = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
				BaseVersion: before, Writer: phone})
		}()
		wg.Wait()
		if grantErr != nil {
			t.Fatalf("round %d: SetGrant: %v", i, grantErr)
		}
		after, err := db.AssistantHold(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case ok && resumeErr == nil:
			resumed++
			if len(got.Grants) != 1 || got.Grants[0].Grant.Version != before {
				t.Fatalf("round %d: resumed with grants %+v; want only version %d, the one shown", i, got.Grants, before)
			}
			if after.Held() {
				t.Fatalf("round %d: resumed but still held", i)
			}
			resumeSeq, grantSeq := auditSeq(t, db, m.ID, AuditAssistantResume, 0), auditSeq(t, db, m.ID, AuditGrantSet, g.Version)
			if resumeSeq > grantSeq {
				t.Fatalf("round %d: resumed after grant v%d was written; want the clear first", i, g.Version)
			}
		case errors.Is(resumeErr, ErrConflict):
			refused++
			if !after.Held() || after.Generation != shown.Generation {
				t.Fatalf("round %d: refused but the hold is %+v", i, after)
			}
			if len(got.Grants) != 1 || got.Grants[0].Grant.Version != g.Version {
				t.Fatalf("round %d: refused with grants %+v; want the new version %d", i, got.Grants, g.Version)
			}
		default:
			t.Fatalf("round %d: resume = %v, %v", i, ok, resumeErr)
		}
	}
	t.Logf("resumed %d, refused %d", resumed, refused)
}

// auditSeq returns the seq of member's newest security entry for method,
// with grant version version when it is not 0.
func auditSeq(t *testing.T, db *DB, member domain.MemberID, method string, version int) int64 {
	t.Helper()
	entries, err := db.ListAudit(context.Background(), AuditQuery{Member: member, Method: method, Security: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if version == 0 || e.GrantVersion == version {
			return e.Seq
		}
	}
	t.Fatalf("no %s entry at version %d", method, version)
	return 0
}

func TestResumeRefusesAnEarlierHoldsDigest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	first, err := db.AssistantHold(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, first.Digest(), GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume with the first hold's digest = %v, %v; want ErrConflict", ok, err)
	}
	if h, err := db.AssistantHold(ctx, m.ID); err != nil || !h.Held() {
		t.Fatalf("hold after a refused resume = %+v, %v; want still held", h, err)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, mustCreateMember(t, db).ID, first.Digest(), GrantWriter{Via: "cli"}); ok || err != nil {
		t.Fatalf("resume with nothing held = %v, %v; want not resumed, no error", ok, err)
	}
}

func TestMembersStoredOffStartHeld(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, len(migrations)-1)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('off', 'Ada', ?, '#e6194b', 'admin', 1), ('on', 'Grace', ?, '#3cb44b', 'collaborator', 1);
		INSERT INTO assistant_settings (member_id, assistant_off, updated_at) VALUES ('off', 1, 1), ('on', 0, 1);
	`, testKey(t, "off"), testKey(t, "on")); err != nil {
		_ = raw.Close()
		t.Fatalf("seed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	if h, err := db.AssistantHold(ctx, "off"); err != nil || !h.Held() || h.Generation != 1 {
		t.Fatalf("member stored off: hold = %+v, %v; want held", h, err)
	}
	if h, err := db.AssistantHold(ctx, "on"); err != nil || h.Held() {
		t.Fatalf("member stored on: hold = %+v, %v; want none", h, err)
	}
}
