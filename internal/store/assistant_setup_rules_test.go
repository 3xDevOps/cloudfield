package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

var setupWriter = GrantWriter{Via: "dashboard", Device: "dev-1"}

func commitTx(t *testing.T, db *DB, commit bool, f func(tx *sql.Tx) error) error {
	t.Helper()
	tx, err := db.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = f(tx); err != nil || !commit {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func addSetupRule(t *testing.T, db *DB, m domain.MemberID, r SetupRule) string {
	t.Helper()
	var id string
	if err := commitTx(t, db, true, func(tx *sql.Tx) (err error) {
		id, err = db.AddSetupRule(context.Background(), tx, m, r, setupWriter)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func ruleRows(t *testing.T, db *DB, m domain.MemberID) int {
	t.Helper()
	return count(t, db, `SELECT (SELECT COUNT(*) FROM member_rules WHERE member_id = ?1) + (SELECT COUNT(*) FROM member_rule_events WHERE member_id = ?1) +
		(SELECT COUNT(*) FROM audit WHERE member_id = ?1 AND method LIKE 'assistant.memory.rules.%') + (SELECT COUNT(*) FROM fake_rule_entries WHERE member_id = ?1)`, m)
}

var migrationsChip = SetupRule{Key: "migrations", Words: "Ask me before changing migrations", SourceRef: "setup:v1:q3:migrations", PathGlobs: []string{"**/migrations/**"}}

// TestSetupRuleIsWrittenInTheCallersTransaction: a setup rule is saved
// with its entry, event and audit entry only when the caller commits, and
// saving the same rule again returns the rule already saved.
func TestSetupRuleIsWrittenInTheCallersTransaction(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID

	if err := commitTx(t, db, false, func(tx *sql.Tx) error {
		_, err := db.AddSetupRule(ctx, tx, m, migrationsChip, setupWriter)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := ruleRows(t, db, m); n != 0 {
		t.Fatalf("a rolled-back setup save left %d rows", n)
	}

	id := addSetupRule(t, db, m, migrationsChip)
	r, err := db.GetMemberRule(ctx, m, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "setup" || r.SourceRef != "setup:v1:q3:migrations" || r.Enforcement != "enforced" || r.Direction != "narrow" ||
		r.State != "active" || string(r.Predicate) != `{"path_glob":["**/migrations/**"]}` || r.Workspace != "" {
		t.Fatalf("rule = %+v", r)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rule_events WHERE rule_id = ? AND kind = 'saved' AND via = 'dashboard' AND device = 'dev-1'`, id); n != 1 {
		t.Fatalf("saved events = %d", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND member_id = ? AND security = 1`, AuditRuleAdd, id, m); n != 1 {
		t.Fatalf("add audit rows = %d", n)
	}

	if again := addSetupRule(t, db, m, migrationsChip); again != id {
		t.Fatalf("the same rule saved again = %s, want %s", again, id)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ?`, m); n != 1 {
		t.Fatalf("rules after saving the same rule twice = %d", n)
	}
}

// TestSetupRuleWithoutGlobsIsJudged: the member's own line names no paths,
// so the Assistant judges it.
func TestSetupRuleWithoutGlobsIsJudged(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, SetupRule{Key: "typed", Words: "Ask me before anything touches billing", SourceRef: "setup:v1:q3:typed"})
	r, err := db.GetMemberRule(context.Background(), m, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Enforcement != "judged" || r.Predicate != nil {
		t.Fatalf("rule = %+v, want judged with no predicate", r)
	}
}

func setupRuleState(t *testing.T, db *DB, m domain.MemberID, id, state string, commit bool) error {
	t.Helper()
	return commitTx(t, db, commit, func(tx *sql.Tx) error {
		if state == "off" {
			return db.SetupRuleOff(context.Background(), tx, m, id, setupWriter)
		}
		return db.SetupRuleOn(context.Background(), tx, m, id, setupWriter)
	})
}

// TestSetupRuleOffAndOn: a setup save turns its rule off and back on, each
// with its event and security audit entry, only when the caller commits.
func TestSetupRuleOffAndOn(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, migrationsChip)

	if err := setupRuleState(t, db, m, id, "off", false); err != nil {
		t.Fatal(err)
	}
	if r, _ := db.GetMemberRule(ctx, m, id); r.State != "active" {
		t.Fatalf("a rolled-back Off left the rule %s", r.State)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ?`, AuditRuleOff); n != 0 {
		t.Fatalf("a rolled-back Off left %d audit rows", n)
	}

	for _, step := range []struct{ state, event, method string }{{"off", "off", AuditRuleOff}, {"active", "on", AuditRuleOn}} {
		if err := setupRuleState(t, db, m, id, step.state, true); err != nil {
			t.Fatal(err)
		}
		r, err := db.GetMemberRule(ctx, m, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State != step.state || entryState(t, db, r.EntryID) != entryStateFor(step.state) {
			t.Fatalf("after %s: rule %s, entry %s", step.state, r.State, entryState(t, db, r.EntryID))
		}
		if n := count(t, db, `SELECT COUNT(*) FROM member_rule_events WHERE rule_id = ? AND kind = ? AND device = 'dev-1'`, id, step.event); n != 1 {
			t.Fatalf("%s events = %d", step.event, n)
		}
		if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ? AND member_id = ? AND via = 'dashboard' AND security = 1`, step.method, id, m); n != 1 {
			t.Fatalf("%s audit rows = %d", step.method, n)
		}
	}
}

// TestSetupRuleOffLeavesTheMembersLaterChange: a rule the member edited or
// turned off since the setup saved it is not changed by a later setup save.
func TestSetupRuleOffLeavesTheMembersLaterChange(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, migrationsChip)
	old, err := db.GetMemberRule(ctx, m, id)
	if err != nil {
		t.Fatal(err)
	}
	edit := enforced(m, "Ask me before changing any migration or schema", `{"path_glob":["**/migrations/**","**/schema/**"]}`)
	edit.Supersedes, edit.BaseChangedAt = id, old.ChangedAt
	edited, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if err = setupRuleState(t, db, m, id, "off", true); err != nil {
		t.Fatal(err)
	}
	if r, _ := db.GetMemberRule(ctx, m, edited.ID); r.State != "active" {
		t.Fatalf("the member's edit is %s after a setup Off of the rule it replaced", r.State)
	}
	if r, _ := db.GetMemberRule(ctx, m, id); r.State != "superseded" {
		t.Fatalf("the replaced rule is %s", r.State)
	}

	if _, err = db.SetMemberRuleState(ctx, m, edited.ID, edited.ChangedAt, "off", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err = setupRuleState(t, db, m, edited.ID, "off", true); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method IN (?, ?)`, AuditRuleOff, AuditRuleOn); n != 0 {
		t.Fatalf("setup steps that changed nothing wrote %d audit rows", n)
	}
}

// TestSetupRuleStateRefusesAnotherMembersRule: a setup save changes only
// its own member's rules.
func TestSetupRuleStateRefusesAnotherMembersRule(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	other := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, migrationsChip)

	for _, state := range []string{"off", "active"} {
		if err := setupRuleState(t, db, other, id, state, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s of another member's rule = %v, want ErrNotFound", state, err)
		}
	}
	if r, _ := db.GetMemberRule(ctx, m, id); r.State != "active" {
		t.Fatalf("another member's Off left the rule %s", r.State)
	}
}

// TestSetupSaveLeavesAKeptRestriction: once the member forgot a setup
// rule's words and kept its restriction, a later setup save goes through,
// chip ticked or not, and leaves the restriction as it is.
func TestSetupSaveLeavesAKeptRestriction(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, migrationsChip)
	r, _ := db.GetMemberRule(ctx, m, id)
	if err := commitTx(t, db, true, func(tx *sql.Tx) error { return HoldRuleForForgetTx(ctx, tx, m, r.EntryID) }); err != nil {
		t.Fatal(err)
	}
	if again := addSetupRule(t, db, m, migrationsChip); again != id {
		t.Fatalf("ticked chip over a kept restriction = %s, want %s", again, id)
	}
	if err := setupRuleState(t, db, m, id, "off", true); err != nil {
		t.Fatalf("unticked chip over a kept restriction = %v", err)
	}
	if r, _ = db.GetMemberRule(ctx, m, id); r.State != "active" || !r.Held {
		t.Fatalf("kept restriction = %+v", r)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ?`, m); n != 1 {
		t.Fatalf("rules = %d, want the kept restriction only", n)
	}
}

// TestSetupSaveKeepsTheMembersChanges: a chip rule the member turned off
// stays off unless the save ticks the chip, which turns that same rule back
// on; a chip rule the member edited stands as edited.
func TestSetupSaveKeepsTheMembersChanges(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	id := addSetupRule(t, db, m, migrationsChip)
	r, _ := db.GetMemberRule(ctx, m, id)
	if _, err := db.SetMemberRuleState(ctx, m, id, r.ChangedAt, "off", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := setupRuleState(t, db, m, id, "off", true); err != nil {
		t.Fatal(err)
	}
	if r, _ = db.GetMemberRule(ctx, m, id); r.State != "off" {
		t.Fatalf("unticked save left the rule %s, want off", r.State)
	}
	if again := addSetupRule(t, db, m, migrationsChip); again != id {
		t.Fatalf("ticked save = %s, want the same rule %s", again, id)
	}
	if r, _ = db.GetMemberRule(ctx, m, id); r.State != "active" {
		t.Fatalf("ticked save left the rule %s, want active", r.State)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = ? AND target = ?`, AuditRuleOn, id); n != 1 {
		t.Fatalf("on audit rows = %d", n)
	}

	edit := enforced(m, "Ask me before changing any migration or schema", `{"path_glob":["**/migrations/**","**/schema/**"]}`)
	edit.Supersedes, edit.BaseChangedAt = id, r.ChangedAt
	edited, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if again := addSetupRule(t, db, m, migrationsChip); again != id {
		t.Fatalf("save after an edit = %s, want the edited rule's original %s", again, id)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND state = 'active'`, m); n != 1 {
		t.Fatalf("active rules = %d, want the edit only", n)
	}
	if r, _ = db.GetMemberRule(ctx, m, edited.ID); r.State != "active" {
		t.Fatalf("edit is %s", r.State)
	}
}

// TestSetupNeverChangesARuleSavedAnotherWay: a setup line equal to a rule
// the member saved in Settings is a rule of the setup's own, and a setup
// save never turns the Settings rule off.
func TestSetupNeverChangesARuleSavedAnotherWay(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	words := "Ask me before anything touches billing"
	msg, err := db.AddMemberRule(ctx, judged(m, words))
	if err != nil {
		t.Fatal(err)
	}
	id := addSetupRule(t, db, m, SetupRule{Key: "typed", Words: words, SourceRef: "setup:v1:q3:typed"})
	if id == msg.ID {
		t.Fatal("the setup line took over the member's own rule")
	}
	if err = setupRuleState(t, db, m, msg.ID, "off", true); err != nil {
		t.Fatal(err)
	}
	if r, _ := db.GetMemberRule(ctx, m, msg.ID); r.State != "active" {
		t.Fatalf("the member's own rule is %s after a setup Off", r.State)
	}
	if _, err = db.SetMemberRuleState(ctx, m, msg.ID, msg.ChangedAt, "off", device, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err = setupRuleState(t, db, m, msg.ID, "active", true); err != nil {
		t.Fatal(err)
	}
	if again := addSetupRule(t, db, m, SetupRule{Key: "typed", Words: words, SourceRef: "setup:v1:q3:typed"}); again != id {
		t.Fatalf("re-save = %s, want the setup's own rule %s", again, id)
	}
	if r, _ := db.GetMemberRule(ctx, m, msg.ID); r.State != "off" {
		t.Fatalf("the member's own rule is %s after a setup On and re-save, want off as the member left it", r.State)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE target = ? AND method IN (?, ?)`, msg.ID, AuditRuleOff, AuditRuleOn); n != 0 {
		t.Fatalf("setup wrote %d audit rows for the member's own rule", n)
	}
}

// storeSetupTx is SetupTx on the level and rules stores.
type storeSetupTx struct{ db *DB }

func (x storeSetupTx) ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l SetupLevel, w GrantWriter) (int, error) {
	return x.db.ApplySetupLevel(ctx, tx, m, l, w)
}

func (x storeSetupTx) AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r SetupRule, w GrantWriter) (string, error) {
	return x.db.AddSetupRule(ctx, tx, m, r, w)
}

func (x storeSetupTx) RuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string, w GrantWriter) error {
	return x.db.SetupRuleOff(ctx, tx, m, ruleID, w)
}

func (x storeSetupTx) RuleSeen(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string) (RuleSeen, error) {
	return x.db.SetupRuleSeen(ctx, tx, m, ruleID)
}

// TestSetupTypedLineMatchesItsExactWords: a typed line saved again with
// other case or spacing is a new rule, and the save turns the old one off;
// only surrounding spaces are ignored.
func TestSetupTypedLineMatchesItsExactWords(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db).ID
	typed := func(words string) SetupRule {
		return SetupRule{Key: "typed", Words: words, SourceRef: "setup:v1:q3:typed"}
	}
	r1, err := db.SaveAssistantSetup(ctx, storeSetupTx{db}, setupSave(m, 0, nil, typed("Ask before editing src/Foo")))
	if err != nil {
		t.Fatal(err)
	}
	old := r1.RuleIDs["typed"]
	r2, err := db.SaveAssistantSetup(ctx, storeSetupTx{db}, setupSave(m, r1.Version, nil, typed("  Ask before editing src/Foo ")))
	if err != nil {
		t.Fatal(err)
	}
	if r2.RuleIDs["typed"] != old {
		t.Fatalf("the same words with surrounding spaces = %s, want %s", r2.RuleIDs["typed"], old)
	}
	for _, words := range []string{"Ask before editing src/foo", "Ask before  editing src/foo"} {
		prev := r2.RuleIDs["typed"]
		if r2, err = db.SaveAssistantSetup(ctx, storeSetupTx{db}, setupSave(m, r2.Version, nil, typed(words))); err != nil {
			t.Fatal(err)
		}
		id := r2.RuleIDs["typed"]
		if id == prev {
			t.Fatalf("%q kept the rule %s", words, prev)
		}
		if r, _ := db.GetMemberRule(ctx, m, id); r.State != "active" || r.Words != words {
			t.Fatalf("new rule = %+v, want %q active", r, words)
		}
		if r, _ := db.GetMemberRule(ctx, m, prev); r.State != "off" {
			t.Fatalf("the old line's rule is %s, want off", r.State)
		}
	}
}
