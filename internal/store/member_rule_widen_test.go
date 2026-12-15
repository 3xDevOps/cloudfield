package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func widening(m domain.MemberID, ws domain.WorkspaceID, req PresentRequest, classes ...string) WideningWrite {
	w := enforced(m, "stop asking me before opening pull requests in shop", `{"capability":"act.pr_create"}`)
	w.Workspace = ws
	return WideningWrite{Rule: w, Classes: classes, RequestID: req.ID, PayloadHash: req.PayloadHash}
}

func grantAt(t *testing.T, db *DB, m domain.MemberID, ws domain.WorkspaceID, caps ...GrantCapability) *Grant {
	t.Helper()
	g, err := db.SetGrant(context.Background(), GrantChange{Member: m, Workspace: ws, Capabilities: caps,
		BaseVersion: 0, Writer: GrantWriter{By: m, Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func addWidening(t *testing.T, db *DB, w WideningWrite, commit bool) (*MemberRule, []Grant, error) {
	t.Helper()
	var r *MemberRule
	var gs []Grant
	err := commitTx(t, db, commit, func(tx *sql.Tx) (err error) {
		r, gs, err = db.AddWideningTx(context.Background(), tx, w, GrantWriter{By: w.Rule.Member, Via: "dashboard", Device: "dev-phone"})
		return err
	})
	return r, gs, err
}

func ruleEvents(t *testing.T, db *DB, id string) []string {
	t.Helper()
	rows, err := db.db.Query(`SELECT kind FROM member_rule_events WHERE rule_id = ? ORDER BY id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

// TestNarrowingWriteIsUnchangedByWidenings: a narrowing's row, events and
// audit entries, through its save, Off and On, hold exactly what they held
// before widenings existed, and no grant version is written.
func TestNarrowingWriteIsUnchangedByWidenings(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	r, err := db.AddMemberRule(ctx, enforced(m, "ask me about migrations first", `{"path_glob":["**/migrations/**"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM pragma_table_info('member_rules')`); n != 32 {
		t.Fatalf("member_rules has %d columns; pin the new one below", n)
	}
	var row string
	if err = db.db.QueryRow(`SELECT json_object('workspace_id', workspace_id, 'work_id', work_id, 'words', words, 'source', source,
		'source_ref', source_ref, 'reason', reason, 'reason_by', reason_by, 'until_at', until_at, 'until_event', until_event,
		'direction', direction, 'enforcement', enforcement, 'predicate', predicate, 'state', state, 'ended_reason', ended_reason,
		'held', held, 'left_out', left_out, 'supersedes', supersedes, 'from_preference', from_preference, 'keeps_history', keeps_history,
		'grant_id', grant_id, 'grant_version', grant_version, 'confirmed_via', confirmed_via, 'confirmed_device', confirmed_device,
		'applied_count', applied_count, 'last_applied_at', last_applied_at, 'reviewed_at', reviewed_at)
		FROM member_rules WHERE id = ?`, r.ID).Scan(&row); err != nil {
		t.Fatal(err)
	}
	want := `{"workspace_id":null,"work_id":null,"words":"ask me about migrations first","source":"message","source_ref":"",` +
		`"reason":"","reason_by":"person","until_at":null,"until_event":null,"direction":"narrow","enforcement":"enforced",` +
		`"predicate":"{\"path_glob\":[\"**/migrations/**\"]}","state":"active","ended_reason":"","held":0,"left_out":0,` +
		`"supersedes":null,"from_preference":0,"keeps_history":1,"grant_id":null,"grant_version":null,"confirmed_via":"dashboard",` +
		`"confirmed_device":"dev-phone","applied_count":0,"last_applied_at":null,"reviewed_at":null}`
	if row != want {
		t.Fatalf("narrowing row\n got %s\nwant %s", row, want)
	}
	if r, err = db.SetMemberRuleState(ctx, m, r.ID, r.ChangedAt, "off", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetMemberRuleState(ctx, m, r.ID, r.ChangedAt, "active", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got := ruleEvents(t, db, r.ID); !slices.Equal(got, []string{"saved", "off", "on"}) {
		t.Fatalf("events = %v", got)
	}
	if got := auditMethods(t, db, m); !slices.Equal(got, []string{AuditRuleAdd}) {
		t.Fatalf("audit = %v, want only the add", got)
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM delegate_grant_versions) + (SELECT COUNT(*) FROM member_rule_widenings)`); n != 0 {
		t.Fatalf("a narrowing wrote %d grant versions or widening rows", n)
	}
}

// TestTurnOnWritesRuleAndGrantVersionsInOneTransaction: Turn on writes the
// widening, its classes and the next version of each live grant in its
// scope naming it, and marks the request shown, all in the caller's
// transaction; a revoked grant is left as it is.
func TestTurnOnWritesRuleAndGrantVersionsInOneTransaction(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := []domain.WorkspaceID{mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID}
	slices.Sort(ws)
	grantAt(t, db, m, ws[0], CapActPRCreate, CapObserve)
	grantAt(t, db, m, ws[1], CapActPRCreate)
	grantAt(t, db, m, ws[2], CapActPRCreate)
	if _, err := db.RevokeGrant(ctx, m, ws[2], GrantWriter{By: m, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	req := addParkedRule(t, db, m, ws[0], "k1")
	w := widening(m, "", req, "outward")

	if _, _, err := addWidening(t, db, w, false); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM member_rules) + (SELECT COUNT(*) FROM member_rule_widenings)`); n != 0 {
		t.Fatalf("a rolled-back Turn on left %d rules", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM delegate_grant_versions`); n != 4 {
		t.Fatalf("grant versions after a rolled-back Turn on = %d, want the 4 written before it", n)
	}
	if got, _ := db.PresentRequest(ctx, m, req.ID); got.State != "parked" {
		t.Fatalf("a rolled-back Turn on left the request %s", got.State)
	}

	r, gs, err := addWidening(t, db, w, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Direction != "widen" || r.Enforcement != "enforced" || r.State != "active" || r.ConfirmedDevice != "dev-phone" {
		t.Fatalf("rule = %+v", r)
	}
	if len(gs) != 2 || gs[0].Workspace != ws[0] || gs[1].Workspace != ws[1] {
		t.Fatalf("grants written = %+v, want ws %s and %s", gs, ws[0], ws[1])
	}
	for i, want := range [][]GrantCapability{{CapActPRCreate, CapObserve}, {CapActPRCreate}} {
		g, gerr := db.GetGrant(ctx, m, ws[i])
		if gerr != nil || g.Version != 2 || g.RuleID != r.ID || !slices.Equal(g.Capabilities, want) {
			t.Fatalf("grant in %s = %+v, %v; want version 2 naming the rule with %v", ws[i], g, gerr, want)
		}
	}
	if g, _ := db.GetGrant(ctx, m, ws[2]); !g.Revoked || g.RuleID != "" || g.Version != 2 {
		t.Fatalf("revoked grant = %+v, want it left revoked", g)
	}
	var grantID string
	var grantVersion int
	if err = db.db.QueryRow(`SELECT grant_id, grant_version FROM member_rules WHERE id = ?`, r.ID).Scan(&grantID, &grantVersion); err != nil {
		t.Fatal(err)
	}
	if grantID != gs[0].ID || grantVersion != 2 {
		t.Fatalf("rule names grant %s v%d, want %s v2", grantID, grantVersion, gs[0].ID)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rule_widenings WHERE rule_id = ? AND classes = '["outward"]'`, r.ID); n != 1 {
		t.Fatalf("widening classes rows = %d", n)
	}
	if got, _ := db.PresentRequest(ctx, m, req.ID); got.State != "shown" || !strings.Contains(got.Body, r.ID) {
		t.Fatalf("request = %+v, want shown naming the rule", got)
	}
	if got := ruleEvents(t, db, r.ID); !slices.Equal(got, []string{"saved"}) {
		t.Fatalf("events = %v", got)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND security = 1`, AuditRuleAdd, r.ID); n != 1 {
		t.Fatalf("add audit rows = %d", n)
	}
	if _, _, err = addWidening(t, db, w, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Turn on of a request already shown = %v, want ErrNotFound", err)
	}
}

// TestTurnOnRefuses: Turn on writes nothing without a live grant in its
// scope, for a request whose payload changed, for a floor class or a class
// needing no widening, and for a rule that names no capability.
func TestTurnOnRefuses(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	live, revoked, none := mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, live, CapActPRCreate)
	grantAt(t, db, m, revoked, CapActPRCreate)
	if _, err := db.RevokeGrant(context.Background(), m, revoked, GrantWriter{By: m, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	req := addParkedRule(t, db, m, live, "k1")
	changed := widening(m, live, req, "outward")
	changed.PayloadHash = "another-hash"
	judgedWidening := widening(m, live, req, "outward")
	judgedWidening.Rule.Predicate = nil
	pathOnly := widening(m, live, req, "outward")
	pathOnly.Rule.Predicate = []byte(`{"path_glob":["docs/**"]}`)
	for _, c := range []struct {
		name string
		w    WideningWrite
		want error
	}{
		{"revoked grant", widening(m, revoked, req, "outward"), ErrNoGrantInScope},
		{"no grant", widening(m, none, req, "outward"), ErrNoGrantInScope},
		{"changed payload", changed, ErrNotFound},
		{"teammate", widening(m, live, req, "teammate"), ErrFloorClass},
		{"authority", widening(m, live, req, "authority"), ErrFloorClass},
		{"outward with authority", widening(m, live, req, "outward", "authority"), ErrFloorClass},
		{"plain", widening(m, live, req, "plain"), nil},
		{"no class", widening(m, live, req), nil},
		{"judged", judgedWidening, nil},
		{"no capability", pathOnly, nil},
	} {
		_, _, err := addWidening(t, db, c.w, true)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM member_rules) + (SELECT COUNT(*) FROM member_rule_widenings) +
		(SELECT COUNT(*) FROM delegate_grant_versions WHERE rule_id <> '')`); n != 0 {
		t.Fatalf("refused Turn ons left %d rows", n)
	}
	if got, _ := db.PresentRequest(context.Background(), m, req.ID); got.State != "parked" {
		t.Fatalf("refused Turn ons left the request %s", got.State)
	}
}

// TestWideningOffWritesAVersionWithoutTheRule: Off writes the next version
// of each grant naming the widening without it, and On writes one naming
// it again, each with a security audit entry.
func TestWideningOffWritesAVersionWithoutTheRule(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, CapActPRCreate)
	r, _, err := addWidening(t, db, widening(m, ws, addParkedRule(t, db, m, ws, "k1"), "outward"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		state, rule, method string
		version             int
	}{{"off", "", AuditRuleOff, 3}, {"active", r.ID, AuditRuleOn, 4}} {
		cur, _ := db.GetMemberRule(ctx, m, r.ID)
		if _, err = db.SetMemberRuleState(ctx, m, r.ID, cur.ChangedAt, step.state, device, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		g, gerr := db.GetGrant(ctx, m, ws)
		if gerr != nil || g.Version != step.version || g.RuleID != step.rule || !slices.Equal(g.Capabilities, []GrantCapability{CapActPRCreate}) {
			t.Fatalf("after %s: grant = %+v, %v; want version %d naming %q", step.state, g, gerr, step.version, step.rule)
		}
		if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND security = 1`, step.method, r.ID); n != 1 {
			t.Fatalf("%s audit rows = %d", step.method, n)
		}
	}
	var grantVersion int
	if err = db.db.QueryRow(`SELECT grant_version FROM member_rules WHERE id = ?`, r.ID).Scan(&grantVersion); err != nil || grantVersion != 4 {
		t.Fatalf("rule names grant version %d, %v; want 4", grantVersion, err)
	}
	if got := ruleEvents(t, db, r.ID); !slices.Equal(got, []string{"saved", "off", "on"}) {
		t.Fatalf("events = %v", got)
	}
}

// TestSetupNeverTurnsAWideningOff: a setup save changes only narrowings.
func TestSetupNeverTurnsAWideningOff(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, CapActPRCreate)
	r, _, err := addWidening(t, db, widening(m, ws, addParkedRule(t, db, m, ws, "k1"), "outward"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err = setupRuleState(t, db, m, r.ID, "off", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("setup Off of a widening = %v, want ErrConflict", err)
	}
	if g, _ := db.GetGrant(context.Background(), m, ws); g.RuleID != r.ID {
		t.Fatalf("grant = %+v, want it still naming the widening", g)
	}
}
