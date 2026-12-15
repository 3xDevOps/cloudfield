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

func setAutoApprove(t *testing.T, db *DB, member domain.MemberID, on bool) {
	t.Helper()
	ctx := context.Background()
	st, err := db.AssistantSettings(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	st.AutoApprove = on
	if err = db.PutAssistantSettings(ctx, member, st); err != nil {
		t.Fatal(err)
	}
}

func mustHold(t *testing.T, db *DB, member domain.MemberID, reach []domain.WorkspaceID) AssistantHold {
	t.Helper()
	h, err := db.AssistantHold(context.Background(), member, reach)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestTurningOffWritesTheHold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	setAutoApprove(t, db, m.ID, true)

	if h := mustHold(t, db, m.ID, nil); h.Held() {
		t.Fatalf("hold before any turn-off = %+v; want none", h)
	}
	setAssistantOff(t, db, m.ID, true)
	first := mustHold(t, db, m.ID, nil)
	if !first.Held() || first.Generation != 1 {
		t.Fatalf("hold after turning off = %+v; want held at generation 1", first)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	on := mustHold(t, db, m.ID, nil)
	if !on.Held() || on.Generation != 1 || !on.Since.Equal(first.Since) {
		t.Fatalf("hold after storing off again, then on = %+v; want the first hold kept", on)
	}
	st, err := db.AssistantSettings(ctx, m.ID)
	if err != nil || st.HeldSince == nil || !st.HeldSince.Equal(first.Since) {
		t.Fatalf("settings held since = %v, %v; want %v", st.HeldSince, err, first.Since)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, on.Digest(), nil, GrantWriter{By: m.ID, Via: "cli"}); err != nil || !ok {
		t.Fatalf("resume = %v, %v; want resumed", ok, err)
	}
	setAssistantOff(t, db, m.ID, true)
	if again := mustHold(t, db, m.ID, nil); !again.Held() || again.Generation != 2 {
		t.Fatalf("hold after turning off again = %+v; want generation 2", again)
	}
}

func TestTurningOnLiftsOnlyAHoldThatKeepsNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)

	setAssistantOff(t, db, m.ID, true)
	if h := mustHold(t, db, m.ID, nil); !h.Held() {
		t.Fatalf("hold after turning off = %+v; want held", h)
	}
	setAssistantOff(t, db, m.ID, false)
	if h := mustHold(t, db, m.ID, nil); h.Held() {
		t.Fatalf("hold after turning on with nothing kept = %+v; want lifted", h)
	}
	auditSeq(t, db, m.ID, AuditAssistantResume, 0)

	setAssistantOff(t, db, m.ID, true)
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve},
		Writer: GrantWriter{By: m.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, false)
	h := mustHold(t, db, m.ID, nil)
	if !h.Held() || h.Generation != 2 || len(h.Grants) != 1 {
		t.Fatalf("hold after a grant was added while off, then on = %+v; want generation 2 held with the grant", h)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, "", nil, GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume without the digest = %v, %v; want ErrConflict", ok, err)
	}
}

func TestResumeRefusesWhileTheAssistantIsOff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	setAutoApprove(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, true)
	h := mustHold(t, db, m.ID, nil)
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, h.Digest(), nil, GrantWriter{By: m.ID, Via: "cli"})
	if ok || !errors.Is(err, ErrAssistantOff) || got.Held() || got.AutoApprove {
		t.Fatalf("resume while off = %+v, %v, %v; want ErrAssistantOff and nothing read", got, ok, err)
	}
	if after := mustHold(t, db, m.ID, nil); !after.Held() || after.Generation != h.Generation {
		t.Fatalf("hold after a resume while off = %+v; want kept", after)
	}
}

func TestAssistantHoldListsEveryGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	answers, observe, revoked := mustCreateWorkspace(t, db), mustCreateWorkspace(t, db), mustCreateWorkspace(t, db)
	rule, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.start", WorkspaceID: string(answers.ID)}, "launch in w", "launch")
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range []domain.WorkspaceID{answers.ID, revoked.ID} {
		if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: ws, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: observe.ID, Capabilities: []GrantCapability{CapObserve}, Writer: phone}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.RevokeGrant(ctx, m.ID, revoked.ID, phone); err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-time.Hour)
	ex := &domain.Workspace{Name: "expired"}
	if err = db.CreateWorkspace(ctx, ex); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: ex.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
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
	h := mustHold(t, db, m.ID, nil)
	if h.Member != m.ID || !h.AutoApprove || !h.Paused || len(h.Rules) != 1 || h.Rules[0].ID != rule.ID {
		t.Fatalf("hold = %+v; want the member, auto-approval, the Pause and the rule", h)
	}
	names := map[domain.WorkspaceID]string{}
	for _, hg := range h.Grants {
		if !hg.Reached {
			t.Fatalf("grant %+v not reached with every workspace in reach", hg)
		}
		names[hg.Grant.Workspace] = hg.WorkspaceName
	}
	if len(h.Grants) != 4 || names[answers.ID] != answers.Name || names[observe.ID] != observe.Name ||
		names[revoked.ID] != revoked.Name || names[ex.ID] != ex.Name {
		t.Fatalf("held grants = %+v; want the answering, observe-only, revoked and expired grants", h.Grants)
	}
	if h.Digest() == (AssistantHold{Member: m.ID, Generation: h.Generation}).Digest() {
		t.Fatal("the digest of a hold with items equals the digest of an empty one")
	}
}

func TestResumeDigestNamesTheMember(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	for _, m := range []domain.MemberID{a.ID, b.ID} {
		setAutoApprove(t, db, m, true)
		setAssistantOff(t, db, m, true)
		setAssistantOff(t, db, m, false)
	}
	ha := mustHold(t, db, a.ID, nil)
	if _, ok, err := db.ResumeAssistantHold(ctx, b.ID, ha.Digest(), nil, GrantWriter{By: b.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume of b with a's digest = %v, %v; want ErrConflict", ok, err)
	}
	for _, m := range []domain.MemberID{a.ID, b.ID} {
		if h := mustHold(t, db, m, nil); !h.Held() {
			t.Fatalf("hold of %s after a refused resume = %+v; want kept", m, h)
		}
	}
}

func TestResumeListsAWorkspaceOutOfReachByGrantOnly(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	admin := GrantWriter{By: m.ID, Via: "cli"}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		Writer: GrantWriter{By: m.ID, Via: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)

	none := []domain.WorkspaceID{}
	out := mustHold(t, db, m.ID, none)
	if len(out.Grants) != 1 || out.Grants[0].Reached || out.Grants[0].WorkspaceName != "" || out.Grants[0].CeilingVersion != 0 ||
		out.Grants[0].Grant.ID != g.ID {
		t.Fatalf("grant out of reach = %+v; want the grant alone, without its workspace's name or ceiling", out.Grants)
	}
	if _, err = db.SetCeiling(ctx, w.ID, []GrantCapability{CapObserve}, 0, admin); err != nil {
		t.Fatal(err)
	}
	if again := mustHold(t, db, m.ID, none); again.Digest() != out.Digest() {
		t.Fatal("a ceiling change in a workspace out of reach changed the digest")
	}
	in := mustHold(t, db, m.ID, []domain.WorkspaceID{w.ID})
	if !in.Grants[0].Reached || in.Grants[0].WorkspaceName != w.Name || in.Grants[0].CeilingVersion != 1 || in.Digest() == out.Digest() {
		t.Fatalf("grant back in reach = %+v; want its workspace's name, ceiling v1 and another digest", in.Grants)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, out.Digest(), []domain.WorkspaceID{w.ID}, GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume with the out-of-reach digest once in reach = %v, %v; want ErrConflict", ok, err)
	}
}

func TestResumeRefusesWhenOneInputChanged(t *testing.T) {
	t.Parallel()
	phone := func(m domain.MemberID) GrantWriter { return GrantWriter{By: m, Via: "dashboard"} }
	changes := map[string]func(t *testing.T, db *DB, m domain.MemberID, w domain.WorkspaceID, rule string){
		"ceiling": func(t *testing.T, db *DB, m domain.MemberID, w domain.WorkspaceID, _ string) {
			if _, err := db.SetCeiling(context.Background(), w, []GrantCapability{CapObserve}, 0, phone(m)); err != nil {
				t.Fatal(err)
			}
		},
		"rule added": func(t *testing.T, db *DB, m domain.MemberID, w domain.WorkspaceID, _ string) {
			if _, err := db.AddAssistantRule(context.Background(), m, AssistantRuleKey{Method: "run.kill", WorkspaceID: string(w)}, "stop in w", "stop"); err != nil {
				t.Fatal(err)
			}
		},
		"rule deleted": func(t *testing.T, db *DB, m domain.MemberID, _ domain.WorkspaceID, rule string) {
			if err := db.DeleteAssistantRule(context.Background(), m, rule); err != nil {
				t.Fatal(err)
			}
		},
		"auto-approval": func(t *testing.T, db *DB, m domain.MemberID, _ domain.WorkspaceID, _ string) {
			setAutoApprove(t, db, m, false)
		},
		"pause": func(t *testing.T, db *DB, m domain.MemberID, _ domain.WorkspaceID, _ string) {
			if _, err := db.PauseDelegates(context.Background(), m, phone(m)); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			ctx := context.Background()
			w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
			rule, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.start", WorkspaceID: string(w.ID)}, "launch in w", "launch")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone(m.ID)}); err != nil {
				t.Fatal(err)
			}
			setAutoApprove(t, db, m.ID, true)
			setAssistantOff(t, db, m.ID, true)
			setAssistantOff(t, db, m.ID, false)
			reach := []domain.WorkspaceID{w.ID}
			shown := mustHold(t, db, m.ID, reach)

			change(t, db, m.ID, w.ID, rule.ID)

			got, ok, err := db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), reach, phone(m.ID))
			if ok || !errors.Is(err, ErrConflict) || got.Digest() == shown.Digest() {
				t.Fatalf("resume after the change = %v, %v; want ErrConflict with another digest", ok, err)
			}
			if after := mustHold(t, db, m.ID, reach); !after.Held() || after.Generation != shown.Generation {
				t.Fatalf("hold after the refused resume = %+v; want generation %d kept", after, shown.Generation)
			}
			entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Method: AuditAssistantResume, Security: true, Limit: 10})
			if err != nil || len(entries) != 0 {
				t.Fatalf("resume audit entries = %+v, %v; want none", entries, err)
			}
		})
	}
}

