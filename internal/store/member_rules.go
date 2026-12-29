package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The methods of the security audit entries the rule writer adds.
const (
	AuditRuleAdd  = "assistant.memory.rules.add"
	AuditRuleEdit = "assistant.memory.rules.edit"
)

const (
	maxActiveRules = 200
	ruleUndoWindow = 24 * time.Hour
)

var (
	// ErrRuleLimit refuses a rule past the member's active-rule limit.
	ErrRuleLimit = errors.New("You keep 200 rules; turn some off or remove them first.") //nolint:staticcheck // ST1005: the sentence the person reads
	// ErrRuleUndoWindow refuses Undo of a rule saved more than 24 hours ago.
	ErrRuleUndoWindow = errors.New("store: a rule can be undone only within 24 hours of saving it")
)

// RuleEntryWrite is what a rule's rules/ entry in the member's memory holds.
type RuleEntryWrite struct {
	Slug       string
	Body       string
	Workspace  domain.WorkspaceID
	SourceKind string
	SourceRef  string
	SaidAt     time.Time
	Reason     string
	ReasonBy   string
	UntilAt    *time.Time
	UntilEvent string
	// Supersedes is the entry of the rule this one replaces by Edit.
	Supersedes string
}

// RuleMirror is a change to a rule that came from a preference, mirrored
// to member_preferences while the memory switch is on.
type RuleMirror struct {
	Words     *string
	Workspace *domain.WorkspaceID
	Enabled   *bool
}

// ruleEntries writes a rule's rules/ entry in the rule's transaction. The
// memory store implements it.
type ruleEntries interface {
	putRuleEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleID string, w RuleEntryWrite) (string, error)
	// setRuleEntryStateTx sets the entry active, superseded or retired.
	setRuleEntryStateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID, state string) error
	mirrorPreferenceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string, change RuleMirror) error
}

func (d *DB) entries() ruleEntries {
	if d.ruleEntries == nil {
		return memoryRuleEntries{}
	}
	return d.ruleEntries
}

// RuleActor is the door and device of the person who changed a rule.
type RuleActor struct {
	Via    string
	Device string
}

// RuleWrite saves a narrowing rule. A Predicate makes it enforced; without
// one it is judged. The predicate is JSON the rules package validated. Supersedes with BaseChangedAt makes it the person's
// Edit of that rule; Merges turns the listed judged rules off. ownRule,
// set only by a setup save, writes a rule of its own rather than returning
// an identical one saved another way. widen, set only by AddWideningTx,
// saves a widening under id and the grant version that names it.
type RuleWrite struct {
	Member        domain.MemberID
	Words         string
	Source        string
	SourceRef     string
	SaidAt        time.Time
	Reason        string
	ReasonBy      string
	Workspace     domain.WorkspaceID
	WorkID        domain.RunID
	UntilAt       *time.Time
	UntilEvent    string
	Predicate     json.RawMessage
	Supersedes    string
	BaseChangedAt time.Time
	Merges        []string
	Actor         RuleActor
	ownRule       bool
	widen         *widenRow
}

// MemberRule is one row of member_rules.
type MemberRule struct {
	ID              string
	Member          domain.MemberID
	Workspace       domain.WorkspaceID
	WorkID          domain.RunID
	EntryID         string
	Words           string
	Source          string
	SourceRef       string
	SaidAt          time.Time
	Reason          string
	ReasonBy        string
	UntilAt         *time.Time
	UntilEvent      string
	Direction       string
	Enforcement     string
	Predicate       json.RawMessage
	State           string
	EndedReason     string
	Held            bool
	Supersedes      string
	FromPreference  bool
	KeepsHistory    bool
	ConfirmedVia    string
	ConfirmedDevice string
	AppliedCount    int
	LastAppliedAt   *time.Time
	ReviewedAt      *time.Time
	CreatedAt       time.Time
	ChangedAt       time.Time
}

// RuleEvent is one thing that happened to a rule; it holds no words.
type RuleEvent struct {
	Kind   string
	At     time.Time
	Via    string
	Device string
}

