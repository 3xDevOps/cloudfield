package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// MaxAssistantPromptKeys bounds the accepted prompt keys kept per member.
const MaxAssistantPromptKeys = 128

// AssistantSession is the agent and harness session a member's assistant
// resumes.
type AssistantSession struct {
	MemberID         domain.MemberID
	Agent            string
	HarnessSessionID string
	// ExecIdentity is the JSON identity of the adapter exec that may still
	// run; empty once it is known to be stopped.
	ExecIdentity string
	// DefaultModel is the model the agent reported when it created the
	// harness session, before the assistant set any; empty when unknown.
	DefaultModel string
	// Generation counts the member's conversations; a reset starts the next.
	Generation int64
	// Temporary keeps the conversation from reading or saving preferences
	// until a reset.
	Temporary bool
	// LastSeq is the floor no new item log of the member starts below.
	LastSeq int64
	// OutsideRead is set once the conversation called a read behind
	// assistant-access, until a reset.
	OutsideRead bool
	UpdatedAt   time.Time
}

// AssistantSettings is a member's assistant settings and the state of the
// suggestion to turn auto-approval on.
type AssistantSettings struct {
	// AutoApprove lets the assistant's confirmed tools run without a card.
	AutoApprove bool
	// Approvals counts cards approved by hand since the last decline,
	// timeout or answer to the suggestion.
	Approvals int
	// Snoozes counts the suggestions answered "later".
	Snoozes      int
	SnoozedUntil time.Time
	// NoSuggest stops the suggestion for good.
	NoSuggest bool
	// ShareView sends the assistant the member's dashboard view context.
	ShareView bool
	// PreferencesEnabled lets the assistant read and save the member's
	// preferences.
	PreferencesEnabled bool
	// RuleStreak counts the cards of rule key RuleStreakKey approved by
	// hand in a row.
	RuleStreakKey string
	RuleStreak    int
	// ApprovalChosen means the member chose whether the assistant asks
	// before acting.
	ApprovalChosen bool
	// Model is the model the assistant uses when its agent is ModelAgent;
	// empty leaves the agent's default.
	Model      string
	ModelAgent string
	// Off means the member turned the assistant off: nothing of it starts
	// for them.
	Off bool
	// HeldSince is when turning the assistant off wrote the hold that
	// still stands; nil when nothing is held.
	HeldSince *time.Time
	// MemoryHistory keeps versions of entries and rules from before
	// memory; only SetMemoryHistory sets it, for good.
	MemoryHistory bool
}

// AssistantStore persists each member's assistant session. Removing a member
// removes theirs.
type AssistantStore interface {
	AssistantCardStore
	AssistantQueueStore
	// RaiseAssistantSeqFloor raises the member's floor to seq, never lowers
	// it.
	RaiseAssistantSeqFloor(ctx context.Context, member domain.MemberID, seq int64) error
	AssistantBriefStore
	AssistantHoldStore
	// GetAssistantSession returns ErrNotFound when the member has none.
	GetAssistantSession(ctx context.Context, member domain.MemberID) (*AssistantSession, error)
	// PutAssistantSession stores everything but the generation.
	PutAssistantSession(ctx context.Context, session *AssistantSession) error
	// ClearAssistantExec forgets the recorded adapter identity if the row is
	// still in generation and still records identity.
	ClearAssistantExec(ctx context.Context, member domain.MemberID, generation int64, identity string) error
	// ResetAssistantSession starts the member's next conversation: it clears
	// the agent, harness session, temporary flag, outside read mark and
	// prompt keys, and returns the new generation.
	ResetAssistantSession(ctx context.Context, member domain.MemberID) (int64, error)
	// PrivateRead reports whether the member's current conversation read a
	// private or private-touched memory entry.
	PrivateRead(ctx context.Context, member domain.MemberID) (bool, error)
	// MemoryRead reports whether the member's current conversation's
	// memory tools returned an entry.
	MemoryRead(ctx context.Context, member domain.MemberID) (bool, error)
	// HasAssistantPromptKey reports whether key was accepted in generation.
	HasAssistantPromptKey(ctx context.Context, member domain.MemberID, generation int64, key string) (bool, error)
	// AddAssistantPromptKey records key, keeping the newest MaxAssistantPromptKeys.
	AddAssistantPromptKey(ctx context.Context, member domain.MemberID, generation int64, key string) error
	// SetAssistantTemporary sets whether the member's current conversation
	// is temporary.
	SetAssistantTemporary(ctx context.Context, member domain.MemberID, temporary bool) error
	// MarkAssistantOutsideRead records that the member's current
	// conversation called a read behind assistant-access.
	MarkAssistantOutsideRead(ctx context.Context, member domain.MemberID) error
	// AssistantSettings returns the member's settings; when never set, the
	// zero value but for ShareView and PreferencesEnabled, which are on.
	AssistantSettings(ctx context.Context, member domain.MemberID) (AssistantSettings, error)
	PutAssistantSettings(ctx context.Context, member domain.MemberID, settings AssistantSettings) error
	// AssistantOffMembers lists the members who turned the assistant off.
	AssistantOffMembers(ctx context.Context) ([]domain.MemberID, error)
	AssistantRules(ctx context.Context, member domain.MemberID) ([]AssistantRule, error)
	AddAssistantRule(ctx context.Context, member domain.MemberID, key AssistantRuleKey, wording, summary string) (AssistantRule, error)
	DeleteAssistantRule(ctx context.Context, member domain.MemberID, id string) error
	UseAssistantRule(ctx context.Context, member domain.MemberID, id string) error
}

