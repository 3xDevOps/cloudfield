package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Level is a preset over a member's Assistant grant.
type Level string

const (
	LevelAskEverything Level = "ask_everything"
	LevelAnswerRoutine Level = "answer_routine"
	LevelKeepMoving    Level = "keep_moving"
	LevelCarry         Level = "carry"
)

// Levels lists every level from the lowest rank; the migration's CHECKs list
// the same names.
var Levels = []Level{LevelAskEverything, LevelAnswerRoutine, LevelKeepMoving, LevelCarry}

// LevelNames are the names a person reads for each level.
var LevelNames = map[Level]string{
	LevelCarry:         "Carry it end to end",
	LevelKeepMoving:    "Keep work moving",
	LevelAnswerRoutine: "Answer the routine",
	LevelAskEverything: "Ask me everything",
}

// Rank is l's place in Levels, -1 for a name Levels lacks.
func (l Level) Rank() int { return slices.Index(Levels, l) }

// LevelVia is the written_via of a grant version a level wrote.
const LevelVia = "level"

// MaxLevelWords is the most characters a level change keeps of the words
// the person was shown.
const MaxLevelWords = 500

// StepCapabilities is what step adds to the levels that include it.
func StepCapabilities(step int) []GrantCapability {
	switch step {
	case 1:
		return []GrantCapability{CapObserve, CapAnswerQuestions, CapAnswerPermissions}
	case 2:
		return []GrantCapability{CapActMessage, CapActSteer, CapActLaunch, CapActPRCreate}
	case 3:
		return []GrantCapability{CapActClose}
	case 4:
		return []GrantCapability{CapMergeWhen}
	}
	return nil
}

// Preset is what level l lets the Assistant do alone: the capabilities of
// each step from 1 up to l's rank that is in steps, sorted. Step 4 is above
// every level, so no preset holds merge.when.
func Preset(l Level, steps []int) []GrantCapability {
	caps := []GrantCapability{}
	for step := 1; step <= l.Rank(); step++ {
		if slices.Contains(steps, step) {
			caps = append(caps, StepCapabilities(step)...)
		}
	}
	slices.Sort(caps)
	return caps
}

// LevelCapabilities is l's preset over the steps switched on, without the
// steps the member has not accepted. Step 1 needs no acceptance.
func LevelCapabilities(l Level, stepsOn, accept []int) []GrantCapability {
	steps := slices.DeleteFunc(slices.Clone(stepsOn), func(step int) bool {
		return step != 1 && !slices.Contains(accept, step)
	})
	return Preset(l, steps)
}

// UnderCeiling is the highest level from top down whose capabilities, as
// capsOf gives them, ceiling allows: ask_everything when none does.
func UnderCeiling(top Level, ceiling *Ceiling, capsOf func(Level) []GrantCapability) Level {
	for rank := top.Rank(); rank > 0; rank-- {
		l := Levels[rank]
		if ceiling == nil {
			return l
		}
		if ceiling.Level != "" && rank > ceiling.Level.Rank() {
			continue
		}
		if !slices.ContainsFunc(capsOf(l), func(c GrantCapability) bool { return !slices.Contains(ceiling.Capabilities, c) }) {
			return l
		}
	}
	return LevelAskEverything
}

// GrantHolds is what level l holds of g, a grant a level wrote, with steps
// switched on.
func GrantHolds(g *Grant, l Level, steps []int) []GrantCapability {
	return slices.DeleteFunc(Preset(l, steps), func(c GrantCapability) bool { return !slices.Contains(g.Capabilities, c) })
}

// WithStepsOn returns a handle on the same database whose level writes and
// authority reads use steps as the steps switched on, none when steps is
// empty. A handle without it has step 1 on.
func (d *DB) WithStepsOn(steps []int) *DB {
	c := *d
	c.stepsOn = append([]int{}, slices.Sorted(slices.Values(steps))...)
	return &c
}

// StepsOn is the steps switched on that level writes use, sorted.
func (d *DB) StepsOn() []int {
	if d.stepsOn == nil {
		return []int{1}
	}
	return slices.Clone(d.stepsOn)
}