func TestResumeRefusesARevokedGrantSetAgain(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	if _, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.start", WorkspaceID: string(w.ID)}, "launch in w", "launch"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone}); err != nil {
		t.Fatal(err)
	}
	gone, err := db.RevokeGrant(ctx, m.ID, w.ID, phone)
	if err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	shown := mustHold(t, db, m.ID, nil)
	if len(shown.Grants) != 1 || !shown.Grants[0].Grant.Revoked {
		t.Fatalf("held grants = %+v; want the revoked grant", shown.Grants)
	}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve}, BaseVersion: gone.Version, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), nil, phone)
	if ok || !errors.Is(err, ErrConflict) || len(got.Grants) != 1 || got.Grants[0].Grant.Version != g.Version {
		t.Fatalf("resume after the revoked grant was set again = %+v, %v, %v; want ErrConflict listing v%d", got.Grants, ok, err, g.Version)
	}
	if after := mustHold(t, db, m.ID, nil); !after.Held() {
		t.Fatalf("hold after the refused resume = %+v; want kept", after)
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
		shown := mustHold(t, db, m.ID, nil)
		if !shown.Held() || len(shown.Grants) != 1 {
			t.Fatalf("round %d: hold = %+v", i, shown)
		}
		before := shown.Grants[0].Grant.Version

		var wg sync.WaitGroup
		var got AssistantHold
		var ok bool
		var resumeErr, grantErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			got, ok, resumeErr = db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), nil, phone)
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
		after := mustHold(t, db, m.ID, nil)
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
	setAutoApprove(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	first := mustHold(t, db, m.ID, nil)
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, first.Digest(), nil, GrantWriter{By: m.ID, Via: "cli"}); err != nil || !ok {
		t.Fatalf("resume of the first hold = %v, %v; want resumed", ok, err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, first.Digest(), nil, GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume with the first hold's digest = %v, %v; want ErrConflict", ok, err)
	}
	if h := mustHold(t, db, m.ID, nil); !h.Held() {
		t.Fatalf("hold after a refused resume = %+v; want still held", h)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, mustCreateMember(t, db).ID, first.Digest(), nil, GrantWriter{Via: "cli"}); ok || err != nil {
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
	if h := mustHold(t, db, "off", nil); !h.Held() || h.Generation != 1 {
		t.Fatalf("member stored off: hold = %+v; want held", h)
	}
	if h := mustHold(t, db, "on", nil); h.Held() {
		t.Fatalf("member stored on: hold = %+v; want none", h)
	}
}