const memberRuleColumns = `id, member_id, COALESCE(workspace_id, ''), COALESCE(work_id, ''), COALESCE(entry_id, ''), words, source,
	source_ref, said_at, reason, reason_by, until_at, COALESCE(until_event, ''), direction, enforcement, predicate, state,
	ended_reason, held, COALESCE(supersedes, ''), from_preference, keeps_history, confirmed_via, confirmed_device,
	applied_count, last_applied_at, reviewed_at, created_at, changed_at`

func scanMemberRule(row interface{ Scan(...any) error }) (*MemberRule, error) {
	var (
		r                                  MemberRule
		saidAt, createdAt, changedAt       int64
		untilAt, lastAppliedAt, reviewedAt *int64
		predicate                          sql.NullString
		held, fromPreference, keepsHistory bool
	)
	if err := row.Scan(&r.ID, &r.Member, &r.Workspace, &r.WorkID, &r.EntryID, &r.Words, &r.Source, &r.SourceRef, &saidAt,
		&r.Reason, &r.ReasonBy, &untilAt, &r.UntilEvent, &r.Direction, &r.Enforcement, &predicate, &r.State, &r.EndedReason,
		&held, &r.Supersedes, &fromPreference, &keepsHistory, &r.ConfirmedVia, &r.ConfirmedDevice, &r.AppliedCount,
		&lastAppliedAt, &reviewedAt, &createdAt, &changedAt); err != nil {
		return nil, err
	}
	if predicate.Valid {
		r.Predicate = json.RawMessage(predicate.String)
	}
	r.Held, r.FromPreference, r.KeepsHistory = held, fromPreference, keepsHistory
	r.SaidAt, r.CreatedAt, r.ChangedAt = decodeTime(saidAt), decodeTime(createdAt), decodeTime(changedAt)
	r.UntilAt, r.LastAppliedAt, r.ReviewedAt = decodeTimePtr(untilAt), decodeTimePtr(lastAppliedAt), decodeTimePtr(reviewedAt)
	return &r, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// getMemberRule reads a rule of member; another member's id answers as a
// missing one.
func getMemberRule(ctx context.Context, q rowQuerier, member domain.MemberID, id string) (*MemberRule, error) {
	r, err := scanMemberRule(q.QueryRowContext(ctx, `SELECT `+memberRuleColumns+` FROM member_rules WHERE member_id = ? AND id = ?`, member, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: rule %s", ErrNotFound, id)
	}
	return r, err
}

// HasMemberRules reports whether member saved any rule, in any state:
// with -assistant-memory off, that member's rules keep applying.
func (d *DB) HasMemberRules(ctx context.Context, member domain.MemberID) (bool, error) {
	var has bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM member_rules WHERE member_id = ?)`, member).Scan(&has); err != nil {
		return false, fmt.Errorf("store: whether rules are saved: %w", err)
	}
	return has, nil
}

// GetMemberRule reads one of member's rules.
func (d *DB) GetMemberRule(ctx context.Context, member domain.MemberID, id string) (*MemberRule, error) {
	if err := d.lapse(ctx, member, time.Now().UTC()); err != nil {
		return nil, err
	}
	return getMemberRule(ctx, d.db, member, id)
}

// MemberRuleEvents lists what happened to one of member's rules, oldest
// first.
func (d *DB) MemberRuleEvents(ctx context.Context, member domain.MemberID, id string) ([]RuleEvent, error) {
	if _, err := getMemberRule(ctx, d.db, member, id); err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT kind, at, via, device FROM member_rule_events WHERE member_id = ? AND rule_id = ? ORDER BY id`, member, id)
	if err != nil {
		return nil, err
	}
	evs, err := collect(rows, func(row interface{ Scan(...any) error }) (*RuleEvent, error) {
		var e RuleEvent
		var at int64
		if err = row.Scan(&e.Kind, &at, &e.Via, &e.Device); err != nil {
			return nil, err
		}
		e.At = decodeTime(at)
		return &e, nil
	})
	out := make([]RuleEvent, len(evs))
	for i, e := range evs {
		out[i] = *e
	}
	return out, err
}

// RuleList selects member's rules: View active (active, off and held),
// ended (superseded and retired) or all; Workspace keeps that workspace's
// rules and those for every workspace.
type RuleList struct {
	View      string
	Workspace domain.WorkspaceID
}

