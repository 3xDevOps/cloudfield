package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ErrWakeBatchOpen refuses to read the state of a wake batch events may
// still join.
var ErrWakeBatchOpen = errors.New("store: the wake batch is still open")

// WakeState is what a wake of a closed batch starts from: the batch, its
// woken events of sessions the member owns now, oldest first, the
// questions and sessions they name, and the member's authority in each
// workspace they touch. A question or session deleted since is absent from
// its map.
type WakeState struct {
	Batch     *WakeBatch
	Events    []*MemberEvent
	Questions map[string]*Question
	Runs      map[domain.RunID]*domain.Run
	Authority map[domain.WorkspaceID]*Authority
}

// WakeState reads member's closed wake batch id and what its events name
// in one read transaction: ErrNotFound for a batch that is not member's,
// ErrWakeBatchOpen for one still open.
func (d *DB) WakeState(ctx context.Context, member domain.MemberID, id string) (*WakeState, error) {
	s, err := d.wakeState(ctx, member, id)
	if err != nil {
		return nil, fmt.Errorf("store: wake state of batch %s for %s: %w", id, member, err)
	}
	return s, nil
}

// reaches is whether event e's member may see workspace ws, as
// permissions.Actor.Reaches decides it.
func reaches(ws string) string {
	return `(EXISTS (SELECT 1 FROM members m WHERE m.id = e.member_id AND (m.role = '` + string(domain.RoleSuperAdmin) + `'
			OR m.role = '` + string(domain.RoleAdmin) + `' AND EXISTS (SELECT 1 FROM workspaces w WHERE w.id = ` + ws + ` AND w.owner_member_id = m.id)))
		OR EXISTS (SELECT 1 FROM workspace_grants g WHERE g.workspace_id = ` + ws + ` AND g.member_id = e.member_id))`
}

// wokenOwned is whether event e is of no session, or of a session its
// member owns now, adopted, in workspaces they all reach.
var wokenOwned = `(e.run_id = '' OR EXISTS (SELECT 1 FROM runs r WHERE r.id = e.run_id AND r.member_id = e.member_id AND NOT r.adoption_needed
	AND ` + reaches("r.workspace_id") + `
	AND NOT EXISTS (SELECT 1 FROM run_repos rr WHERE rr.run_id = r.id AND NOT ` + reaches("rr.workspace_id") + `)))`

// questionClosed is whether event e is of a question no longer open.
const questionClosed = `(substr(e.need_key, 1, 9) = 'question:'
	AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.id = substr(e.need_key, 10) AND q.state = 'open'))`

// settleStaleWoken moves batch's woken events that no longer need the
// member out of it: a closed question's to handled, one of a session the
// member no longer owns or reaches to dropped.
func settleStaleWoken(ctx context.Context, tx *sql.Tx, batch string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = ?, batch_id = NULL
		WHERE batch_id = ? AND state = ? AND `+questionClosed, MemberEventHandled, when, batch, MemberEventWoken); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = ?, batch_id = NULL
		WHERE batch_id = ? AND state = ? AND NOT `+wokenOwned, MemberEventDropped, when, batch, MemberEventWoken)
	return err
}

func (d *DB) wakeState(ctx context.Context, member domain.MemberID, id string) (*WakeState, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	b, err := scanWakeBatch(tx.QueryRowContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE id = ? AND member_id = ?`, id, member))
	if err != nil {
		return nil, mapNoRows(err)
	}
	if b.State != WakeBatchClosed {
		return nil, ErrWakeBatchOpen
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events e WHERE member_id = ? AND batch_id = ? AND state = ?
			AND `+wokenOwned+` AND NOT `+questionClosed+`
		ORDER BY created_at, id`,
		member, id, MemberEventWoken)
	if err != nil {
		return nil, err
	}
	s := &WakeState{Batch: b, Questions: map[string]*Question{}, Runs: map[domain.RunID]*domain.Run{},
		Authority: map[domain.WorkspaceID]*Authority{}}
	if s.Events, err = collect(rows, scanMemberEvent); err != nil {
		return nil, err
	}
	var workspaces []domain.WorkspaceID
	for _, e := range s.Events {
		b.NeedKeys = append(b.NeedKeys, e.NeedKey)
		workspaces = append(workspaces, e.Payload.WorkspaceID)
		if qid, ok := strings.CutPrefix(e.NeedKey, domain.QuestionNeed("")); ok && s.Questions[qid] == nil {
			q, qerr := scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, qid))
			switch {
			case qerr == nil:
				s.Questions[qid] = q
				workspaces = append(workspaces, q.WorkspaceID)
			case !errors.Is(qerr, sql.ErrNoRows):
				return nil, fmt.Errorf("question %s: %w", qid, qerr)
			}
		}
		if e.RunID != "" && s.Runs[e.RunID] == nil {
			r, rerr := scanRun(tx.QueryRowContext(ctx, runSnapshotQuery(d.runTable(), `runs.id = ?`), e.RunID))
			switch {
			case rerr == nil:
				s.Runs[e.RunID] = r
				workspaces = append(workspaces, r.WorkspaceID)
			case !errors.Is(rerr, sql.ErrNoRows):
				return nil, fmt.Errorf("session %s: %w", e.RunID, rerr)
			}
		}
	}
	slices.Sort(workspaces)
	for _, ws := range slices.Compact(workspaces) {
		if ws == "" {
			continue
		}
		a, aerr := readAuthority(ctx, tx, member, ws)
		switch {
		case aerr == nil:
			s.Authority[ws] = a
		case !errors.Is(aerr, ErrNotFound):
			return nil, fmt.Errorf("authority in %s: %w", ws, aerr)
		}
	}
	return s, tx.Commit()
}
