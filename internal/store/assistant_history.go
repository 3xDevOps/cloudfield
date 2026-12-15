package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AssistantConversation is one of a member's Assistant conversations. It
// holds no text: a kept conversation's items are in its history file.
type AssistantConversation struct {
	MemberID   domain.MemberID
	Generation int64
	Agent      string
	FirstSeq   int64
	// LastSeq is zero while the conversation is open.
	LastSeq   int64
	StartedAt time.Time
	EndedAt   time.Time
	// EndReason is new, agent_switch or deleted once it ended.
	EndReason string
	// State is open, closed (kept) or removed.
	State string
	// RemovedBy is retention, person or temporary once removed.
	RemovedBy string
	RemovedAt time.Time
	Temporary bool
	Bytes     int64
}

// AssistantConversationEnd ends a member's current conversation and opens
// the next.
type AssistantConversationEnd struct {
	// Generation is the conversation that ends; it must be the current one.
	Generation int64
	// Agent, FirstSeq and StartedAt are used when the conversation has no
	// row yet.
	Agent     string
	FirstSeq  int64
	StartedAt time.Time
	LastSeq   int64
	Bytes     int64
	Reason    string
	// Removed is set when the conversation is not kept: temporary or
	// person.
	Removed   string
	Temporary bool
	// At is when it ended and the next began.
	At time.Time
	// NextAgent and NextFirstSeq open the next conversation.
	NextAgent    string
	NextFirstSeq int64
}

// AssistantHistoryStore keeps the record of each member's Assistant
// conversations and the seq floor of their item logs.
type AssistantHistoryStore interface {
	// RaiseAssistantSeqFloor raises the member's floor to seq, never lowers
	// it.
	RaiseAssistantSeqFloor(ctx context.Context, member domain.MemberID, seq int64) error
	// EndAssistantConversation records end, deletes a temporary
	// conversation's cards that are not running, starts the next
	// generation as ResetAssistantSession does and opens its row, all in
	// one transaction. ErrConflict when end.Generation is not current.
	EndAssistantConversation(ctx context.Context, member domain.MemberID, end AssistantConversationEnd) (int64, error)
	// OpenAssistantConversation records the member's open conversation
	// generation unless it has a row.
	OpenAssistantConversation(ctx context.Context, member domain.MemberID, generation int64, agent string, firstSeq int64, startedAt time.Time) error
	// AssistantConversations lists the member's conversations below
	// generation before (all when before <= 0), newest first, at most limit
	// (all when limit <= 0), and whether more are left.
	AssistantConversations(ctx context.Context, member domain.MemberID, before int64, limit int) ([]AssistantConversation, bool, error)
	// RemoveAssistantConversations marks the member's closed conversations
	// of generations removed by by.
	RemoveAssistantConversations(ctx context.Context, member domain.MemberID, generations []int64, by string) error
	// DeleteAssistantHistory deletes the member's queued prompts and decided
	// cards and marks every closed conversation removed by the person.
	DeleteAssistantHistory(ctx context.Context, member domain.MemberID) error
}

const assistantConversationColumns = `member_id, generation, agent, first_seq, last_seq, started_at, ended_at, end_reason, state, removed_by, removed_at,
	temporary, bytes`

