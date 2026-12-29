package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// UnackedRunMessageIDsStore is an optional, read-only mailbox observation seam.
// Observation never creates delivery tokens or acknowledges a batch.
type UnackedRunMessageIDsStore interface {
	ListUnackedRunMessageIDs(context.Context, domain.RunID, int) ([]string, error)
}

var _ UnackedRunMessageIDsStore = (*DB)(nil)

func (d *DB) ListUnackedRunMessageIDs(ctx context.Context, to domain.RunID, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, errors.New("store: observe session messages: limit must be positive")
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id FROM run_messages WHERE to_run=? AND `+unreadMessage+` ORDER BY created_at, rowid LIMIT ?`, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// QuietRunMessageIDsStore is an optional, read-only mailbox observation
// seam, as UnackedRunMessageIDsStore is.
type QuietRunMessageIDsStore interface {
	ListQuietRunMessageIDs(ctx context.Context, ids []string, successStands bool) (map[string]struct{}, error)
}

// ReopeningRunMessageIDsStore is an optional, read-only mailbox observation
// seam, as UnackedRunMessageIDsStore is.
type ReopeningRunMessageIDsStore interface {
	ListReopeningRunMessageIDs(ctx context.Context, ids []string) (map[string]struct{}, error)
}

var _ ReopeningRunMessageIDsStore = (*DB)(nil)

var _ QuietRunMessageIDsStore = (*DB)(nil)

// ListQuietRunMessageIDs returns those of ids that start no turn in a
// recipient whose reported success stands or not, as successStands says.
// Mail stored quiet (RunMessage.Quiet) is, but for a subsession's while no
// success stands. While one does, so is all mail that does not reopen it
// (reopeningMail), but for the wake of one of the recipient's own waits.
func (d *DB) ListQuietRunMessageIDs(ctx context.Context, ids []string, successStands bool) (map[string]struct{}, error) {
	quiet, err := d.messagesWhere(ctx, ids, `(m.quiet = 1 AND m.from_run = m.to_run OR ? AND (m.quiet = 1 OR NOT `+reopeningMail+`
		AND NOT (m.from_run = m.to_run AND m.idempotency_key GLOB 'wait:*')))`, successStands)
	if err != nil {
		return nil, fmt.Errorf("store: quiet messages: %w", err)
	}
	return quiet, nil
}

// ListReopeningRunMessageIDs returns those of ids that put a recipient whose
// reported success stands back to work (reopeningMail).
func (d *DB) ListReopeningRunMessageIDs(ctx context.Context, ids []string) (map[string]struct{}, error) {
	reopening, err := d.messagesWhere(ctx, ids, reopeningMail)
	if err != nil {
		return nil, fmt.Errorf("store: messages that reopen a session: %w", err)
	}
	return reopening, nil
}

// messagesWhere returns those of ids whose run_messages row m meets where,
// with its arguments.
func (d *DB) messagesWhere(ctx context.Context, ids []string, where string, args ...any) (map[string]struct{}, error) {
	found := map[string]struct{}{}
	if len(ids) == 0 {
		return found, nil
	}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT m.id FROM run_messages m WHERE `+where+` AND m.id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		found[id] = struct{}{}
	}
	return found, rows.Err()
}

// reopeningMail is the condition on a run_messages row m that puts a
// recipient whose success stands back to work: a question another session
// asks, any message of the session it is attached to now, or a person's
// answer to a question, unless an inbox read returned it before the success
// was reported. No session can choose a key that starts with question:,
// which the mail a question writes has; a default nobody answered is no
// person's answer. GLOB matches case, as the check on a session's key does.
// A person's decision that asks for work is mail from the run itself under
// domain.DecisionMailPrefix.
const reopeningMail = `((m.kind = 'question' OR m.idempotency_key GLOB 'question:*' AND m.idempotency_key NOT GLOB 'question:*:defaulted'
		OR m.from_run = m.to_run AND m.idempotency_key GLOB '` + domain.DecisionMailPrefix + `*'
		OR EXISTS (SELECT 1 FROM run_children rc WHERE rc.run_id = m.to_run AND rc.parent_run_id = m.from_run AND rc.detached = 0))
	AND NOT COALESCE(m.delivered_at < (SELECT MAX(r.created_at) FROM coord_reports r
		WHERE r.run_id = m.to_run AND r.outcome = 'success' AND r.state = 'finalized' AND r.superseded_at IS NULL), 0))`

// UnreadSendersStore is an optional, read-only mailbox observation seam, as
// UnackedRunMessageIDsStore is.
type UnreadSendersStore interface {
	ListUnreadSenders(ctx context.Context, to domain.RunID) ([]domain.RunID, error)
}

var _ UnreadSendersStore = (*DB)(nil)

// ListUnreadSenders returns each session that wrote mail no inbox read of to
// has returned.
// The server's own notices have no such sender.
func (d *DB) ListUnreadSenders(ctx context.Context, to domain.RunID) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT from_run FROM run_messages
		WHERE to_run = ?1 AND from_run <> ?1 AND source_run IS NULL AND quiet = 0 AND delivered_at IS NULL AND `+unreadMessage, to)
	if err != nil {
		return nil, fmt.Errorf("store: unread senders: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	var senders []domain.RunID
	for rows.Next() {
		var from domain.RunID
		if err := rows.Scan(&from); err != nil {
			return nil, fmt.Errorf("store: unread senders: %w", err)
		}
		senders = append(senders, from)
	}
	return senders, rows.Err()
}

// OwedMail is mail a parked run was to be woken by and has not been shown.
// Attached marks a recipient that is an attached subsession, whose mail
// waits while a member controls it. Protected marks a recipient mail never
// wakes, and NoticeHeld one whose member holds an undecided wake notice
// (collab.HoldWake).
type OwedMail struct {
	From      domain.RunID
	Key       string
	Body      string
	CreatedAt time.Time
	Attached  bool
	// FromChild marks mail from an attached subsession of the recipient.
	FromChild  bool
	Protected  bool
	NoticeHeld bool
	// NoticeTypedAt is when a wake notice a member held was last typed
	// into the recipient's terminal, or claimed to be, zero when none was.
	NoticeTypedAt time.Time
	// Unread counts the mail OldestOwedMail would return, this one with it.
	Unread int
}

// OldestOwedMail returns the oldest mail to run that arrived after since and
// that no inbox read has returned, nil when there is none. It skips mail a
// member dismissed the wake notice for, and quiet mail, which owes no wake,
// except a subsession's: the runs asked about have no success that stands.
func (d *DB) OldestOwedMail(ctx context.Context, run domain.RunID, since time.Time) (*OwedMail, error) {
	var after int64
	if !since.IsZero() {
		var err error
		if after, err = encodeTime(since); err != nil {
			return nil, fmt.Errorf("store: owed mail: %w", err)
		}
	}
	var m OwedMail
	var created, typed int64
	err := d.db.QueryRowContext(ctx,
		`SELECT m.from_run, m.idempotency_key, m.body, m.created_at, r.protected,
			EXISTS (SELECT 1 FROM run_children rc WHERE rc.run_id = m.to_run AND rc.detached = 0),
			EXISTS (SELECT 1 FROM run_children rc WHERE rc.run_id = m.from_run AND rc.parent_run_id = m.to_run AND rc.detached = 0),
			EXISTS (SELECT 1 FROM room_messages n WHERE n.run_id = m.to_run AND n.via = ?2 AND n.state = ?3),
			COALESCE((SELECT MAX(n.updated_at) FROM room_messages n WHERE n.run_id = m.to_run AND n.via = ?2 AND n.state IN (?6, ?7)), 0),
			(SELECT COUNT(*) FROM run_messages c WHERE c.to_run = ?1 AND `+owedMail("c")+`)
		 FROM run_messages m JOIN visible_runs r ON r.id = m.to_run
		 WHERE m.to_run = ?1 AND `+owedMail("m")+`
		 ORDER BY m.created_at, m.rowid LIMIT 1`, run, domain.ViaAgentMail, RoomMessageQueued, RoomMessageDenied, after, RoomMessageSent, RoomMessageUncertain).
		Scan(&m.From, &m.Key, &m.Body, &created, &m.Protected, &m.Attached, &m.FromChild, &m.NoticeHeld, &typed, &m.Unread)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: owed mail: %w", err)
	}
	m.CreatedAt = decodeTime(created)
	if typed != 0 {
		m.NoticeTypedAt = decodeTime(typed)
	}
	return &m, nil
}

