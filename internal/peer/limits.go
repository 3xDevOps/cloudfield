package peer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const ReuseWindow = 10 * time.Minute

// ErrFYIOpen charges the attempt like a policy refusal while keeping one open update.
var ErrFYIOpen = fmt.Errorf("peer: one open FYI: %w", ErrUnavailable)

func ReadOnly(kind string) bool {
	switch kind {
	case "working_on", "owner_of", "status", "may_i", "decision", "preference", "why", "prefers", "doing":
		return true
	}
	return false
}

// Check runs after key deduplication in the write transaction that admits the
// request. A returned ID names a candidate whose reads still need authorization.
func Check(ctx context.Context, tx *sql.Tx, b Binding, r Request, effectiveKind string, now time.Time) (string, error) {
	var turn, daily, pair, human int
	var openFYI bool
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM peer_request WHERE from_member = :sender AND origin = :turn),
		COUNT(*),
		COUNT(*) FILTER (WHERE to_member = :recipient),
		COUNT(*) FILTER (WHERE to_member = :recipient AND effective_kind = 'ask_person'),
		COUNT(*) FILTER (WHERE effective_kind = 'fyi' AND revoked = 0 AND expires_at > :now) > 0
		FROM peer_request WHERE from_member = :sender AND created_at > :since`,
		sql.Named("sender", b.Member), sql.Named("turn", b.Turn), sql.Named("recipient", r.To),
		sql.Named("now", now.UnixNano()), sql.Named("since", now.Add(-24*time.Hour).UnixNano()),
	).Scan(&turn, &daily, &pair, &human, &openFYI)
	if err != nil {
		return "", fmt.Errorf("peer: count requests: %w", err)
	}
	if turn >= 3 || daily >= 30 || pair >= 10 ||
		effectiveKind == "ask_person" && human >= 5 {
		return "", ErrUnavailable
	}

	// A replay consumes quota but the original starts the cooldown.
	var pending, cooling bool
	err = tx.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE effective_kind <> 'fyi' AND revoked = 0 AND expires_at > ?) > 0,
		COUNT(*) FILTER (WHERE created_at > ?) > 0
		FROM peer_request WHERE reuse_of IS NULL AND topic_tag = ? AND
		((from_member = ? AND to_member = ?) OR
		 (from_member = ? AND to_member = ? AND recipient_visible = 1 AND revoked = 0))`,
		now.UnixNano(), now.Add(-30*time.Minute).UnixNano(), r.Topic, b.Member, r.To, r.To, b.Member,
	).Scan(&pending, &cooling)
	if err != nil {
		return "", fmt.Errorf("peer: check topic: %w", err)
	}
	if pending {
		return "", ErrUnavailable
	}
	if !cooling {
		if effectiveKind == "fyi" && openFYI {
			return "", ErrFYIOpen
		}
		return "", nil
	}
	if effectiveKind != r.Kind || !ReadOnly(effectiveKind) {
		return "", ErrUnavailable
	}

	hash := r.Hash()
	var id string
	err = tx.QueryRowContext(ctx, `SELECT p.id FROM peer_request p JOIN peer_answer a ON a.request_id = p.id
		WHERE p.from_member = ? AND p.payload_hash = ? AND p.to_member = ? AND p.workspace_id = ?
		  AND p.kind = ? AND p.effective_kind = p.kind AND a.answer_kind = p.kind
		  AND p.state = 'answered' AND p.reuse_of IS NULL AND p.revoked = 0 AND p.delivery_stopped = 0 AND p.recipient_visible = 1
		  AND a.observed_at > ? AND a.observed_at <= ?
		ORDER BY p.created_at DESC LIMIT 1`,
		b.Member, hash[:], r.To, r.Workspace, r.Kind, now.Add(-ReuseWindow).UnixNano(), now.UnixNano(),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", fmt.Errorf("peer: find original answer: %w", err)
	}
	return id, nil
}
