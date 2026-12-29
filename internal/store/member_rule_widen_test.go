package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const prWords = "stop asking me before opening pull requests in shop"

// parkedWidening parks m's widening request in reqWS, its body the
// proposal of the write it returns, scoped to scope.
func parkedWidening(t *testing.T, db *DB, m domain.MemberID, reqWS, scope domain.WorkspaceID, key string, classes ...string) WideningWrite {
	t.Helper()
	w := enforced(m, prWords, `{"capability":"act.pr_create"}`)
	w.Workspace = scope
	body, err := json.Marshal(WideningProposal{Words: w.Words, Direction: "widen", Predicate: w.Predicate, Classes: classes, Workspace: string(scope)})
	if err != nil {
		t.Fatal(err)
	}
	r := PresentRequest{MemberID: m, WorkspaceID: string(reqWS), Kind: "rule", Key: key, PayloadHash: "hash-" + key,
		Subject: `{"workspace":"` + string(reqWS) + `"}`, Reason: "You asked me to stop asking.", Body: string(body),
		State: "parked", Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err = db.AddPresentRequest(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	return WideningWrite{Rule: w, Classes: classes, RequestID: r.ID, PayloadHash: r.PayloadHash}
}

func grantAt(t *testing.T, db *DB, m domain.MemberID, ws domain.WorkspaceID, base int, caps ...GrantCapability) *Grant {
	t.Helper()
	g, err := db.SetGrant(context.Background(), GrantChange{Member: m, Workspace: ws, Capabilities: caps,
		BaseVersion: base, Writer: GrantWriter{By: m, Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func revoke(t *testing.T, db *DB, m domain.MemberID, ws domain.WorkspaceID) {
	t.Helper()
	if _, err := db.RevokeGrant(context.Background(), m, ws, GrantWriter{By: m, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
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

func mustWiden(t *testing.T, db *DB, w WideningWrite) *MemberRule {
	t.Helper()
	r, _, err := addWidening(t, db, w, true)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ruleGrant(t *testing.T, db *DB, id string) (string, int) {
	t.Helper()
	var grantID string
	var version int
	if err := db.db.QueryRow(`SELECT grant_id, grant_version FROM member_rules WHERE id = ?`, id).Scan(&grantID, &version); err != nil {
		t.Fatal(err)
	}
	return grantID, version
}

func setState(t *testing.T, db *DB, m domain.MemberID, id, state string) error {
	t.Helper()
	cur, err := db.GetMemberRule(context.Background(), m, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SetMemberRuleState(context.Background(), m, id, cur.ChangedAt, state, device, time.Now().UTC())
	return err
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
// scope holding its capability, and marks the request shown, all in the
// caller's transaction; a revoked or expired grant and one without the
// capability are left as they are.
func TestTurnOnWritesRuleAndGrantVersionsInOneTransaction(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	var live []domain.WorkspaceID
	for range 2 {
		ws := mustCreateWorkspace(t, db).ID
		grantAt(t, db, m, ws, 0, CapActPRCreate, CapObserve)
		live = append(live, ws)
	}
	slices.Sort(live)
	revoked, expired, without := mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, revoked, 0, CapActPRCreate)
	revoke(t, db, m, revoked)
	g := grantAt(t, db, m, expired, 0, CapActPRCreate)
	if _, err := db.db.Exec(`UPDATE delegate_grant_versions SET expires_at = ? WHERE grant_id = ?`, time.Now().Add(-time.Hour).UnixNano(), g.ID); err != nil {
		t.Fatal(err)
	}
	grantAt(t, db, m, without, 0, CapObserve)
	w := parkedWidening(t, db, m, live[0], "", "k1", "outward")

	if _, _, err := addWidening(t, db, w, false); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM member_rules) + (SELECT COUNT(*) FROM member_rule_widenings)`); n != 0 {
		t.Fatalf("a rolled-back Turn on left %d rules", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM delegate_grant_versions`); n != 6 {
		t.Fatalf("grant versions after a rolled-back Turn on = %d, want the 6 written before it", n)
	}
	if got, _ := db.PresentRequest(ctx, m, w.RequestID); got.State != "parked" {
		t.Fatalf("a rolled-back Turn on left the request %s", got.State)
	}

	r, gs, err := addWidening(t, db, w, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Direction != "widen" || r.Enforcement != "enforced" || r.State != "active" || r.ConfirmedDevice != "dev-phone" {
		t.Fatalf("rule = %+v", r)
	}
	if len(gs) != 2 || gs[0].Workspace != live[0] || gs[1].Workspace != live[1] {
		t.Fatalf("grants written = %+v, want %v", gs, live)
	}
	for _, ws := range live {
		g, gerr := db.GetGrant(ctx, m, ws)
		if gerr != nil || g.Version != 2 || g.RuleID != r.ID || !slices.Equal(g.Capabilities, []GrantCapability{CapActPRCreate, CapObserve}) {
			t.Fatalf("grant in %s = %+v, %v; want version 2 naming the rule", ws, g, gerr)
		}
	}
	for ws, version := range map[domain.WorkspaceID]int{revoked: 2, expired: 1, without: 1} {
		if g, _ := db.GetGrant(ctx, m, ws); g.RuleID != "" || g.Version != version {
			t.Fatalf("grant in %s = %+v, want it left at version %d", ws, g, version)
		}
	}
	if grantID, version := ruleGrant(t, db, r.ID); grantID != gs[0].ID || version != 2 {
		t.Fatalf("rule names grant %s v%d, want %s v2", grantID, version, gs[0].ID)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rule_widenings WHERE rule_id = ? AND classes = '["outward"]'`, r.ID); n != 1 {
		t.Fatalf("widening classes rows = %d", n)
	}
	if got, _ := db.PresentRequest(ctx, m, w.RequestID); got.State != "shown" || !strings.Contains(got.Body, r.ID) {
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

// TestTurnOnRefuses: Turn on writes nothing without a live grant holding
// its capability in its scope, for a request whose payload changed, that
// is another member's or that showed another rule, for a floor class or a
// class needing no widening, and for a rule that names no grant capability
// or covers one session tree.
func TestTurnOnRefuses(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m, other := mustCreateMember(t, db).ID, mustCreateMember(t, db).ID
	live, revoked, none, without := mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, live, 0, CapActPRCreate)
	grantAt(t, db, m, revoked, 0, CapActPRCreate)
	revoke(t, db, m, revoked)
	grantAt(t, db, m, without, 0, CapObserve)
	grantAt(t, db, other, live, 0, CapActPRCreate)

	n := 0
	park := func(scope domain.WorkspaceID, classes ...string) WideningWrite {
		n++
		return parkedWidening(t, db, m, live, scope, fmt.Sprintf("k%d", n), classes...)
	}
	with := func(w WideningWrite, f func(*WideningWrite)) WideningWrite { f(&w); return w }
	othersRequest := parkedWidening(t, db, other, live, live, "theirs", "outward")
	othersRequest.Rule.Member = m

	for _, c := range []struct {
		name string
		w    WideningWrite
		want error
	}{
		{"revoked grant", park(revoked, "outward"), ErrNoGrantInScope},
		{"no grant", park(none, "outward"), ErrNoGrantInScope},
		{"grant without the capability", park(without, "outward"), ErrNoGrantInScope},
		{"changed payload", with(park(live, "outward"), func(w *WideningWrite) { w.PayloadHash = "another-hash" }), ErrNotFound},
		{"another member's request", othersRequest, ErrNotFound},
		{"other words", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Words = "stop asking me about anything" }), ErrConflict},
		{"other scope", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Workspace = "" }), ErrConflict},
		{"other classes", with(park(live, "outward"), func(w *WideningWrite) { w.Classes = []string{"outward", "spend"} }), ErrConflict},
		{"other predicate", with(park(live, "outward"), func(w *WideningWrite) {
			w.Rule.Predicate = json.RawMessage(`{"capability":"act.pr_create","repo":"shop"}`)
		}), ErrConflict},
		{"teammate", park(live, "teammate"), ErrFloorClass},
		{"authority", park(live, "authority"), ErrFloorClass},
		{"outward with authority", park(live, "outward", "authority"), ErrFloorClass},
		{"plain", park(live, "plain"), nil},
		{"no class", park(live), nil},
		{"judged", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Predicate = nil }), nil},
		{"no capability", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Predicate = json.RawMessage(`{"path_glob":["docs/**"]}`) }), nil},
		{"observe", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Predicate = json.RawMessage(`{"capability":"observe"}`) }), nil},
		{"unknown capability", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.Predicate = json.RawMessage(`{"capability":"act.fly"}`) }), nil},
		{"one session tree", with(park(live, "outward"), func(w *WideningWrite) { w.Rule.WorkID = "run-tree" }), nil},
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
	if n := count(t, db, `SELECT COUNT(*) FROM present_requests WHERE state <> 'parked'`); n != 0 {
		t.Fatalf("refused Turn ons changed %d requests", n)
	}
	if got, _ := db.PresentRequest(ctx, other, othersRequest.RequestID); got.State != "parked" {
		t.Fatalf("the other member's request is %s", got.State)
	}
}

// TestTurnOnWithinTheRuleLimit: a widening counts toward the member's
// rules, and one past the limit writes nothing.
func TestTurnOnWithinTheRuleLimit(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, 0, CapActPRCreate)
	if _, err := db.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO member_rules (id, member_id, entry_id, words, source, said_at, direction, enforcement, state, created_at, changed_at)
		SELECT 'rul-' || i, ?, 'mem-' || i, 'ask me before step ' || i, 'settings', 1, 'narrow', 'judged', 'active', 1, 1 FROM n`,
		maxActiveRules, m); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addWidening(t, db, parkedWidening(t, db, m, ws, ws, "k1", "outward"), true); !errors.Is(err, ErrRuleLimit) {
		t.Fatalf("widening past the limit = %v, want ErrRuleLimit", err)
	}
	if g, _ := db.GetGrant(context.Background(), m, ws); g.Version != 1 || g.RuleID != "" {
		t.Fatalf("grant = %+v, want it untouched", g)
	}
}

// TestWideningOffWritesNoVersionAndOnNamesTheGrantsAgain: Off leaves the
// grant versions, which record the approval, and writes its audit entry;
// On is an approval again: it needs a live grant with the capability and
// writes a version naming the rule.
func TestWideningOffWritesNoVersionAndOnNamesTheGrantsAgain(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, 0, CapActPRCreate)
	r := mustWiden(t, db, parkedWidening(t, db, m, ws, ws, "k1", "outward"))

	if err := setState(t, db, m, r.ID, "off"); err != nil {
		t.Fatal(err)
	}
	if g, _ := db.GetGrant(ctx, m, ws); g.Version != 2 || g.RuleID != r.ID {
		t.Fatalf("after Off: grant = %+v, want version 2 still recording the approval", g)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND security = 1`, AuditRuleOff, r.ID); n != 1 {
		t.Fatalf("off audit rows = %d", n)
	}

	revoke(t, db, m, ws)
	if err := setState(t, db, m, r.ID, "active"); !errors.Is(err, ErrNoGrantInScope) {
		t.Fatalf("On after the only grant was revoked = %v, want ErrNoGrantInScope", err)
	}
	if got, _ := db.GetMemberRule(ctx, m, r.ID); got.State != "off" {
		t.Fatalf("refused On left the rule %s", got.State)
	}

	grantAt(t, db, m, ws, 3, CapActPRCreate)
	if err := setState(t, db, m, r.ID, "active"); err != nil {
		t.Fatal(err)
	}
	g, _ := db.GetGrant(ctx, m, ws)
	if g.Version != 5 || g.RuleID != r.ID {
		t.Fatalf("after On: grant = %+v, want version 5 naming the rule", g)
	}
	if grantID, version := ruleGrant(t, db, r.ID); grantID != g.ID || version != 5 {
		t.Fatalf("rule names grant %s v%d, want v5", grantID, version)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND security = 1`, AuditRuleOn, r.ID); n != 1 {
		t.Fatalf("on audit rows = %d", n)
	}
	if got := ruleEvents(t, db, r.ID); !slices.Equal(got, []string{"saved", "off", "on"}) {
		t.Fatalf("events = %v", got)
	}
}

// TestKeepOfALapsedWideningNeedsAGrant: Keep makes a lapsed widening
// active again only as On does.
func TestKeepOfALapsedWideningNeedsAGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, 0, CapActPRCreate)
	r := mustWiden(t, db, parkedWidening(t, db, m, ws, ws, "k1", "outward"))
	if _, err := db.db.Exec(`UPDATE member_rules SET until_at = ? WHERE id = ?`, time.Now().Add(-time.Minute).UnixNano(), r.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.lapse(ctx, m, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	lapsed, _ := db.GetMemberRule(ctx, m, r.ID)
	if lapsed.State != "retired" || lapsed.EndedReason != "lapsed" {
		t.Fatalf("rule = %+v, want lapsed", lapsed)
	}
	revoke(t, db, m, ws)
	if _, err := db.KeepLapsedRule(ctx, m, r.ID, lapsed.ChangedAt, nil, "", device, time.Now().UTC()); !errors.Is(err, ErrNoGrantInScope) {
		t.Fatalf("Keep with no grant = %v, want ErrNoGrantInScope", err)
	}
	grantAt(t, db, m, ws, 3, CapActPRCreate)
	if _, err := db.KeepLapsedRule(ctx, m, r.ID, lapsed.ChangedAt, nil, "", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if g, _ := db.GetGrant(ctx, m, ws); g.Version != 5 || g.RuleID != r.ID {
		t.Fatalf("after Keep: grant = %+v, want version 5 naming the rule", g)
	}
}

// TestEditOfAWideningIsRefused: a widening is never edited into a
// narrowing.
func TestEditOfAWideningIsRefused(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, 0, CapActPRCreate)
	r := mustWiden(t, db, parkedWidening(t, db, m, ws, ws, "k1", "outward"))
	edit := enforced(m, prWords+" or merging", `{"capability":"act.pr_create"}`)
	edit.Workspace, edit.Supersedes, edit.BaseChangedAt = ws, r.ID, r.ChangedAt
	if _, err := db.AddMemberRule(ctx, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("edit of a widening = %v, want ErrConflict", err)
	}
	if got, _ := db.GetMemberRule(ctx, m, r.ID); got.State != "active" || got.Direction != "widen" {
		t.Fatalf("rule = %+v, want the widening as it was", got)
	}
}

// TestDeletingAWorkspaceKeepsTheWidening: a widening naming a grant in a
// deleted workspace names another grant version that recorded it; with
// none left, it ends with its entry.
func TestDeletingAWorkspaceKeepsTheWidening(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	ws := []domain.WorkspaceID{mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID, mustCreateWorkspace(t, db).ID}
	slices.Sort(ws)
	for _, w := range ws {
		grantAt(t, db, m, w, 0, CapActPRCreate)
	}
	r, gs, err := addWidening(t, db, parkedWidening(t, db, m, ws[2], "", "k1", "outward"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.DeleteWorkspace(ctx, ws[1]); err != nil {
		t.Fatal(err)
	}
	if grantID, _ := ruleGrant(t, db, r.ID); grantID != gs[0].ID {
		t.Fatalf("deleting a workspace the rule does not name moved it to %s", grantID)
	}
	if err = db.DeleteWorkspace(ctx, ws[0]); err != nil {
		t.Fatal(err)
	}
	if grantID, version := ruleGrant(t, db, r.ID); grantID != gs[2].ID || version != gs[2].Version {
		t.Fatalf("rule names grant %s v%d, want %s v%d", grantID, version, gs[2].ID, gs[2].Version)
	}
	for _, state := range []string{"off", "active"} {
		if err = setState(t, db, m, r.ID, state); err != nil {
			t.Fatalf("%s after its first workspace was deleted: %v", state, err)
		}
	}
	if err = db.DeleteWorkspace(ctx, ws[2]); err != nil {
		t.Fatal(err)
	}
	if _, err = db.GetMemberRule(ctx, m, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the widening with no grant left = %v, want ErrNotFound", err)
	}
	if got := entryState(t, db, r.EntryID); got != "retired" {
		t.Fatalf("its entry is %s, want retired", got)
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM member_rule_events WHERE rule_id = ?1) + (SELECT COUNT(*) FROM member_rule_widenings WHERE rule_id = ?1)`, r.ID); n != 0 {
		t.Fatalf("%d rows left of the ended widening", n)
	}
}

// TestMergeTurnsTheAbsorbedWideningsOff: the grants a widening names stay
// with the absorbed member, so its widening reaches the survivor off, and
// turns on only under the survivor's own grant.
func TestMergeTurnsTheAbsorbedWideningsOff(t *testing.T) {
	db, _ := openRulesDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := &domain.Member{DisplayName: "A", TailnetLogin: "a@", Color: "#3cb44b", Role: domain.RoleAdmin}
	b := &domain.Member{DisplayName: "B", PublicKey: testKey(t, "b"), Color: "#ffe119", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{a, b} {
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, b.ID, ws, 0, CapActPRCreate)
	r := mustWiden(t, db, parkedWidening(t, db, b.ID, ws, ws, "k1", "outward"))
	if err := db.CreateMergeCode(ctx, a.ID, "code", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	plan, err := db.PlanMerge(ctx, "code", b.ID, "", now)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := db.ProposeMerge(ctx, MergeProposal{CodeHash: "code", Proposer: b.ID, Keep: a.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AcceptMerge(ctx, MergeAccept{ProposalID: pm.ProposalID, Caller: a.ID, Digest: plan.Digest, Now: now}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetMemberRule(ctx, a.ID, r.ID)
	if err != nil || got.State != "off" {
		t.Fatalf("survivor's widening = %+v, %v; want it off", got, err)
	}
	if err = setState(t, db, a.ID, r.ID, "active"); !errors.Is(err, ErrNoGrantInScope) {
		t.Fatalf("On with no grant of the survivor's = %v, want ErrNoGrantInScope", err)
	}
	g := grantAt(t, db, a.ID, ws, 0, CapActPRCreate)
	if err = setState(t, db, a.ID, r.ID, "active"); err != nil {
		t.Fatal(err)
	}
	if grantID, _ := ruleGrant(t, db, r.ID); grantID != g.ID {
		t.Fatalf("rule names grant %s, want the survivor's %s", grantID, g.ID)
	}
}

// TestTurningANarrowingBackOnChecksItsEndAndTheLimit pins On of a
// narrowing as it was before widenings: refused once its end passed, and
// past the rule limit.
func TestTurningANarrowingBackOnChecksItsEndAndTheLimit(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	r, err := db.AddMemberRule(ctx, judged(m, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	if err = setState(t, db, m, r.ID, "off"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec(`UPDATE member_rules SET until_at = ? WHERE id = ?`, time.Now().Add(-time.Minute).UnixNano(), r.ID); err != nil {
		t.Fatal(err)
	}
	var ended ErrRuleEnded
	if err = setState(t, db, m, r.ID, "active"); !errors.As(err, &ended) {
		t.Fatalf("On after its end = %v, want ErrRuleEnded", err)
	}
	if _, err = db.db.Exec(`UPDATE member_rules SET until_at = NULL WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO member_rules (id, member_id, entry_id, words, source, said_at, direction, enforcement, state, created_at, changed_at)
		SELECT 'rul-' || i, ?, 'mem-' || i, 'ask me before step ' || i, 'settings', 1, 'narrow', 'judged', 'active', 1, 1 FROM n`,
		maxActiveRules, m); err != nil {
		t.Fatal(err)
	}
	if err = setState(t, db, m, r.ID, "active"); !errors.Is(err, ErrRuleLimit) {
		t.Fatalf("On past the limit = %v, want ErrRuleLimit", err)
	}
}

// TestSetupNeverTurnsAWideningOff: a setup save changes only narrowings.
func TestSetupNeverTurnsAWideningOff(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	ws := mustCreateWorkspace(t, db).ID
	grantAt(t, db, m, ws, 0, CapActPRCreate)
	r := mustWiden(t, db, parkedWidening(t, db, m, ws, ws, "k1", "outward"))
	if err := setupRuleState(t, db, m, r.ID, "off", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("setup Off of a widening = %v, want ErrConflict", err)
	}
	if got, _ := db.GetMemberRule(context.Background(), m, r.ID); got.State != "active" {
		t.Fatalf("widening is %s", got.State)
	}
}