// ListMemberRules lists member's rules, newest first.
func (d *DB) ListMemberRules(ctx context.Context, member domain.MemberID, q RuleList) ([]MemberRule, error) {
	if err := d.lapse(ctx, member, time.Now().UTC()); err != nil {
		return nil, err
	}
	where := ` WHERE member_id = ?`
	args := []any{member}
	switch q.View {
	case "active":
		where += ` AND state IN ('active', 'off')`
	case "ended":
		where += ` AND state IN ('superseded', 'retired')`
	case "all", "":
	default:
		return nil, fmt.Errorf("store: rule list view %q is not active, ended or all", q.View)
	}
	if q.Workspace != "" {
		where += ` AND (workspace_id IS NULL OR workspace_id = ?)`
		args = append(args, q.Workspace)
	}
	return queryMemberRules(ctx, d.db, `SELECT `+memberRuleColumns+` FROM member_rules`+where+` ORDER BY created_at DESC, id`, args...)
}

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryMemberRules(ctx context.Context, q rowsQuerier, query string, args ...any) ([]MemberRule, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	rs, err := collect(rows, scanMemberRule)
	if err != nil {
		return nil, err
	}
	out := make([]MemberRule, len(rs))
	for i, r := range rs {
		out[i] = *r
	}
	return out, nil
}

// AddMemberRule saves a rule, its rules/ entry, its event and its audit
// entry in one transaction.
func (d *DB) AddMemberRule(ctx context.Context, w RuleWrite) (*MemberRule, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := d.addMemberRuleTx(ctx, tx, w)
	if err != nil {
		return nil, err
	}
	return r, tx.Commit()
}