// owedMail is OldestOwedMail's condition on the run_messages row named
// alias, with its arguments.
func owedMail(alias string) string {
	return fmt.Sprintf(`%[1]s.created_at > ?5 AND %[1]s.delivered_at IS NULL AND %[1]s.acked_at IS NULL AND %[1]s.retired_at IS NULL AND (%[1]s.quiet = 0 OR %[1]s.from_run <> %[1]s.to_run)
		   AND NOT EXISTS (SELECT 1 FROM room_messages n WHERE n.run_id = %[1]s.to_run AND n.via = ?2 AND n.state = ?4 AND n.created_at >= %[1]s.created_at)`, alias)
}

// WaitNotice is an unacknowledged wake of one of a run's own waits: its
// spec and state, without the outcome, which can carry a member's name,
// its "Read at" line and when it was written.
type WaitNotice struct {
	Wait, Read string
	CreatedAt  time.Time
}

// UnackedWaitNoticesStore is an optional, read-only mailbox observation
// seam, as UnackedRunMessageIDsStore is.
type UnackedWaitNoticesStore interface {
	ListUnackedWaitNotices(context.Context, domain.RunID, int) ([]WaitNotice, error)
}

var _ UnackedWaitNoticesStore = (*DB)(nil)

func (d *DB) ListUnackedWaitNotices(ctx context.Context, to domain.RunID, limit int) ([]WaitNotice, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT body, created_at FROM run_messages
		WHERE to_run = ?1 AND from_run = ?1 AND idempotency_key LIKE 'wait:%' AND body LIKE ?3 AND `+unreadMessage+`
		ORDER BY created_at DESC, rowid DESC LIMIT ?2`, to, limit, domain.WaitNoticeLead+"%")
	if err != nil {
		return nil, fmt.Errorf("store: unacknowledged wait notices of %s: %w", to, err)
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	var out []WaitNotice
	for rows.Next() {
		var body string
		var created int64
		if err := rows.Scan(&body, &created); err != nil {
			return nil, fmt.Errorf("store: unacknowledged wait notices of %s: %w", to, err)
		}
		first, rest, _ := strings.Cut(body, "\n")
		wait, ok := strings.CutPrefix(first, domain.WaitNoticeLead)
		if !ok {
			continue
		}
		n := WaitNotice{CreatedAt: decodeTime(created)}
		n.Wait, _, _ = strings.Cut(strings.TrimSuffix(wait, "."), ": ")
		if read, _, _ := strings.Cut(rest, "\n"); strings.HasPrefix(read, domain.WaitNoticeRead) {
			n.Read = read
		}
		out = append(out, n)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// OldestQueuedPrompt is when the oldest of the newest prompts still marked
// queued behind run's turn was queued, zero when none is. A prompt the
// agent has taken keeps its mark until its turn's first update, so the
// caller asks for as many as the agent's queue holds.
func (d *DB) OldestQueuedPrompt(ctx context.Context, run domain.RunID, newest int) (time.Time, error) {
	var queued sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		`SELECT MIN(at) FROM (SELECT updated_at AS at FROM room_messages WHERE run_id = ? AND state = ? AND agent_delivery = ?
		  ORDER BY updated_at DESC LIMIT ?)`,
		run, RoomMessageSent, AgentQueued, newest).Scan(&queued)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: queued prompts: %w", err)
	}
	if !queued.Valid {
		return time.Time{}, nil
	}
	return decodeTime(queued.Int64), nil
}