// SaveLevel is ApplyLevelTx in a transaction of its own; it returns the
// level it saved.
func (d *DB) SaveLevel(ctx context.Context, c LevelChange) (*MemberLevel, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: apply level: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = d.ApplyLevelTx(ctx, tx, c); err != nil {
		return nil, err
	}
	saved, err := memberLevel(ctx, tx, c.Member)
	if err != nil {
		return nil, fmt.Errorf("store: apply level: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: apply level: %w", err)
	}
	return saved, nil
}

// MemberLevel is the level a member saved and the steps they accepted.
type MemberLevel struct {
	Member    domain.MemberID
	Level     Level
	Accept    []int
	Version   int
	UpdatedAt time.Time
}

// LevelChange saves Member's level. StepsOn is the steps switched on when
// the person was shown the choice and Accept the steps they accepted, a
// subset of it. Words is what the person was shown, SourceRef where (such
// as setup:v1:q2, settings or ability:<id>). BaseVersion is the level
// version the writer saw; 0 skips the check unless FirstSave, which
// refuses the change once a level is saved.
type LevelChange struct {
	Member      domain.MemberID
	Level       Level
	StepsOn     []int
	Accept      []int
	Words       string
	SourceRef   string
	Writer      GrantWriter
	BaseVersion int
	FirstSave   bool
}

// LevelConflictError refuses a level change from a stale base. Saved is the
// level saved now, nil when there is none.
type LevelConflictError struct {
	Saved *MemberLevel
}

func (e *LevelConflictError) Error() string {
	version := 0
	if e.Saved != nil {
		version = e.Saved.Version
	}
	return fmt.Sprintf("%v: the level is at version %d", ErrConflict, version)
}

func (e *LevelConflictError) Is(target error) bool { return target == ErrConflict }

// LevelWriter saves a level inside the caller's transaction.
type LevelWriter interface {
	ApplyLevelTx(ctx context.Context, tx *sql.Tx, c LevelChange) (int, error)
}

var _ LevelWriter = (*DB)(nil)

// LevelChangeRow is one saved level change.
type LevelChangeRow struct {
	Version   int
	From, To  Level
	Words     string
	SourceRef string
	Via       string
	Device    string
	At        time.Time
}

// ApplyLevelTx saves c as the member's next level version, records the
// change, and writes the level's grant in every workspace the member
// reaches and over every grant a level wrote where they no longer reach,
// all in tx. A workspace whose grant is revoked keeps it, and a
// grant that already holds the level's capabilities at that level is not
// written again. It returns the new level version.
func (d *DB) ApplyLevelTx(ctx context.Context, tx *sql.Tx, c LevelChange) (int, error) {
	version, err := d.applyLevel(ctx, tx, c)
	if err != nil {
		return 0, fmt.Errorf("store: apply level: %w", err)
	}
	return version, nil
}