// addMemberRuleTx is AddMemberRule inside the caller's transaction, so a
// grant writer can add a grant version in the same one.
func (d *DB) addMemberRuleTx(ctx context.Context, tx *sql.Tx, w RuleWrite) (*MemberRule, error) {
	now := time.Now().UTC()
	var predicate *string
	enforcement := "judged"
	if w.Predicate != nil {
		var compact bytes.Buffer
		if err := json.Compact(&compact, w.Predicate); err != nil {
			return nil, fmt.Errorf("store: rule predicate: %w", err)
		}
		s := compact.String()
		predicate, enforcement = &s, "enforced"
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND state = 'active'`, w.Member).Scan(&active); err != nil {
		return nil, err
	}
	if w.Supersedes == "" && !w.ownRule && w.widen == nil {
		if same, err := identicalRule(ctx, tx, w, predicate); err != nil || same != nil {
			return same, err
		}
	}
	var old *MemberRule
	if w.Supersedes != "" {
		var err error
		if old, err = getMemberRule(ctx, tx, w.Member, w.Supersedes); err != nil {
			return nil, err
		}
		if old.Direction != "narrow" {
			return nil, fmt.Errorf("%w: rule %s lets your Assistant do more; turn it off and say the new rule instead", ErrConflict, old.ID)
		}
		if old.State != "active" || old.Held {
			return nil, fmt.Errorf("%w: rule %s is not an active rule with words", ErrConflict, old.ID)
		}
		if !old.ChangedAt.Equal(w.BaseChangedAt) {
			return nil, fmt.Errorf("%w: rule %s changed since it was read", ErrConflict, old.ID)
		}
		if old.KeepsHistory {
			if err := d.setRuleState(ctx, tx, old, "superseded", "edit", now); err != nil {
				return nil, err
			}
		}
		active--
	}
	if active+1-len(w.Merges) > maxActiveRules {
		return nil, ErrRuleLimit
	}
	for _, id := range w.Merges {
		m, err := getMemberRule(ctx, tx, w.Member, id)
		if err != nil {
			return nil, err
		}
		if m.State != "active" || m.Enforcement != "judged" || m.Held {
			return nil, fmt.Errorf("store: rule %s is not an active judged rule, so it cannot be merged", id)
		}
		if err := d.endRuleTx(ctx, tx, m, "off", "off", now); err != nil {
			return nil, err
		}
		if err := addRuleEvent(ctx, tx, m, "off", now, w.Actor); err != nil {
			return nil, err
		}
	}
	if old != nil && !old.KeepsHistory {
		return d.replaceRuleTx(ctx, tx, old, w, enforcement, predicate, now)
	}
	id, err := newID("rul")
	if err != nil {
		return nil, err
	}
	if w.widen != nil {
		id = w.widen.id
	}
	slug, err := ruleSlug(ctx, tx, w.Member, w.Words)
	if err != nil {
		return nil, err
	}
	ew := RuleEntryWrite{Slug: slug, Body: w.Words, Workspace: w.Workspace, SourceKind: w.Source, SourceRef: w.SourceRef,
		SaidAt: w.SaidAt, Reason: w.Reason, ReasonBy: w.ReasonBy, UntilAt: w.UntilAt, UntilEvent: w.UntilEvent}
	if old != nil {
		ew.Supersedes = old.EntryID
	}
	entryID, err := d.entries().putRuleEntryTx(ctx, tx, w.Member, id, ew)
	if err != nil {
		return nil, fmt.Errorf("store: save rule entry: %w", err)
	}
	fromPreference, keepsHistory := false, true
	if old != nil {
		fromPreference, keepsHistory = old.FromPreference, old.KeepsHistory
		if old.FromPreference {
			if err = d.entries().mirrorPreferenceTx(ctx, tx, w.Member, old.EntryID, RuleMirror{Words: &w.Words, Workspace: &w.Workspace}); err != nil {
				return nil, fmt.Errorf("store: rule %s preference: %w", old.ID, err)
			}
		}
	}
	if err = insertMemberRule(ctx, tx, id, entryID, w, enforcement, predicate, fromPreference, keepsHistory, now); err != nil {
		return nil, err
	}
	r, err := getMemberRule(ctx, tx, w.Member, id)
	if err != nil {
		return nil, err
	}
	kind, method := "saved", AuditRuleAdd
	if old != nil {
		kind, method = "edited", AuditRuleEdit
	}
	if err := addRuleEvent(ctx, tx, r, kind, now, w.Actor); err != nil {
		return nil, err
	}
	if err := addAudit(ctx, tx, &AuditEntry{At: now, Member: w.Member, Via: w.Actor.Via, Method: method,
		WorkspaceID: string(w.Workspace), Target: id, Security: true}); err != nil {
		return nil, err
	}
	return r, nil
}

// replaceRuleTx is an Edit of old, a rule that keeps no history: its row,
// its entry and its preference take w in place, and no copy of the
// replaced words stays.
func (d *DB) replaceRuleTx(ctx context.Context, tx *sql.Tx, old *MemberRule, w RuleWrite, enforcement string, predicate *string, now time.Time) (*MemberRule, error) {
	saidAt, err := encodeTime(w.SaidAt)
	if err != nil {
		return nil, err
	}
	untilAt, err := encodeTimePtr(w.UntilAt)
	if err != nil {
		return nil, err
	}
	at, err := encodeTime(now)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET workspace_id = NULLIF(?, ''), work_id = NULLIF(?, ''), words = ?,
		source = ?, source_ref = ?, said_at = ?, reason = ?, reason_by = ?, until_at = ?, until_event = NULLIF(?, ''),
		enforcement = ?, predicate = ?, confirmed_via = ?, confirmed_device = ?, changed_at = ?
		WHERE member_id = ? AND id = ?`,
		w.Workspace, w.WorkID, w.Words, w.Source, w.SourceRef, saidAt, w.Reason, w.ReasonBy, untilAt, w.UntilEvent,
		enforcement, predicate, w.Actor.Via, w.Actor.Device, at, w.Member, old.ID); err != nil {
		return nil, fmt.Errorf("store: edit rule %s: %w", old.ID, err)
	}
	if old.EntryID != "" {
		ew := RuleEntryWrite{Body: w.Words, Workspace: w.Workspace, SourceKind: w.Source, SourceRef: w.SourceRef,
			SaidAt: w.SaidAt, Reason: w.Reason, ReasonBy: w.ReasonBy, UntilAt: w.UntilAt, UntilEvent: w.UntilEvent}
		if _, err = d.entries().putRuleEntryTx(ctx, tx, w.Member, old.ID, ew); err != nil {
			return nil, fmt.Errorf("store: rule %s entry: %w", old.ID, err)
		}
		if old.FromPreference {
			if err = d.entries().mirrorPreferenceTx(ctx, tx, w.Member, old.EntryID, RuleMirror{Words: &w.Words, Workspace: &w.Workspace}); err != nil {
				return nil, fmt.Errorf("store: rule %s preference: %w", old.ID, err)
			}
		}
	}
	r, err := getMemberRule(ctx, tx, w.Member, old.ID)
	if err != nil {
		return nil, err
	}
	if err = addRuleEvent(ctx, tx, r, "edited", now, w.Actor); err != nil {
		return nil, err
	}
	if err = addAudit(ctx, tx, &AuditEntry{At: now, Member: w.Member, Via: w.Actor.Via, Method: AuditRuleEdit,
		WorkspaceID: string(w.Workspace), Target: r.ID, Security: true}); err != nil {
		return nil, err
	}
	return r, nil
}

