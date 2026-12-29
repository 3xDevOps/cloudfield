package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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

func mustHold(t *testing.T, db *DB, member domain.MemberID) AssistantHold {
	t.Helper()
	h, err := db.AssistantHold(context.Background(), member)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// reachedWorkspace creates a workspace member reaches.
func reachedWorkspace(t *testing.T, db *DB, member domain.MemberID) *domain.Workspace {
	t.Helper()
	w := mustCreateWorkspace(t, db)
	if err := db.GrantWorkspace(context.Background(), w.ID, member, ""); err != nil {
		t.Fatal(err)
	}
	return w
}

// resumeEntries are member's resume audit entries, newest first.
func resumeEntries(t *testing.T, db *DB, member domain.MemberID) []*AuditEntry {
	t.Helper()
	entries, err := db.ListAudit(context.Background(), AuditQuery{Member: member, Method: AuditAssistantResume, Security: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestTurningOffWritesTheHold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	setAutoApprove(t, db, m.ID, true)

	if h := mustHold(t, db, m.ID); h.Held() {
		t.Fatalf("hold before any turn-off = %+v; want none", h)
	}
	setAssistantOff(t, db, m.ID, true)
	first := mustHold(t, db, m.ID)
	if !first.Held() || first.Generation != 1 {
		t.Fatalf("hold after turning off = %+v; want held at generation 1", first)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	on := mustHold(t, db, m.ID)
	if !on.Held() || on.Generation != 1 || !on.Since.Equal(first.Since) {
		t.Fatalf("hold after storing off again, then on = %+v; want the first hold kept", on)
	}
	st, err := db.AssistantSettings(ctx, m.ID)
	if err != nil || st.HeldSince == nil || !st.HeldSince.Equal(first.Since) {
		t.Fatalf("settings held since = %v, %v; want %v", st.HeldSince, err, first.Since)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, on.Digest(), GrantWriter{By: m.ID, Via: "cli"}); err != nil || !ok {
		t.Fatalf("resume = %v, %v; want resumed", ok, err)
	}
	setAssistantOff(t, db, m.ID, true)
	if again := mustHold(t, db, m.ID); !again.Held() || again.Generation != 2 {
		t.Fatalf("hold after turning off again = %+v; want generation 2", again)
	}
}

func TestTurningOnLiftsOnlyAHoldThatKeepsNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)

	setAssistantOff(t, db, m.ID, true)
	if h := mustHold(t, db, m.ID); !h.Held() {
		t.Fatalf("hold after turning off = %+v; want held", h)
	}
	setAssistantOff(t, db, m.ID, false)
	if h := mustHold(t, db, m.ID); h.Held() {
		t.Fatalf("hold after turning on with nothing kept = %+v; want lifted", h)
	}
	if e := resumeEntries(t, db, m.ID); len(e) != 1 || e[0].GrantID != "" || e[0].GrantVersion != 0 {
		t.Fatalf("resume entries = %+v; want one naming no grant", e)
	}

	setAssistantOff(t, db, m.ID, true)
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve},
		Writer: GrantWriter{By: m.ID, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, false)
	h := mustHold(t, db, m.ID)
	if !h.Held() || h.Generation != 2 || len(h.Grants) != 1 {
		t.Fatalf("hold after a grant was added while off, then on = %+v; want generation 2 held with the grant", h)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, "", GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume without the digest = %v, %v; want ErrConflict", ok, err)
	}
}

// Turning on writes the switch, the lifted hold and its audit entry in one
// transaction: when the entry cannot be written, the switch stays off and
// the hold stands.
func TestTurningOnLiftsTheHoldWithItsAuditEntryOrNotAtAll(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := mustCreateMember(t, db)
	setAssistantOff(t, db, m.ID, true)
	if _, err = db.db.Exec(`CREATE TRIGGER refuse_resume_entry BEFORE INSERT ON audit WHEN NEW.method = 'assistant.resume'
		BEGIN SELECT RAISE(ABORT, 'no resume entry'); END`); err != nil {
		t.Fatal(err)
	}
	st, err := db.AssistantSettings(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	st.Off = false
	if err = db.PutAssistantSettings(context.Background(), m.ID, st); err == nil {
		t.Fatal("turning on stored with the audit entry refused")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	st, err = db.AssistantSettings(context.Background(), m.ID)
	if err != nil || !st.Off {
		t.Fatalf("settings after the refused turn-on = %+v, %v; want off", st, err)
	}
	if h := mustHold(t, db, m.ID); !h.Held() {
		t.Fatalf("hold after the refused turn-on = %+v; want held", h)
	}
}

func TestResumeRefusesWhileTheAssistantIsOff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	setAutoApprove(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, true)
	h := mustHold(t, db, m.ID)
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, h.Digest(), GrantWriter{By: m.ID, Via: "cli"})
	if ok || !errors.Is(err, ErrAssistantOff) || got.Held() || got.AutoApprove {
		t.Fatalf("resume while off = %+v, %v, %v; want ErrAssistantOff and nothing read", got, ok, err)
	}
	if after := mustHold(t, db, m.ID); !after.Held() || after.Generation != h.Generation {
		t.Fatalf("hold after a resume while off = %+v; want kept", after)
	}
}

func TestAssistantHoldListsEveryGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	answers, observe, revoked := reachedWorkspace(t, db, m.ID), reachedWorkspace(t, db, m.ID), reachedWorkspace(t, db, m.ID)
	expired, unreached := reachedWorkspace(t, db, m.ID), mustCreateWorkspace(t, db)
	rule, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.start", WorkspaceID: string(answers.ID)}, "launch in w", "launch")
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range []domain.WorkspaceID{answers.ID, revoked.ID, unreached.ID} {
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
	past := time.Now().Add(-time.Hour)
	if _, err = db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: expired.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		ExpiresAt: &past, Writer: phone}); err != nil {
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
	h := mustHold(t, db, m.ID)
	if h.Member != m.ID || !h.AutoApprove || !h.Paused || len(h.Rules) != 1 || h.Rules[0].Rule.ID != rule.ID || !h.Rules[0].Reached {
		t.Fatalf("hold = %+v; want the member, auto-approval, the Pause and the rule", h)
	}
	got := map[domain.WorkspaceID]HeldGrant{}
	for _, hg := range h.Grants {
		got[hg.Grant.Workspace] = hg
	}
	if len(h.Grants) != 5 || !got[answers.ID].Reached || !got[observe.ID].Reached || !got[revoked.ID].Grant.Revoked ||
		!got[expired.ID].Expired || got[answers.ID].Expired || got[unreached.ID].Reached || got[unreached.ID].WorkspaceName != "" {
		t.Fatalf("held grants = %+v; want the answering, observe-only, revoked, expired and unreached grants", h.Grants)
	}

	setAssistantOff(t, db, m.ID, false)
	for i, hg := range h.Grants {
		without := h
		without.Grants = slices.Delete(slices.Clone(h.Grants), i, i+1)
		if without.Digest() == h.Digest() {
			t.Fatalf("digest without the grant in %s equals the digest with it", hg.Grant.Workspace)
		}
		if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, without.Digest(), phone); ok || !errors.Is(err, ErrConflict) {
			t.Fatalf("resume with a digest that omits the grant in %s = %v, %v; want ErrConflict", hg.Grant.Workspace, ok, err)
		}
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
	ha := mustHold(t, db, a.ID)
	if _, ok, err := db.ResumeAssistantHold(ctx, b.ID, ha.Digest(), GrantWriter{By: b.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume of b with a's digest = %v, %v; want ErrConflict", ok, err)
	}
	for _, m := range []domain.MemberID{a.ID, b.ID} {
		if h := mustHold(t, db, m); !h.Held() {
			t.Fatalf("hold of %s after a refused resume = %+v; want kept", m, h)
		}
	}
}

// Reach is read from the member's workspace access in the hold's own
// transaction: a grant out of reach carries neither name nor ceiling, and
// access given back changes the digest.
func TestResumeReadsReachWithTheHold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
	writer := GrantWriter{By: m.ID, Via: "cli"}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: writer})
	if err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	in := mustHold(t, db, m.ID)

	if err = db.RevokeWorkspaceGrant(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	out, ok, err := db.ResumeAssistantHold(ctx, m.ID, in.Digest(), writer)
	if ok || !errors.Is(err, ErrConflict) || len(out.Grants) != 1 || out.Grants[0].Reached || out.Grants[0].WorkspaceName != "" ||
		out.Grants[0].CeilingVersion != 0 || out.Grants[0].Grant.ID != g.ID {
		t.Fatalf("resume once out of reach = %+v, %v, %v; want ErrConflict with the grant alone", out.Grants, ok, err)
	}
	if _, err = db.SetCeiling(ctx, w.ID, []GrantCapability{CapObserve}, 0, writer); err != nil {
		t.Fatal(err)
	}
	if again := mustHold(t, db, m.ID); again.Digest() != out.Digest() {
		t.Fatal("a ceiling change in a workspace out of reach changed the digest")
	}
	if err = db.GrantWorkspace(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	back, ok, err := db.ResumeAssistantHold(ctx, m.ID, out.Digest(), writer)
	if ok || !errors.Is(err, ErrConflict) || !back.Grants[0].Reached || back.Grants[0].WorkspaceName != w.Name || back.Grants[0].CeilingVersion != 1 {
		t.Fatalf("resume once back in reach = %+v, %v, %v; want ErrConflict with the name and ceiling v1", back.Grants, ok, err)
	}
	if h := mustHold(t, db, m.ID); !h.Held() || h.Generation != in.Generation {
		t.Fatalf("hold after the refused resumes = %+v; want kept", h)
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
		"workspace access": func(t *testing.T, db *DB, m domain.MemberID, w domain.WorkspaceID, _ string) {
			if err := db.RevokeWorkspaceGrant(context.Background(), w, m, ""); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			ctx := context.Background()
			m := mustCreateMember(t, db)
			w := reachedWorkspace(t, db, m.ID)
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
			shown := mustHold(t, db, m.ID)

			change(t, db, m.ID, w.ID, rule.ID)

			got, ok, err := db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), phone(m.ID))
			if ok || !errors.Is(err, ErrConflict) || got.Digest() == shown.Digest() {
				t.Fatalf("resume after the change = %v, %v; want ErrConflict with another digest", ok, err)
			}
			if after := mustHold(t, db, m.ID); !after.Held() || after.Generation != shown.Generation {
				t.Fatalf("hold after the refused resume = %+v; want generation %d kept", after, shown.Generation)
			}
			if e := resumeEntries(t, db, m.ID); len(e) != 0 {
				t.Fatalf("resume audit entries = %+v; want none", e)
			}
		})
	}
}