func scanAssistantConversation(row interface{ Scan(...any) error }) (AssistantConversation, error) {
	var c AssistantConversation
	var started, ended, removed int64
	if err := row.Scan(&c.MemberID, &c.Generation, &c.Agent, &c.FirstSeq, &c.LastSeq, &started, &ended, &c.EndReason, &c.State, &c.RemovedBy, &removed,
		&c.Temporary, &c.Bytes); err != nil {
		return AssistantConversation{}, err
	}
	c.StartedAt = time.Unix(started, 0).UTC()
	if ended > 0 {
		c.EndedAt = time.Unix(ended, 0).UTC()
	}
	if removed > 0 {
		c.RemovedAt = time.Unix(removed, 0).UTC()
	}
	return c, nil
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

// ErrAssistantTemporaryChanged refuses to end a conversation whose
// Temporary setting changed after the caller read it.
var ErrAssistantTemporaryChanged = errors.New("the conversation's Temporary setting changed while it ended")

func (d *DB) EndAssistantConversation(ctx context.Context, member domain.MemberID, end AssistantConversationEnd) (int64, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: end the assistant conversation: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var current int64
	var temporary bool
	err = tx.QueryRowContext(ctx, `SELECT generation, temporary FROM assistant_sessions WHERE member_id = ?`, member).Scan(&current, &temporary)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: end the assistant conversation: %w", err)
	}
	if current != end.Generation {
		return 0, fmt.Errorf("store: end assistant conversation %d: the current one is %d: %w", end.Generation, current, ErrConflict)
	}
	if temporary != end.Temporary {
		return 0, fmt.Errorf("store: end assistant conversation %d: %w", end.Generation, ErrAssistantTemporaryChanged)
	}
	now := end.At.Unix()
	if end.At.IsZero() {
		now = time.Now().Unix()
	}
	state, removedAt := "closed", int64(0)
	if end.Removed != "" {
		state, removedAt = "removed", now
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO assistant_conversations (member_id, generation, agent, first_seq, last_seq, started_at, ended_at, end_reason, state, removed_by,
		   removed_at, temporary, bytes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(member_id, generation) DO UPDATE SET agent = CASE WHEN excluded.agent <> '' THEN excluded.agent ELSE agent END,
		   last_seq = excluded.last_seq, ended_at = excluded.ended_at,
		   end_reason = excluded.end_reason, state = excluded.state, removed_by = excluded.removed_by, removed_at = excluded.removed_at,
		   temporary = excluded.temporary, bytes = excluded.bytes`,
		member, end.Generation, end.Agent, end.FirstSeq, end.LastSeq, end.StartedAt.Unix(), now, end.Reason, state, end.Removed, removedAt,
		end.Temporary, end.Bytes); err != nil {
		return 0, fmt.Errorf("store: close assistant conversation %d: %w", end.Generation, mapConstraint(err, ErrNotFound))
	}
	if end.Removed == "temporary" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM assistant_cards WHERE member_id = ? AND generation = ? AND state <> 'running'`,
			member, end.Generation); err != nil {
			return 0, fmt.Errorf("store: delete the temporary conversation's cards: %w", err)
		}
	}
	next, err := resetAssistantSession(ctx, tx, member)
	if err != nil {
		return 0, fmt.Errorf("store: end the assistant conversation: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO assistant_conversations (member_id, generation, agent, first_seq, started_at) VALUES (?, ?, ?, ?, ?)`,
		member, next, end.NextAgent, end.NextFirstSeq, now); err != nil {
		return 0, fmt.Errorf("store: open assistant conversation %d: %w", next, err)
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: end the assistant conversation: %w", err)
	}
	return next, nil
}

func (d *DB) OpenAssistantConversation(ctx context.Context, member domain.MemberID, generation int64, agent string, firstSeq int64, startedAt time.Time) error {
	if _, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_conversations (member_id, generation, agent, first_seq, started_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(member_id, generation) DO NOTHING`, member, generation, agent, firstSeq, startedAt.Unix()); err != nil {
		return fmt.Errorf("store: open assistant conversation %d: %w", generation, mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) AssistantConversations(ctx context.Context, member domain.MemberID, before int64, limit int) ([]AssistantConversation, bool, error) {
	query := `SELECT ` + assistantConversationColumns + ` FROM assistant_conversations WHERE member_id = ?`
	args := []any{member}
	if before > 0 {
		query += ` AND generation < ?`
		args = append(args, before)
	}
	query += ` ORDER BY generation DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit+1)
	}
	out, err := d.assistantConversations(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	if limit > 0 && len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

func (d *DB) assistantConversations(ctx context.Context, query string, args ...any) ([]AssistantConversation, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list assistant conversations: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var out []AssistantConversation
	for rows.Next() {
		c, scanErr := scanAssistantConversation(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("store: list assistant conversations: %w", scanErr)
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list assistant conversations: %w", err)
	}
	return out, nil
}

func (d *DB) RemoveAssistantConversations(ctx context.Context, member domain.MemberID, generations []int64, by string) error {
	if len(generations) == 0 {
		return nil
	}
	args := []any{by, time.Now().Unix(), member}
	for _, g := range generations {
		args = append(args, g)
	}
	if _, err := d.db.ExecContext(ctx,
		`UPDATE assistant_conversations SET state = 'removed', removed_by = ?, removed_at = ?
		 WHERE member_id = ? AND state = 'closed' AND generation IN (?`+strings.Repeat(", ?", len(generations)-1)+`)`, args...); err != nil {
		return fmt.Errorf("store: remove assistant conversations: %w", err)
	}
	return nil
}

func (d *DB) DeleteAssistantHistory(ctx context.Context, member domain.MemberID) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: delete assistant history: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, stmt := range []string{
		`DELETE FROM assistant_queue WHERE member_id = ?`,
		`DELETE FROM assistant_cards WHERE member_id = ? AND state NOT IN ('pending', 'approved', 'running')`,
		`UPDATE assistant_conversations SET state = 'removed', removed_by = 'person', removed_at = unixepoch() WHERE member_id = ? AND state = 'closed'`,
	} {
		if _, err = tx.ExecContext(ctx, stmt, member); err != nil {
			return fmt.Errorf("store: delete assistant history: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: delete assistant history: %w", err)
	}
	return nil
}