// importPreferenceRuleTx writes preference p's judged narrow rule rul-X,
// naming its entry entryID, off for a disabled preference. It skips the
// rule limit and the identical-rule check: every preference is its own
// rule.
func importPreferenceRuleTx(ctx context.Context, tx *sql.Tx, p Preference, entryID string, history bool) error {
	source, err := preferenceSourceKind(p.Source)
	if err != nil {
		return err
	}
	id := "rul-" + strings.TrimPrefix(p.ID, "pref-")
	w := RuleWrite{Member: p.MemberID, Words: p.Text, Source: source, SourceRef: p.SourceRef, SaidAt: p.CreatedAt,
		Workspace: domain.WorkspaceID(p.WorkspaceID)}
	now := time.Now().UTC()
	if err = insertMemberRule(ctx, tx, id, entryID, w, "judged", nil, true, history, now); err != nil {
		return err
	}
	if !p.Enabled {
		if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET state = 'off', ended_reason = 'off' WHERE member_id = ? AND id = ?`,
			p.MemberID, id); err != nil {
			return fmt.Errorf("store: sync preference rule: %w", err)
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET rule_id = ? WHERE member_id = ? AND id = ?`, id, p.MemberID, entryID); err != nil {
		return fmt.Errorf("store: sync preference rule: %w", mapConstraint(err, ErrConflict))
	}
	return nil
}