func (d *DB) applyLevel(ctx context.Context, tx *sql.Tx, c LevelChange) (int, error) {
	if c.Level.Rank() < 0 {
		return 0, fmt.Errorf("unknown level %q", c.Level)
	}
	if utf8.RuneCountInString(c.Words) > MaxLevelWords {
		return 0, fmt.Errorf("the words shown are longer than %d characters", MaxLevelWords)
	}
	if c.SourceRef == "" {
		return 0, errors.New("a level change needs its source")
	}
	if on := slices.Sorted(slices.Values(c.StepsOn)); !slices.Equal(on, d.StepsOn()) {
		return 0, fmt.Errorf("%w: the steps switched on are %v, not %v", ErrConflict, d.StepsOn(), on)
	}
	cur, err := memberLevel(ctx, tx, c.Member)
	if err != nil {
		return 0, err
	}
	accept := slices.Compact(slices.Sorted(slices.Values(c.Accept)))
	for _, step := range accept {
		if !slices.Contains(c.StepsOn, step) && (cur == nil || !slices.Contains(cur.Accept, step)) {
			return 0, fmt.Errorf("step %d is not switched on", step)
		}
	}
	version, from := 1, Level("")
	if cur != nil {
		version, from = cur.Version+1, cur.Level
	}
	if c.BaseVersion != 0 && c.BaseVersion != version-1 || c.FirstSave && cur != nil {
		return 0, &LevelConflictError{Saved: cur}
	}
	now, err := encodeTime(time.Now())
	if err != nil {
		return 0, err
	}
	steps, err := json.Marshal(accept)
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_levels (member_id, level, accepted_steps, version, updated_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (member_id) DO UPDATE SET level = excluded.level,
		accepted_steps = excluded.accepted_steps, version = excluded.version, updated_at = excluded.updated_at`,
		c.Member, c.Level, string(steps), version, now); err != nil {
		return 0, mapConstraint(err, ErrNotFound)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_level_changes (member_id, version, from_level, to_level, words,
		source_ref, via, device, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Member, version, from, c.Level, c.Words, c.SourceRef, c.Writer.Via, c.Writer.Device, now); err != nil {
		return 0, err
	}
	workspaces, err := levelWorkspaces(ctx, tx, c.Member)
	if err != nil {
		return 0, err
	}
	held, err := memberGrantWorkspaces(ctx, tx, c.Member)
	if err != nil {
		return 0, err
	}
	caps := LevelCapabilities(c.Level, d.StepsOn(), accept)
	for _, ws := range workspaces {
		if err = writeLevelGrant(ctx, tx, c.Member, ws, c.Level, version, caps, c.Writer, false); err != nil {
			return 0, fmt.Errorf("workspace %s: %w", ws, err)
		}
	}
	for _, ws := range held {
		if slices.Contains(workspaces, ws) {
			continue
		}
		if err = writeLevelGrant(ctx, tx, c.Member, ws, c.Level, version, caps, c.Writer, true); err != nil {
			return 0, fmt.Errorf("workspace %s: %w", ws, err)
		}
	}
	return version, nil
}

// writeLevelGrant writes level's grant in ws unless the grant there is
// revoked, already holds caps at level, or was set by a person: its
// version stores no level. With onlyLevel, as in a workspace the member no
// longer reaches, it writes none where there is no grant.
func writeLevelGrant(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID, level Level, version int,
	caps []GrantCapability, w GrantWriter, onlyLevel bool) error {
	cur, err := getGrant(ctx, tx, member, ws)
	switch {
	case errors.Is(err, ErrNotFound) && onlyLevel:
		return nil
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return err
	case cur.Revoked, cur.Level == "", cur.Level == level && slices.Equal(cur.Capabilities, caps):
		return nil
	}
	w.Via = LevelVia
	_, err = writeGrantTx(ctx, tx, member, ws, nil, caps, nil, false, grantLevel{level: level, version: version}, w)
	return err
}

// levelWorkspaces lists the workspaces member reaches: every one for a
// super admin, else those they own or were granted.
func levelWorkspaces(ctx context.Context, tx *sql.Tx, member domain.MemberID) ([]domain.WorkspaceID, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM workspaces
		WHERE owner_member_id = ?1
		OR id IN (SELECT workspace_id FROM workspace_grants WHERE member_id = ?1)
		OR EXISTS (SELECT 1 FROM members WHERE id = ?1 AND role = 'super_admin')
		ORDER BY id`, member)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.WorkspaceID
	for rows.Next() {
		var ws domain.WorkspaceID
		if err = rows.Scan(&ws); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

// memberGrantWorkspaces lists the workspaces where member holds a grant.
func memberGrantWorkspaces(ctx context.Context, tx *sql.Tx, member domain.MemberID) ([]domain.WorkspaceID, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT workspace_id FROM delegate_grants WHERE member_id = ? ORDER BY workspace_id`, member)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.WorkspaceID
	for rows.Next() {
		var ws domain.WorkspaceID
		if err = rows.Scan(&ws); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

// AnswerStepTx saves the member's current level again with accept as the
// steps they accepted.
func (d *DB) AnswerStepTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, accept []int, words, sourceRef string,
	w GrantWriter) (int, error) {
	cur, err := memberLevel(ctx, tx, member)
	if err != nil {
		return 0, fmt.Errorf("store: answer step: %w", err)
	}
	if cur == nil {
		return 0, fmt.Errorf("store: answer step: %w: no level saved", ErrNotFound)
	}
	return d.ApplyLevelTx(ctx, tx, LevelChange{Member: member, Level: cur.Level, StepsOn: d.StepsOn(), Accept: accept,
		Words: words, SourceRef: sourceRef, Writer: w, BaseVersion: cur.Version})
}

// EnsureLevelGrantTx writes the member's level grant in ws when a step is
// on, they have a level, reach ws and have no grant there, and reports
// whether it wrote one.
func (d *DB) EnsureLevelGrantTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	wrote, err := d.ensureLevelGrant(ctx, tx, member, ws)
	if err != nil {
		return false, fmt.Errorf("store: ensure level grant: %w", err)
	}
	return wrote, nil
}

func (d *DB) ensureLevelGrant(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	if len(d.StepsOn()) == 0 {
		return false, nil
	}
	level, err := memberLevel(ctx, tx, member)
	if err != nil || level == nil {
		return false, err
	}
	if _, err = getGrant(ctx, tx, member, ws); err == nil || !errors.Is(err, ErrNotFound) {
		return false, err
	}
	workspaces, err := levelWorkspaces(ctx, tx, member)
	if err != nil || !slices.Contains(workspaces, ws) {
		return false, err
	}
	caps := LevelCapabilities(level.Level, d.StepsOn(), level.Accept)
	if _, err = writeGrantTx(ctx, tx, member, ws, nil, caps, nil, false, grantLevel{level: level.Level, version: level.Version},
		GrantWriter{By: member, Via: LevelVia}); err != nil {
		return false, err
	}
	return true, nil
}

func (d *DB) EnsureLevelGrant(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: ensure level grant: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	wrote, err := d.EnsureLevelGrantTx(ctx, tx, member, ws)
	if err != nil || !wrote {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("store: ensure level grant: %w", err)
	}
	return true, nil
}

// MemberLevel returns the level member saved, nil when they saved none.
func (d *DB) MemberLevel(ctx context.Context, member domain.MemberID) (*MemberLevel, error) {
	l, err := memberLevel(ctx, d.db, member)
	if err != nil {
		return nil, fmt.Errorf("store: member level: %w", err)
	}
	return l, nil
}

func memberLevel(ctx context.Context, q queryRower, member domain.MemberID) (*MemberLevel, error) {
	l := &MemberLevel{Member: member}
	var steps string
	var updated int64
	err := q.QueryRowContext(ctx, `SELECT level, accepted_steps, version, updated_at FROM assistant_levels WHERE member_id = ?`,
		member).Scan(&l.Level, &steps, &l.Version, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(steps), &l.Accept); err != nil {
		return nil, fmt.Errorf("accepted steps: %w", err)
	}
	l.UpdatedAt = decodeTime(updated)
	return l, nil
}

// LevelHistory lists member's level changes, newest first, up to limit,
// before the cursor a previous page returned; the returned cursor is empty
// on the last page.
func (d *DB) LevelHistory(ctx context.Context, member domain.MemberID, before string, limit int) ([]LevelChangeRow, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	below := int64(1) << 62
	if before != "" {
		v, err := strconv.ParseInt(before, 10, 64)
		if err != nil || v < 1 {
			return nil, "", fmt.Errorf("store: level history: invalid cursor %q", before)
		}
		below = v
	}
	rows, err := d.db.QueryContext(ctx, `SELECT version, from_level, to_level, words, source_ref, via, device, at
		FROM assistant_level_changes WHERE member_id = ? AND version < ? ORDER BY version DESC LIMIT ?`, member, below, limit+1)
	if err != nil {
		return nil, "", fmt.Errorf("store: level history: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []LevelChangeRow
	for rows.Next() {
		var r LevelChangeRow
		var at int64
		if err = rows.Scan(&r.Version, &r.From, &r.To, &r.Words, &r.SourceRef, &r.Via, &r.Device, &at); err != nil {
			return nil, "", fmt.Errorf("store: level history: %w", err)
		}
		r.At = decodeTime(at)
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, "", fmt.Errorf("store: level history: %w", err)
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = strconv.Itoa(out[limit-1].Version)
	}
	return out, next, nil
}
