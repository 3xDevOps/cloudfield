package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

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
	rows, err := tx.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events e WHERE member_id = ?1 AND batch_id = ?2 AND state = ?3
			AND (run_id = '' OR EXISTS (SELECT 1 FROM runs r WHERE r.id = e.run_id AND r.member_id = ?1 AND NOT r.adoption_needed))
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
