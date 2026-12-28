package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// MarkAssistantFirstPrompt records that a prompt of member's was sent to
// their Assistant at at, unless one was recorded before. Nothing clears
// it: a new conversation or deleted history keeps the member enrolled.
func (d *DB) MarkAssistantFirstPrompt(ctx context.Context, member domain.MemberID, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: mark first assistant prompt of %s: %w", member, err)
	}
	_, err = d.db.ExecContext(ctx, `INSERT INTO assistant_sessions (member_id, agent, harness_session_id, first_prompt_at, updated_at)
		VALUES (?, '', '', ?, unixepoch())
		ON CONFLICT (member_id) DO UPDATE SET first_prompt_at = COALESCE(first_prompt_at, excluded.first_prompt_at)`, member, when)
	if err != nil {
		return fmt.Errorf("store: mark first assistant prompt of %s: %w", member, mapConstraint(err, ErrNotFound))
	}
	return nil
}

// usesAssistant matches the members in table m who sent their Assistant
// a prompt and have not turned it off.
const usesAssistant = `EXISTS (SELECT 1 FROM assistant_sessions s WHERE s.member_id = m.id AND s.first_prompt_at IS NOT NULL)
	AND NOT EXISTS (SELECT 1 FROM assistant_settings o WHERE o.member_id = m.id AND o.assistant_off)`

// UsesAssistant reports whether member sent their Assistant a prompt and
// has not turned it off.
func (d *DB) UsesAssistant(ctx context.Context, member domain.MemberID) (bool, error) {
	var uses bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM members m WHERE m.id = ? AND `+usesAssistant+`)`, member).Scan(&uses); err != nil {
		return false, fmt.Errorf("store: does %s use the assistant: %w", member, err)
	}
	return uses, nil
}

// AssistantWakeMembers lists the members UsesAssistant holds for.
func (d *DB) AssistantWakeMembers(ctx context.Context) ([]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT m.id FROM members m WHERE `+usesAssistant+` ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("store: assistant wake members: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.MemberID
	for rows.Next() {
		var m domain.MemberID
		if err = rows.Scan(&m); err != nil {
			return nil, fmt.Errorf("store: assistant wake members: %w", err)
		}
		out = append(out, m)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: assistant wake members: %w", err)
	}
	return out, nil
}