func insertMemberRule(ctx context.Context, tx *sql.Tx, id, entryID string, w RuleWrite, enforcement string, predicate *string, fromPreference, keepsHistory bool, now time.Time) error {
	saidAt, err := encodeTime(w.SaidAt)
	if err != nil {
		return err
	}
	untilAt, err := encodeTimePtr(w.UntilAt)
	if err != nil {
		return err
	}
	at, err := encodeTime(now)
	if err != nil {
		return err
	}
	direction, grant := "narrow", widenRow{}
	if w.widen != nil {
		direction, grant = "widen", *w.widen
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO member_rules (id, member_id, workspace_id, work_id, entry_id, words, source, source_ref,
		said_at, reason, reason_by, until_at, until_event, direction, enforcement, predicate, state, supersedes, from_preference,
		keeps_history, grant_id, grant_version, confirmed_via, confirmed_device, created_at, changed_at)
		VALUES (?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, 'active', NULLIF(?, ''), ?, ?,
			NULLIF(?, ''), NULLIF(?, 0), ?, ?, ?, ?)`,
		id, w.Member, w.Workspace, w.WorkID, entryID, w.Words, w.Source, w.SourceRef, saidAt, w.Reason, w.ReasonBy, untilAt,
		w.UntilEvent, direction, enforcement, predicate, w.Supersedes, fromPreference, keepsHistory, grant.grantID, grant.grantVersion,
		w.Actor.Via, w.Actor.Device, at, at)
	if err != nil {
		return fmt.Errorf("store: save rule: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

// identicalRule is member's active rule with the same normalized words,
// scope, direction and predicate as w, if any.
func identicalRule(ctx context.Context, tx *sql.Tx, w RuleWrite, predicate *string) (*MemberRule, error) {
	rules, err := queryMemberRules(ctx, tx, `SELECT `+memberRuleColumns+` FROM member_rules
		WHERE member_id = ? AND state = 'active' AND held = 0 AND direction = 'narrow'
			AND COALESCE(workspace_id, '') = ? AND COALESCE(work_id, '') = ? AND predicate IS ?`,
		w.Member, w.Workspace, w.WorkID, predicate)
	if err != nil {
		return nil, err
	}
	words := normalizeWords(w.Words)
	for _, r := range rules {
		if normalizeWords(r.Words) == words {
			return &r, nil
		}
	}
	return nil, nil
}

func normalizeWords(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

var slugUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

const maxRuleSlug = 48

// ruleSlug names a rule's entry from its first words; a slug one of
// member's rules/ entries holds takes a -2 (or later) suffix.
func ruleSlug(ctx context.Context, tx *sql.Tx, member domain.MemberID, words string) (string, error) {
	base := slugOf(words)
	rows, err := tx.QueryContext(ctx, `SELECT slug FROM assistant_memory WHERE member_id = ? AND kind = 'rule'`, member)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			_ = rows.Close()
			return "", err
		}
		taken[other] = true
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	slug := base
	for n := 2; taken[slug]; n++ {
		slug = fmt.Sprintf("%s-%d", base, n)
	}
	return slug, nil
}

// slugOf leaves room for a suffix within the 48 characters of a slug.
func slugOf(words string) string {
	s := strings.Trim(slugUnsafe.ReplaceAllString(strings.ToLower(words), "-"), "-")
	if len(s) > maxRuleSlug-3 {
		s = strings.TrimRight(s[:maxRuleSlug-3], "-")
	}
	if s == "" {
		return "rule"
	}
	return s
}

func addRuleEvent(ctx context.Context, tx *sql.Tx, r *MemberRule, kind string, at time.Time, by RuleActor) error {
	n, err := encodeTime(at)
	if err != nil {
		return err
	}
	via := by.Via
	if via == "" {
		via = "server"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO member_rule_events (rule_id, member_id, kind, at, via, device) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ID, r.Member, kind, n, via, by.Device)
	return err
}

// entryStateFor is the state of a rule's entry for the rule's state.
func entryStateFor(state string) string {
	switch state {
	case "active", "superseded":
		return state
	}
	return "retired"
}

// endRuleTx moves r to state with reason, its entry with it, and mirrors
// whether it is on to the preference it came from.
func (d *DB) endRuleTx(ctx context.Context, tx *sql.Tx, r *MemberRule, state, reason string, now time.Time) error {
	if err := d.setRuleState(ctx, tx, r, state, reason, now); err != nil {
		return err
	}
	return d.mirrorEnabled(ctx, tx, r, state == "active")
}

// setRuleState moves r to state with reason, and its entry with it.
func (d *DB) setRuleState(ctx context.Context, tx *sql.Tx, r *MemberRule, state, reason string, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE member_rules SET state = ?, ended_reason = ?, changed_at = ?,
		left_out = CASE WHEN ?1 = 'active' THEN 0 ELSE left_out END
		WHERE member_id = ? AND id = ?`,
		state, reason, at, r.Member, r.ID); err != nil {
		return fmt.Errorf("store: change rule %s: %w", r.ID, err)
	}
	if r.EntryID == "" {
		return nil
	}
	if err := d.entries().setRuleEntryStateTx(ctx, tx, r.Member, r.EntryID, entryStateFor(state)); err != nil {
		return fmt.Errorf("store: rule %s entry: %w", r.ID, err)
	}
	return nil
}

func (d *DB) mirrorEnabled(ctx context.Context, tx *sql.Tx, r *MemberRule, enabled bool) error {
	if !r.FromPreference || r.EntryID == "" {
		return nil
	}
	if err := d.entries().mirrorPreferenceTx(ctx, tx, r.Member, r.EntryID, RuleMirror{Enabled: &enabled}); err != nil {
		return fmt.Errorf("store: rule %s preference: %w", r.ID, err)
	}
	return nil
}