func (d *DB) GetAssistantSession(ctx context.Context, member domain.MemberID) (*AssistantSession, error) {
	var session AssistantSession
	var updatedAt int64
	err := d.db.QueryRowContext(ctx,
		`SELECT member_id, agent, harness_session_id, exec_identity, default_model, generation, temporary, last_seq, outside_read, updated_at
		 FROM assistant_sessions WHERE member_id = ?`, member).
		Scan(&session.MemberID, &session.Agent, &session.HarnessSessionID, &session.ExecIdentity, &session.DefaultModel, &session.Generation, &session.Temporary,
			&session.LastSeq, &session.OutsideRead, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get assistant session: %w", err)
	}
	session.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return &session, nil
}

func (d *DB) PutAssistantSession(ctx context.Context, session *AssistantSession) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, exec_identity, default_model, updated_at)
		 VALUES (?, ?, ?, ?, ?, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET
		   agent = excluded.agent,
		   harness_session_id = excluded.harness_session_id,
		   exec_identity = excluded.exec_identity,
		   default_model = excluded.default_model,
		   updated_at = excluded.updated_at`,
		session.MemberID, session.Agent, session.HarnessSessionID, session.ExecIdentity, session.DefaultModel)
	if err != nil {
		return fmt.Errorf("store: put assistant session: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) ClearAssistantExec(ctx context.Context, member domain.MemberID, generation int64, identity string) error {
	_, err := d.db.ExecContext(ctx,
		`UPDATE assistant_sessions SET exec_identity = '', updated_at = unixepoch()
		 WHERE member_id = ? AND generation = ? AND exec_identity = ?`, member, generation, identity)
	if err != nil {
		return fmt.Errorf("store: clear assistant exec: %w", err)
	}
	return nil
}

func (d *DB) ResetAssistantSession(ctx context.Context, member domain.MemberID) (int64, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: reset assistant session: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var generation int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, generation, updated_at)
		 VALUES (?, '', '', 1, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET
		   agent = '', harness_session_id = '', default_model = '', generation = generation + 1, temporary = 0, outside_read = 0, updated_at = excluded.updated_at
		 RETURNING generation`, member).Scan(&generation)
	if err != nil {
		return 0, fmt.Errorf("store: reset assistant session: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM assistant_prompt_keys WHERE member_id = ?`, member); err != nil {
		return 0, fmt.Errorf("store: reset assistant session: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: reset assistant session: %w", err)
	}
	return generation, nil
}

func (d *DB) SetAssistantTemporary(ctx context.Context, member domain.MemberID, temporary bool) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, temporary, updated_at)
		 VALUES (?, '', '', ?, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET temporary = excluded.temporary, updated_at = excluded.updated_at`,
		member, temporary)
	if err != nil {
		return fmt.Errorf("store: set assistant temporary: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) MarkAssistantOutsideRead(ctx context.Context, member domain.MemberID) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, outside_read, updated_at)
		 VALUES (?, '', '', 1, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET outside_read = 1, updated_at = excluded.updated_at`,
		member)
	if err != nil {
		return fmt.Errorf("store: mark assistant outside read: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) HasAssistantPromptKey(ctx context.Context, member domain.MemberID, generation int64, key string) (bool, error) {
	var found int
	err := d.db.QueryRowContext(ctx,
		`SELECT 1 FROM assistant_prompt_keys WHERE member_id = ? AND generation = ? AND key = ?`,
		member, generation, key).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: check assistant prompt key: %w", err)
	}
	return true, nil
}

func (d *DB) AddAssistantPromptKey(ctx context.Context, member domain.MemberID, generation int64, key string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: add assistant prompt key: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err = tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO assistant_prompt_keys (member_id, generation, key) VALUES (?, ?, ?)`,
		member, generation, key); err != nil {
		return fmt.Errorf("store: add assistant prompt key: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM assistant_prompt_keys WHERE member_id = ? AND rowid NOT IN
		   (SELECT rowid FROM assistant_prompt_keys WHERE member_id = ? ORDER BY rowid DESC LIMIT ?)`,
		member, member, MaxAssistantPromptKeys); err != nil {
		return fmt.Errorf("store: add assistant prompt key: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: add assistant prompt key: %w", err)
	}
	return nil
}

