package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
)

// assistantCardRetention is how long a decided card is kept after its last
// change.
const assistantCardRetention = 30 * 24 * time.Hour

// AssistantCard is an approval card of a member's assistant: the exact call
// it approves and what became of it.
type AssistantCard struct {
	ID       string
	MemberID domain.MemberID
	// Generation is the conversation the card belongs to.
	Generation int64
	Method     string
	Params     string
	// Card and Origin are the card as the member saw it and the origin of
	// the turn that raised it, encoded by the assistant.
	Card   string
	Origin string
	State  string
	// ActionID names the card's action records in the conversation.
	ActionID string
	Result   string
	Error    string
	// ShownAt is when the row the card shows was last updated, to the
	// nanosecond, for a call that must act on that version only.
	ShownAt time.Time
	// DecidedAt is when the card left pending, zero before.
	DecidedAt time.Time
	CreatedAt time.Time
	ExpiresAt time.Time
	UpdatedAt time.Time
	// AskedAgainAt is when the member asked again for an ended daily card,
	// zero before; EnqueueAssistantPrompt sets it with the prompt.
	AskedAgainAt time.Time
}

// ErrAskAgainEarlier refuses asking again for a card of an earlier
// conversation than the member's, or from a prompt read before a new one.
var ErrAskAgainEarlier = errors.New("it is from an earlier conversation; ask the Assistant in your own words")

// AskedAgainError refuses a prompt asking again for a card that was
// already asked again, at At.
type AskedAgainError struct {
	Card string
	At   time.Time
}

func (e *AskedAgainError) Error() string {
	return fmt.Sprintf("card %s was already asked again at %s", e.Card, e.At.UTC().Format(time.RFC3339))
}

// AssistantCardMove is a card's next state and what it records.
type AssistantCardMove struct {
	State string
	// ActionID, Result and Error replace the card's when set; Decided
	// records now as when the card was decided.
	ActionID string
	Result   string
	Error    string
	Decided  bool
}

// AssistantCardStore keeps the assistants' approval cards. Removing a member
// removes theirs.
type AssistantCardStore interface {
	AddAssistantCard(ctx context.Context, card *AssistantCard) error
	// AssistantCard returns ErrNotFound when member has no card id.
	AssistantCard(ctx context.Context, member domain.MemberID, id string) (*AssistantCard, error)
	// AssistantCards lists member's cards in states, oldest first; an empty
	// member lists every member's.
	AssistantCards(ctx context.Context, member domain.MemberID, states ...string) ([]AssistantCard, error)
	// MoveAssistantCard applies move if the card is in one of the states
	// from, and reports whether it did. Two moves from the same state race;
	// one wins.
	MoveAssistantCard(ctx context.Context, member domain.MemberID, id string, from []string, move AssistantCardMove) (bool, error)
	// AskedAgainCards maps the newest 200 of member's cards in generation
	// that were asked again to when.
	AskedAgainCards(ctx context.Context, member domain.MemberID, generation int64) (map[string]time.Time, error)
}

func (d *DB) AddAssistantCard(ctx context.Context, c *AssistantCard) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: add assistant card: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	now := time.Now()
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO assistant_cards (id, member_id, generation, method, params, card, origin, state, action_id, result, error, shown_at, created_at, expires_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.MemberID, c.Generation, c.Method, c.Params, c.Card, c.Origin, c.State, c.ActionID, c.Result, c.Error,
		nanos(c.ShownAt), c.CreatedAt.UnixMilli(), c.ExpiresAt.UnixMilli(), now.UnixMilli()); err != nil {
		return fmt.Errorf("store: add assistant card: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM assistant_cards WHERE member_id = ? AND state NOT IN ('pending', 'approved', 'running') AND updated_at < ?`,
		c.MemberID, now.Add(-assistantCardRetention).UnixMilli()); err != nil {
		return fmt.Errorf("store: prune assistant cards: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: add assistant card: %w", err)
	}
	c.UpdatedAt = time.UnixMilli(now.UnixMilli()).UTC()
	return nil
}

const assistantCardColumns = `id, member_id, generation, method, params, card, origin, state, action_id, result, error, shown_at, decided_at, created_at, expires_at, updated_at, asked_again_at`

func scanAssistantCard(row interface{ Scan(...any) error }) (AssistantCard, error) {
	var c AssistantCard
	var shown, decided, created, expires, updated, asked int64
	err := row.Scan(&c.ID, &c.MemberID, &c.Generation, &c.Method, &c.Params, &c.Card, &c.Origin, &c.State, &c.ActionID, &c.Result, &c.Error,
		&shown, &decided, &created, &expires, &updated, &asked)
	if asked != 0 {
		c.AskedAgainAt = time.UnixMilli(asked).UTC()
	}
	if shown != 0 {
		c.ShownAt = time.Unix(0, shown).UTC()
	}
	if decided != 0 {
		c.DecidedAt = time.UnixMilli(decided).UTC()
	}
	c.CreatedAt, c.ExpiresAt, c.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(expires).UTC(), time.UnixMilli(updated).UTC()
	return c, err
}

