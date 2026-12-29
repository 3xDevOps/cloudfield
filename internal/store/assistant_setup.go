package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// AuditSetupSave is the method of the audit entry each setup save writes.
const AuditSetupSave = "assistant.setup.save"

// The paths a member's setup takes: a member new to the Assistant gets the
// setup questions, one who used it before gets the card.
const (
	SetupPathNew      = "new"
	SetupPathExisting = "existing"
)

// ErrSetupConflict refuses a setup save against a record or level version
// that is no longer current.
var ErrSetupConflict = errors.New("store: setup was saved since you loaded it")

// SetupLevel is the level a setup save applies through SetupTx.ApplyLevel.
// BaseVersion is the level version the member's form showed; 0 says no
// level was saved, so the writer refuses it once one is.
// StepsOn are the steps switched on at the save and Accept those the save
// accepts; a step switched on later is in neither.
type SetupLevel struct {
	Level       string
	BaseVersion int
	Source      string
	SourceRef   string
	Words       string
	StepsOn     []int
	Accept      []int
}

// SetupRule is one ask-me-first rule from the setup's third question. Key
// is its chip, or "typed" for the member's own line; PathGlobs is empty for
// a rule the Assistant judges.
type SetupRule struct {
	Key       string
	Words     string
	SourceRef string
	PathGlobs []string
}

// RuleSeen is what a setup form shows of one rule: its words, its state
// (active, off, superseded by an edit or retired) and whether it is a
// restriction the member kept.
type RuleSeen struct {
	Words string
	State string
	Held  bool
}

// TypedRuleKey is the rule key of the member's own typed line.
const TypedRuleKey = "typed"

// SetupTx writes the level and the rules of a setup save inside its
// transaction. ApplyLevel refuses a level whose version is not
// l.BaseVersion, 0 included, with an error matching ErrConflict. AddRule
// returns the id of an identical active rule without writing another.
// RuleSeen reads one of the member's rules in the transaction.
type SetupTx interface {
	ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l SetupLevel, w GrantWriter) (int, error)
	AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r SetupRule, w GrantWriter) (string, error)
	RuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string, w GrantWriter) error
	RuleSeen(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string) (RuleSeen, error)
}

// SetupRuleSeen is SetupTx's RuleSeen on the rule store.
func (d *DB) SetupRuleSeen(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string) (RuleSeen, error) {
	r, err := getMemberRule(ctx, tx, m, ruleID)
	if err != nil {
		return RuleSeen{}, err
	}
	return RuleSeen{Words: r.Words, State: r.State, Held: r.Held}, nil
}

// ApplySetupLevel is SetupTx's ApplyLevel on the level store: base 0 is a
// first save, refused once a level is saved.
func (d *DB) ApplySetupLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l SetupLevel, w GrantWriter) (int, error) {
	return d.ApplyLevelTx(ctx, tx, LevelChange{Member: m, Level: Level(l.Level), StepsOn: l.StepsOn, Accept: l.Accept,
		Words: l.Words, SourceRef: l.SourceRef, Writer: w, BaseVersion: l.BaseVersion, FirstSave: l.BaseVersion == 0})
}

// SetupSave is one save of a member's setup. Level is nil when the save
// writes no level; Rules, when not nil, replace the setup's rules: a rule
// the save no longer names is turned off.
type SetupSave struct {
	Member      domain.MemberID
	BaseVersion int
	FormVersion int
	Path        string
	Outcome     string
	Level       *SetupLevel
	Chips       []string
	Rules       []SetupRule
	// Locked maps answers whose rule only Settings > Rules changes to
	// that rule; a save with Rules keeps them as they are.
	Locked map[string]string
	// Seen is each rule as the member's form showed it; a rule that reads
	// otherwise in the save's transaction makes the save a conflict.
	Seen    map[string]RuleSeen
	Wording []byte
	Digest  string
	Writer  GrantWriter
	At      time.Time
}

// SetupRecord is what a member's setup holds: the answers live in their
// level and rules, so it keeps no words of the member.
type SetupRecord struct {
	Member        domain.MemberID
	Version       int
	FormVersion   int
	Path          string
	Outcome       string
	Merge         string
	Chips         []string
	RuleIDs       map[string]string
	Wording       []byte
	WordingDigest string
	Offers        int
	Via           string
	Device        string
	TakenAt       *time.Time
	ShownAt       time.Time
	AnsweredAt    *time.Time
	ChangedAt     time.Time
	// SetUpAt is the first save with outcome defaults, answered or kept.
	SetUpAt *time.Time
}