func (d *DB) AssistantSettings(ctx context.Context, member domain.MemberID) (AssistantSettings, error) {
	var settings AssistantSettings
	var until int64
	var held sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		`SELECT auto_approve, manual_approvals, suggest_snoozes, suggest_after, suggest_off, share_view, preferences_enabled, rule_streak_key, rule_streak,
		   approval_chosen, model, model_agent, assistant_off, held_since, memory_history
		 FROM assistant_settings WHERE member_id = ?`, member).
		Scan(&settings.AutoApprove, &settings.Approvals, &settings.Snoozes, &until, &settings.NoSuggest, &settings.ShareView, &settings.PreferencesEnabled,
			&settings.RuleStreakKey, &settings.RuleStreak, &settings.ApprovalChosen, &settings.Model, &settings.ModelAgent, &settings.Off, &held, &settings.MemoryHistory)
	if errors.Is(err, sql.ErrNoRows) {
		return AssistantSettings{ShareView: true, PreferencesEnabled: true}, nil
	}
	if err != nil {
		return AssistantSettings{}, fmt.Errorf("store: get assistant settings: %w", err)
	}
	if until > 0 {
		settings.SnoozedUntil = time.Unix(until, 0).UTC()
	}
	if held.Valid {
		since := time.Unix(held.Int64, 0).UTC()
		settings.HeldSince = &since
	}
	return settings, nil
}

func (d *DB) AssistantOffMembers(ctx context.Context) ([]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT member_id FROM assistant_settings WHERE assistant_off ORDER BY member_id`)
	if err != nil {
		return nil, fmt.Errorf("store: list the members with the assistant off: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var out []domain.MemberID
	for rows.Next() {
		var id domain.MemberID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: list the members with the assistant off: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list the members with the assistant off: %w", err)
	}
	return out, nil
}

// PutAssistantSettings stores settings; storing the switch off when it was
// on writes a hold in the same statement, and storing it on when it was off
// lifts a hold that keeps nothing in the same transaction. HeldSince is not
// written.
func (d *DB) PutAssistantSettings(ctx context.Context, member domain.MemberID, settings AssistantSettings) error {
	var until int64
	if !settings.SnoozedUntil.IsZero() {
		until = settings.SnoozedUntil.Unix()
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin put assistant settings: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var wasOff bool
	err = tx.QueryRowContext(ctx, `SELECT assistant_off FROM assistant_settings WHERE member_id = ?`, member).Scan(&wasOff)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: put assistant settings: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO assistant_settings (member_id, auto_approve, manual_approvals, suggest_snoozes, suggest_after, suggest_off, share_view, preferences_enabled,
		   rule_streak_key, rule_streak, approval_chosen, model, model_agent, assistant_off, held_since, hold_generation, updated_at)
		 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14,
		   CASE WHEN ?14 THEN unixepoch() END, CASE WHEN ?14 THEN 1 ELSE 0 END, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET auto_approve = excluded.auto_approve,
		   held_since = CASE WHEN excluded.assistant_off AND NOT assistant_settings.assistant_off THEN unixepoch() ELSE assistant_settings.held_since END,
		   hold_generation = assistant_settings.hold_generation + (excluded.assistant_off AND NOT assistant_settings.assistant_off),
		   manual_approvals = excluded.manual_approvals, suggest_snoozes = excluded.suggest_snoozes,
		   suggest_after = excluded.suggest_after, suggest_off = excluded.suggest_off,
		   share_view = excluded.share_view, preferences_enabled = excluded.preferences_enabled,
		   rule_streak_key = excluded.rule_streak_key, rule_streak = excluded.rule_streak,
		   approval_chosen = excluded.approval_chosen, model = excluded.model, model_agent = excluded.model_agent,
		   assistant_off = excluded.assistant_off, updated_at = excluded.updated_at`,
		member, settings.AutoApprove, settings.Approvals, settings.Snoozes, until, settings.NoSuggest, settings.ShareView, settings.PreferencesEnabled,
		settings.RuleStreakKey, settings.RuleStreak, settings.ApprovalChosen, settings.Model, settings.ModelAgent, settings.Off)
	if err != nil {
		return fmt.Errorf("store: put assistant settings: %w", mapConstraint(err, ErrNotFound))
	}
	if wasOff && !settings.Off {
		if err = liftEmptyAssistantHold(ctx, tx, member); err != nil {
			return fmt.Errorf("store: put assistant settings: lift the hold: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: put assistant settings: %w", err)
	}
	return nil
}

func (d *DB) RaiseAssistantSeqFloor(ctx context.Context, member domain.MemberID, seq int64) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, last_seq, updated_at)
		 VALUES (?, '', '', ?, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET last_seq = max(last_seq, excluded.last_seq), updated_at = excluded.updated_at`, member, seq)
	if err != nil {
		return fmt.Errorf("store: raise the assistant seq floor: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}