func TestResumeRefusesARevokedGrantSetAgain(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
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
	shown := mustHold(t, db, m.ID)
	if len(shown.Grants) != 1 || !shown.Grants[0].Grant.Revoked || len(shown.Rules) != 1 || !shown.Rules[0].Revoked {
		t.Fatalf("hold = %+v; want the revoked grant and its workspace's rule stopped by it", shown)
	}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapObserve}, BaseVersion: gone.Version, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), phone)
	if ok || !errors.Is(err, ErrConflict) || len(got.Grants) != 1 || got.Grants[0].Grant.Version != g.Version || got.Rules[0].Revoked {
		t.Fatalf("resume after the revoked grant was set again = %+v, %v, %v; want ErrConflict listing v%d", got, ok, err, g.Version)
	}
	if after := mustHold(t, db, m.ID); !after.Held() {
		t.Fatalf("hold after the refused resume = %+v; want kept", after)
	}
}

func TestResumeComparesAndClearsInOneTransaction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
	phone := GrantWriter{By: m.ID, Via: "dashboard"}
	g, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: phone})
	if err != nil {
		t.Fatal(err)
	}
	var resumed, refused int
	var lastResume int64
	for i := 0; i < 200; i++ {
		setAssistantOff(t, db, m.ID, true)
		setAssistantOff(t, db, m.ID, false)
		shown := mustHold(t, db, m.ID)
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
		after := mustHold(t, db, m.ID)
		switch {
		case ok && resumeErr == nil:
			resumed++
			if len(got.Grants) != 1 || got.Grants[0].Grant.Version != before {
				t.Fatalf("round %d: resumed with grants %+v; want only version %d, the one shown", i, got.Grants, before)
			}
			if after.Held() {
				t.Fatalf("round %d: resumed but still held", i)
			}
			entry := resumeEntries(t, db, m.ID)[0]
			if entry.Seq <= lastResume || entry.GrantID != "" || entry.GrantVersion != 0 {
				t.Fatalf("round %d: newest resume entry = %+v; want a new one naming no grant", i, entry)
			}
			lastResume = entry.Seq
			if grantSeq := auditSeq(t, db, m.ID, AuditGrantSet, g.Version); entry.Seq > grantSeq {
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

// auditSeq returns the seq of member's newest security entry for method
// at grant version version.
func auditSeq(t *testing.T, db *DB, member domain.MemberID, method string, version int) int64 {
	t.Helper()
	entries, err := db.ListAudit(context.Background(), AuditQuery{Member: member, Method: method, Security: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.GrantVersion == version {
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
	first := mustHold(t, db, m.ID)
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, first.Digest(), GrantWriter{By: m.ID, Via: "cli"}); err != nil || !ok {
		t.Fatalf("resume of the first hold = %v, %v; want resumed", ok, err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	if _, ok, err := db.ResumeAssistantHold(ctx, m.ID, first.Digest(), GrantWriter{By: m.ID, Via: "cli"}); ok || !errors.Is(err, ErrConflict) {
		t.Fatalf("resume with the first hold's digest = %v, %v; want ErrConflict", ok, err)
	}
	if h := mustHold(t, db, m.ID); !h.Held() {
		t.Fatalf("hold after a refused resume = %+v; want still held", h)
	}
	if _, ok, err := db.ResumeAssistantHold(ctx, mustCreateMember(t, db).ID, first.Digest(), GrantWriter{Via: "cli"}); ok || err != nil {
		t.Fatalf("resume with nothing held = %v, %v; want not resumed, no error", ok, err)
	}
}

func TestMembersStoredOffStartHeld(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	held := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "ADD COLUMN held_since") })
	raw := openLegacy(t, path, held)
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
	if h := mustHold(t, db, "off"); !h.Held() || h.Generation != 1 {
		t.Fatalf("member stored off: hold = %+v; want held", h)
	}
	if h := mustHold(t, db, "on"); h.Held() {
		t.Fatalf("member stored on: hold = %+v; want none", h)
	}
}

// A member merged into another has no hold to list or lift: their digest
// clears nothing and writes no resume entry.
func TestResumeRefusesAMergedMember(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, survivor := mustCreateMember(t, db), mustCreateMember(t, db)
	if _, err := db.db.ExecContext(ctx, `UPDATE members SET role = 'super_admin' WHERE id = ?`, m.ID); err != nil {
		t.Fatal(err)
	}
	w := mustCreateWorkspace(t, db)
	writer := GrantWriter{By: m.ID, Via: "cli"}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	shown := mustHold(t, db, m.ID)
	if len(shown.Grants) != 1 || !shown.Grants[0].Reached {
		t.Fatalf("hold before the merge = %+v; want the grant reached by role", shown)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE members SET merged_into = ? WHERE id = ?`, survivor.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := db.ResumeAssistantHold(ctx, m.ID, shown.Digest(), writer); ok || !errors.Is(err, ErrNotFound) || len(got.Grants) != 0 {
		t.Fatalf("resume of a merged member = %+v, %v, %v; want ErrNotFound and nothing read", got, ok, err)
	}
	if h, err := db.AssistantHold(ctx, m.ID); !errors.Is(err, ErrNotFound) || len(h.Grants) != 0 {
		t.Fatalf("hold of a merged member = %+v, %v; want ErrNotFound", h, err)
	}
	if held, err := db.AssistantHeld(ctx, m.ID); err != nil || !held {
		t.Fatalf("stored hold of a merged member = %v, %v; want kept", held, err)
	}
	if e := resumeEntries(t, db, m.ID); len(e) != 0 {
		t.Fatalf("resume entries = %+v; want none", e)
	}
}

// A rule's reach is part of the digest on its own: the digest of a list
// that showed the rule out of reach is refused once it is back in reach.
func TestResumeDigestCoversARuleOutOfReach(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
	if _, err := db.AddAssistantRule(ctx, m.ID, AssistantRuleKey{Method: "run.kill", WorkspaceID: string(w.ID)}, "stop in w", "stop"); err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	if err := db.RevokeWorkspaceGrant(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	out := mustHold(t, db, m.ID)
	if len(out.Rules) != 1 || out.Rules[0].Reached {
		t.Fatalf("hold out of reach = %+v; want the rule unreached", out.Rules)
	}
	if err := db.GrantWorkspace(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, out.Digest(), GrantWriter{By: m.ID, Via: "cli"})
	if ok || !errors.Is(err, ErrConflict) || len(got.Rules) != 1 || !got.Rules[0].Reached {
		t.Fatalf("resume once back in reach = %+v, %v, %v; want ErrConflict with the rule reached", got.Rules, ok, err)
	}
	if h := mustHold(t, db, m.ID); !h.Held() {
		t.Fatalf("hold after the refused resume = %+v; want kept", h)
	}
}

// Expiry is part of the digest for a grant out of reach too.
func TestResumeDigestCoversExpiryOutOfReach(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
	at := time.Now().Add(1500 * time.Millisecond)
	writer := GrantWriter{By: m.ID, Via: "cli"}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		ExpiresAt: &at, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	setAssistantOff(t, db, m.ID, true)
	setAssistantOff(t, db, m.ID, false)
	if err := db.RevokeWorkspaceGrant(ctx, w.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	before := mustHold(t, db, m.ID)
	if len(before.Grants) != 1 || before.Grants[0].Reached || before.Grants[0].Expired {
		t.Fatalf("hold before expiry = %+v; want the grant out of reach, unexpired", before.Grants)
	}
	time.Sleep(time.Until(at) + 100*time.Millisecond)
	got, ok, err := db.ResumeAssistantHold(ctx, m.ID, before.Digest(), writer)
	if ok || !errors.Is(err, ErrConflict) || len(got.Grants) != 1 || !got.Grants[0].Expired {
		t.Fatalf("resume after expiry = %+v, %v, %v; want ErrConflict with the grant expired", got.Grants, ok, err)
	}
}

// A resume reads reach in the transaction that clears the hold: racing a
// restored workspace access, a clear from the digest of a list out of
// reach happens only while the access is still gone.
func TestResumeReadsReachInTheClearingTransaction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := reachedWorkspace(t, db, m.ID)
	writer := GrantWriter{By: m.ID, Via: "cli"}
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: w.ID, Capabilities: []GrantCapability{CapAnswerQuestions}, Writer: writer}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `CREATE TABLE clear_probe (reached INTEGER NOT NULL);
		CREATE TRIGGER clear_probe AFTER UPDATE OF held_since ON assistant_settings
		WHEN OLD.held_since IS NOT NULL AND NEW.held_since IS NULL
		BEGIN INSERT INTO clear_probe SELECT EXISTS (SELECT 1 FROM workspace_grants WHERE workspace_id = '`+string(w.ID)+`' AND member_id = NEW.member_id); END`); err != nil {
		t.Fatal(err)
	}
	var resumed, refused int
	for i := 0; i < 100; i++ {
		setAssistantOff(t, db, m.ID, true)
		if err := db.RevokeWorkspaceGrant(ctx, w.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		setAssistantOff(t, db, m.ID, false)
		out := mustHold(t, db, m.ID)
		var wg sync.WaitGroup
		var ok bool
		var resumeErr, grantErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, ok, resumeErr = db.ResumeAssistantHold(ctx, m.ID, out.Digest(), writer)
		}()
		go func() {
			defer wg.Done()
			grantErr = db.GrantWorkspace(ctx, w.ID, m.ID, "")
		}()
		wg.Wait()
		if grantErr != nil {
			t.Fatalf("round %d: GrantWorkspace: %v", i, grantErr)
		}
		switch {
		case ok && resumeErr == nil:
			resumed++
			var reached bool
			if err := db.db.QueryRowContext(ctx, `SELECT reached FROM clear_probe ORDER BY rowid DESC LIMIT 1`).Scan(&reached); err != nil {
				t.Fatal(err)
			}
			if reached {
				t.Fatalf("round %d: cleared from a list out of reach with the access already back", i)
			}
		case errors.Is(resumeErr, ErrConflict):
			refused++
		default:
			t.Fatalf("round %d: resume = %v, %v", i, ok, resumeErr)
		}
	}
	t.Logf("resumed %d, refused %d", resumed, refused)
}