const setupColumns = `member_id, version, form_version, path, outcome, merge, chips, rule_ids, wording, wording_digest,
	offers, via, device, taken_at, shown_at, answered_at, changed_at, set_up_at`

// AssistantSetup returns the member's setup record, ErrNotFound when none.
func (d *DB) AssistantSetup(ctx context.Context, m domain.MemberID) (*SetupRecord, error) {
	r, err := getSetup(ctx, d.db, m)
	if err != nil {
		return nil, fmt.Errorf("store: assistant setup: %w", err)
	}
	return r, nil
}

// SetUpAt returns when member set up their Assistant: their first setup
// saved with its defaults, its answers or their settings kept. A later
// save of any outcome leaves it where it is. ok is false before that.
func (d *DB) SetUpAt(ctx context.Context, m domain.MemberID) (at time.Time, ok bool, err error) {
	r, err := getSetup(ctx, d.db, m)
	if errors.Is(err, ErrNotFound) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: assistant setup: %w", err)
	}
	if r.SetUpAt == nil {
		return time.Time{}, false, nil
	}
	return *r.SetUpAt, true, nil
}

// SetupExisting reports whether the member used the Assistant before the
// setup questions: an approval choice made, auto-approval on, an approval
// rule, or a grant or Pause.
func (d *DB) SetupExisting(ctx context.Context, m domain.MemberID) (bool, error) {
	var existing bool
	if err := d.db.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM assistant_settings WHERE member_id = ? AND (approval_chosen OR auto_approve))
		OR EXISTS (SELECT 1 FROM assistant_rules WHERE member_id = ?)
		OR EXISTS (SELECT 1 FROM delegate_grants WHERE member_id = ?)
		OR EXISTS (SELECT 1 FROM delegate_pauses WHERE member_id = ?)`, m, m, m, m).Scan(&existing); err != nil {
		return false, fmt.Errorf("store: setup existing: %w", err)
	}
	return existing, nil
}

// SetupAnswersGrant reports whether the member's current grant in any
// workspace lets their Assistant answer questions at now: not revoked, not
// expired, and holding the capability.
func (d *DB) SetupAnswersGrant(ctx context.Context, m domain.MemberID, now time.Time) (bool, error) {
	at, err := encodeTime(now)
	if err != nil {
		return false, err
	}
	var held bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM delegate_grants g
		JOIN delegate_grant_versions v ON v.grant_id = g.id AND v.version = g.version
		JOIN delegate_grant_capabilities c ON c.grant_id = g.id AND c.version = g.version
		WHERE g.member_id = ? AND c.capability = ? AND NOT v.revoked AND (v.expires_at IS NULL OR v.expires_at > ?))`,
		m, CapAnswerQuestions, at).Scan(&held); err != nil {
		return false, fmt.Errorf("store: setup answers grant: %w", err)
	}
	return held, nil
}