func (d *DB) AssistantCard(ctx context.Context, member domain.MemberID, id string) (*AssistantCard, error) {
	c, err := scanAssistantCard(d.db.QueryRowContext(ctx,
		`SELECT `+assistantCardColumns+` FROM assistant_cards WHERE member_id = ? AND id = ?`, member, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get assistant card: %w", err)
	}
	return &c, nil
}

func (d *DB) AssistantCards(ctx context.Context, member domain.MemberID, states ...string) ([]AssistantCard, error) {
	query := `SELECT ` + assistantCardColumns + ` FROM assistant_cards WHERE (? = '' OR member_id = ?)`
	args := []any{member, member}
	if len(states) > 0 {
		query += ` AND state IN (?` + strings.Repeat(", ?", len(states)-1) + `)`
		for _, s := range states {
			args = append(args, s)
		}
	}
	rows, err := d.db.QueryContext(ctx, query+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list assistant cards: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var out []AssistantCard
	for rows.Next() {
		c, scanErr := scanAssistantCard(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("store: list assistant cards: %w", scanErr)
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list assistant cards: %w", err)
	}
	return out, nil
}

func (d *DB) MoveAssistantCard(ctx context.Context, member domain.MemberID, id string, from []string, move AssistantCardMove) (bool, error) {
	if len(from) == 0 {
		return false, errors.New("store: move assistant card: no state to move from")
	}
	now := time.Now().UnixMilli()
	args := []any{move.State, move.ActionID, move.Result, move.Error, move.Decided, now, now, member, id}
	for _, s := range from {
		args = append(args, s)
	}
	var moved bool
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE assistant_cards SET state = ?, action_id = COALESCE(NULLIF(?, ''), action_id),
			   result = COALESCE(NULLIF(?, ''), result), error = COALESCE(NULLIF(?, ''), error),
			   decided_at = CASE WHEN ? THEN ? ELSE decided_at END, updated_at = ?
			 WHERE member_id = ? AND id = ? AND state IN (?`+strings.Repeat(", ?", len(from)-1)+`)`, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return err
		}
		moved = true
		if as := cardCloses[move.State]; as != "" {
			return revealPick(ctx, tx, member, shadow.CallItem(id), shadow.Close{As: as, Answer: as, At: time.UnixMilli(now).UTC()})
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: move assistant card: %w", err)
	}
	return moved, nil
}

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func (d *DB) AskedAgainCards(ctx context.Context, member domain.MemberID, generation int64) (map[string]time.Time, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id, asked_again_at FROM assistant_cards
		WHERE member_id = ? AND generation = ? AND asked_again_at <> 0 ORDER BY asked_again_at DESC LIMIT 200`, member, generation)
	if err != nil {
		return nil, fmt.Errorf("store: list cards asked again: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	asked := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at int64
		if err = rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("store: list cards asked again: %w", err)
		}
		asked[id] = time.UnixMilli(at).UTC()
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list cards asked again: %w", err)
	}
	return asked, nil
}

// markAskedAgain marks member's card id asked again at now in tx, for a
// prompt of generation, unless it was already, which AskedAgainError
// refuses, or the card or generation is not the member's conversation,
// which ErrAskAgainEarlier refuses.
func markAskedAgain(ctx context.Context, tx *sql.Tx, member domain.MemberID, id string, generation, now int64) error {
	var card, conversation, at int64
	err := tx.QueryRowContext(ctx, `SELECT generation, asked_again_at, COALESCE((SELECT generation FROM assistant_sessions WHERE member_id = ?), 0)
		FROM assistant_cards WHERE member_id = ? AND id = ?`, member, member, id).Scan(&card, &at, &conversation)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("store: mark assistant card %s asked again: %w", id, err)
	case card != generation || conversation != generation:
		return fmt.Errorf("card %s is not asked again: %w", id, ErrAskAgainEarlier)
	case at != 0:
		return &AskedAgainError{Card: id, At: time.UnixMilli(at).UTC()}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_cards SET asked_again_at = ?, updated_at = ? WHERE member_id = ? AND id = ?`,
		now, now, member, id); err != nil {
		return fmt.Errorf("store: mark assistant card %s asked again: %w", id, err)
	}
	return nil
}