// SetupAgents lists the agents whose sessions the setup checks: the
// member's launch-default agent first, then each agent they have a login
// for, by name, at most limit.
func (d *DB) SetupAgents(ctx context.Context, m domain.MemberID, limit int) ([]string, error) {
	var first string
	err := d.db.QueryRowContext(ctx, `SELECT agent FROM launch_defaults WHERE member_id = ?`, m).Scan(&first)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: setup agents: %w", err)
	}
	out := []string{}
	if first != "" {
		out = append(out, first)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT agent FROM agent_logins WHERE member_id = ? ORDER BY agent`, m)
	if err != nil {
		return nil, fmt.Errorf("store: setup agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var agent string
		if err := rows.Scan(&agent); err != nil {
			return nil, fmt.Errorf("store: setup agents: %w", err)
		}
		if !slices.Contains(out, agent) {
			out = append(out, agent)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: setup agents: %w", err)
	}
	return out[:min(len(out), limit)], nil
}

// SetupStore is the setup record's store.
type SetupStore interface {
	AssistantSetup(ctx context.Context, m domain.MemberID) (*SetupRecord, error)
	SetupExisting(ctx context.Context, m domain.MemberID) (bool, error)
	SetupAnswersGrant(ctx context.Context, m domain.MemberID, now time.Time) (bool, error)
	SaveAssistantSetup(ctx context.Context, x SetupTx, s SetupSave) (*SetupRecord, error)
	SetupAgents(ctx context.Context, m domain.MemberID, limit int) ([]string, error)
}

var _ SetupStore = (*DB)(nil)

// SaveAssistantSetup writes s in one transaction: the level through x, the
// rules through x, the record and its audit entry. A record version other
// than s.BaseVersion, or a stale level version, writes nothing and returns
// ErrSetupConflict; any other error rolls everything back.
func (d *DB) SaveAssistantSetup(ctx context.Context, x SetupTx, s SetupSave) (*SetupRecord, error) {
	var out *SetupRecord
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		cur, err := getSetup(ctx, tx, s.Member)
		switch {
		case errors.Is(err, ErrNotFound):
			cur = nil
		case err != nil:
			return err
		}
		version, levelVersion := 0, 0
		if cur != nil {
			version = cur.Version
		}
		if version != s.BaseVersion {
			return fmt.Errorf("%w: the setup is at version %d, not %d", ErrSetupConflict, version, s.BaseVersion)
		}
		for _, id := range slices.Sorted(maps.Keys(s.Seen)) {
			now, rerr := x.RuleSeen(ctx, tx, s.Member, id)
			if rerr != nil {
				return fmt.Errorf("read rule %s: %w", id, rerr)
			}
			if now != s.Seen[id] {
				return fmt.Errorf("%w: rule %s changed since the form was read", ErrSetupConflict, id)
			}
		}
		next := SetupRecord{Member: s.Member, Version: version + 1, FormVersion: s.FormVersion, Path: s.Path, Outcome: s.Outcome,
			Merge: "unasked", Chips: slices.Clone(s.Chips), RuleIDs: map[string]string{}, Wording: s.Wording, WordingDigest: s.Digest,
			Via: s.Writer.Via, Device: s.Writer.Device, ShownAt: s.At, ChangedAt: s.At}
		if cur != nil {
			next.Merge, next.Offers, next.ShownAt, next.TakenAt, next.AnsweredAt = cur.Merge, cur.Offers, cur.ShownAt, cur.TakenAt, cur.AnsweredAt
			next.SetUpAt = cur.SetUpAt
			next.RuleIDs = cur.RuleIDs
			if s.Rules == nil {
				next.Chips = cur.Chips
			}
		}
		if next.Chips == nil {
			next.Chips = []string{}
		}
		if s.Outcome == "shown" {
			next.Offers++
		}
		if s.Outcome == "answered" {
			at := s.At
			next.AnsweredAt = &at
		}
		if next.SetUpAt == nil && (s.Outcome == "defaults" || s.Outcome == "answered" || s.Outcome == "kept") {
			at := s.At
			next.SetUpAt = &at
		}
		if s.Level != nil {
			lv, lerr := x.ApplyLevel(ctx, tx, s.Member, *s.Level, s.Writer)
			if errors.Is(lerr, ErrConflict) {
				return fmt.Errorf("%w: %w", ErrSetupConflict, lerr)
			}
			if lerr != nil {
				return fmt.Errorf("apply level %s: %w", s.Level.Level, lerr)
			}
			levelVersion = lv
		}
		if next.TakenAt == nil && s.Outcome != "card_shown" && s.Outcome != "kept" {
			at := s.At
			next.TakenAt = &at
		}
		if s.Rules != nil {
			ids, rerr := replaceSetupRules(ctx, tx, x, s, next.RuleIDs)
			if rerr != nil {
				return rerr
			}
			next.RuleIDs = ids
		}
		if err := putSetup(ctx, tx, &next); err != nil {
			return err
		}
		// The entry names the rules of the answers saved, not those kept
		// mapped while off.
		var ruleIDs []string
		for _, key := range next.Chips {
			if id := next.RuleIDs[key]; id != "" {
				ruleIDs = append(ruleIDs, id)
			}
		}
		if slices.ContainsFunc(s.Rules, func(r SetupRule) bool { return r.Key == TypedRuleKey }) {
			ruleIDs = append(ruleIDs, next.RuleIDs[TypedRuleKey])
		}
		slices.Sort(ruleIDs)
		target := s.Outcome
		if s.Level != nil {
			target += " " + s.Level.Level
		}
		if len(ruleIDs) > 0 {
			target += " rules " + fmt.Sprint(ruleIDs)
		}
		if s.Writer.Device != "" {
			target += " device " + s.Writer.Device
		}
		if err := addAudit(ctx, tx, &AuditEntry{At: s.At, Member: s.Writer.By, Via: s.Writer.Via, Method: AuditSetupSave,
			Target: target, Security: true, GrantVersion: levelVersion}); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: save assistant setup: %w", err)
	}
	return out, nil
}

// replaceSetupRules adds each rule of s (an unchanged one keeps its id)
// and turns off each earlier setup rule s no longer holds.
func replaceSetupRules(ctx context.Context, tx *sql.Tx, x SetupTx, s SetupSave, before map[string]string) (map[string]string, error) {
	// Every rule the setup wrote stays mapped, so one turned back on in
	// Settings > Rules shows ticked again.
	after := maps.Clone(before)
	if after == nil {
		after = map[string]string{}
	}
	maps.Copy(after, s.Locked)
	requested := map[string]SetupRule{}
	for _, r := range s.Rules {
		requested[r.Key] = r
	}
	// What the save drops is turned off before anything is added, so a
	// swap at the rule limit fits.
	for _, key := range slices.Sorted(maps.Keys(before)) {
		if _, locked := s.Locked[key]; locked {
			continue
		}
		r, ok := requested[key]
		drop := !ok
		if ok && key == TypedRuleKey {
			prior, err := x.RuleSeen(ctx, tx, s.Member, before[key])
			if err != nil {
				return nil, fmt.Errorf("read rule %s: %w", key, err)
			}
			drop = strings.TrimSpace(prior.Words) != strings.TrimSpace(r.Words)
		}
		if drop {
			if err := x.RuleOff(ctx, tx, s.Member, before[key], s.Writer); err != nil {
				return nil, fmt.Errorf("turn off rule %s: %w", key, err)
			}
		}
	}
	for _, r := range s.Rules {
		id, err := x.AddRule(ctx, tx, s.Member, r, s.Writer)
		if err != nil {
			return nil, fmt.Errorf("add rule %s: %w", r.Key, err)
		}
		after[r.Key] = id
	}
	return after, nil
}

func putSetup(ctx context.Context, tx *sql.Tx, r *SetupRecord) error {
	chips, err := json.Marshal(r.Chips)
	if err != nil {
		return err
	}
	ruleIDs, err := json.Marshal(r.RuleIDs)
	if err != nil {
		return err
	}
	shown, err := encodeTime(r.ShownAt)
	if err != nil {
		return err
	}
	changed, err := encodeTime(r.ChangedAt)
	if err != nil {
		return err
	}
	taken, err := encodeTimePtr(r.TakenAt)
	if err != nil {
		return err
	}
	answered, err := encodeTimePtr(r.AnsweredAt)
	if err != nil {
		return err
	}
	setUp, err := encodeTimePtr(r.SetUpAt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO assistant_setup (`+setupColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (member_id) DO UPDATE SET version = excluded.version, form_version = excluded.form_version, path = excluded.path,
		outcome = excluded.outcome, merge = excluded.merge, chips = excluded.chips, rule_ids = excluded.rule_ids, wording = excluded.wording,
		wording_digest = excluded.wording_digest, offers = excluded.offers, via = excluded.via, device = excluded.device,
		taken_at = excluded.taken_at, shown_at = excluded.shown_at, answered_at = excluded.answered_at, changed_at = excluded.changed_at,
		set_up_at = excluded.set_up_at`,
		r.Member, r.Version, r.FormVersion, r.Path, r.Outcome, r.Merge, string(chips), string(ruleIDs), string(r.Wording), r.WordingDigest,
		r.Offers, r.Via, r.Device, taken, shown, answered, changed, setUp)
	return mapConstraint(err, ErrNotFound)
}

func getSetup(ctx context.Context, q queryRower, m domain.MemberID) (*SetupRecord, error) {
	var (
		r                       SetupRecord
		chips, ruleIDs, wording string
		taken, answered, setUp  *int64
		shown, changed          int64
	)
	err := q.QueryRowContext(ctx, `SELECT `+setupColumns+` FROM assistant_setup WHERE member_id = ?`, m).Scan(&r.Member, &r.Version,
		&r.FormVersion, &r.Path, &r.Outcome, &r.Merge, &chips, &ruleIDs, &wording, &r.WordingDigest, &r.Offers, &r.Via, &r.Device,
		&taken, &shown, &answered, &changed, &setUp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(chips), &r.Chips); err != nil {
		return nil, fmt.Errorf("chips: %w", err)
	}
	if err := json.Unmarshal([]byte(ruleIDs), &r.RuleIDs); err != nil {
		return nil, fmt.Errorf("rule ids: %w", err)
	}
	r.Wording = []byte(wording)
	r.TakenAt, r.AnsweredAt, r.SetUpAt = decodeTimePtr(taken), decodeTimePtr(answered), decodeTimePtr(setUp)
	r.ShownAt, r.ChangedAt = decodeTime(shown), decodeTime(changed)
	return &r, nil
}
