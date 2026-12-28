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

// ErrWakeBatchOpen refuses to read the state of a wake batch events may
// still join.
var ErrWakeBatchOpen = errors.New("store: the wake batch is still open")

// ErrWakeNothingLeft reports that a started wake had no event left to
// prepare: it ended skipped, refunded, with nothing sent.
var ErrWakeNothingLeft = errors.New("store: the wake has nothing left to prepare")

// WakeState is what a wake of a closed batch starts from: the batch, its
// woken events of sessions the member owns now, oldest first, the
// questions and sessions they name, and the member's authority in the
// workspace of each. A question or session deleted since is absent from
// its map.
type WakeState struct {
	Batch     *WakeBatch
	Events    []*MemberEvent
	Questions map[string]*Question
	Runs      map[domain.RunID]*domain.Run
	Authority map[domain.WorkspaceID]*Authority
}

// WakeState reads member's closed wake batch id and what its events name
// in one transaction: ErrNotFound for a batch that is not member's,
// ErrWakeBatchOpen for one still open. A wake of the batch started and not
// sent first settles the events that no longer need the member; left with
// none, it ends skipped and refunded, and WakeState returns
// ErrWakeNothingLeft.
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
var wokenOwned = `(e.run_id = '' OR EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = e.run_id AND r.member_id = e.member_id AND NOT r.adoption_needed
	AND ` + reaches("r.workspace_id") + `
	AND NOT EXISTS (SELECT 1 FROM run_repos rr WHERE rr.run_id = r.id AND NOT ` + reaches("rr.workspace_id") + `)))`

// eventBound is whether event e names only its own session: a card names
// none; a question is of e's session, owned by e's member, in the
// session's workspace; any other need is keyed by e's session.
const eventBound = `(CASE WHEN e.kind = 'card' THEN e.run_id = '' AND substr(e.need_key, 1, 5) = 'card:'
	WHEN substr(e.need_key, 1, 9) = 'question:' THEN EXISTS (SELECT 1 FROM questions q JOIN visible_runs qr ON qr.id = q.run_id
		WHERE q.id = substr(e.need_key, 10) AND q.run_id = e.run_id AND q.owner_member_id = e.member_id AND q.workspace_id = qr.workspace_id)
	ELSE e.run_id <> '' AND (substr(e.need_key, 1, length(e.run_id) + 7) IN ('input:' || e.run_id || ':', 'stall:' || e.run_id || ':')
		OR substr(e.need_key, 1, length(e.run_id) + 8) = 'report:' || e.run_id || ':') END)`

// wokenValid is whether woken event e may still wake its member: it names
// only its own session, which they own and reach now.
var wokenValid = `(` + wokenOwned + ` AND ` + eventBound + `)`

// questionClosed is whether event e is of a question no longer open.
const questionClosed = `(substr(e.need_key, 1, 9) = 'question:'
	AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.id = substr(e.need_key, 10) AND q.state = 'open'))`

// reportSuperseded is whether event e is of a session's report that the
// session moved past: it entered its current status at a higher status
// sequence number than the one in e's need key.
const reportSuperseded = `(substr(e.need_key, 1, length(e.run_id) + 8) = 'report:' || e.run_id || ':'
	AND EXISTS (SELECT 1 FROM visible_runs sr WHERE sr.id = e.run_id
		AND sr.status_changed_seq > CAST(substr(e.need_key, length(e.run_id) + 9) AS INTEGER)))`

// settleStaleWoken moves batch's woken events that no longer need the
// member out of it: a closed question's or a superseded report's to
// handled, one of a session the member no longer owns or reaches, or that
// names another's, to dropped.
func settleStaleWoken(ctx context.Context, tx *sql.Tx, batch string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = ?, batch_id = NULL
		WHERE batch_id = ? AND state = ? AND (`+questionClosed+` OR `+reportSuperseded+`)`, MemberEventHandled, when, batch, MemberEventWoken); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = ?, batch_id = NULL
		WHERE batch_id = ? AND state = ? AND NOT `+wokenValid, MemberEventDropped, when, batch, MemberEventWoken)
	return err
}

func (d *DB) wakeState(ctx context.Context, member domain.MemberID, id string) (*WakeState, error) {
	var s *WakeState
	ended := false
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		s, ended, err = readWakeState(ctx, tx, d.runTable(), d.StepsOn(), member, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if ended {
		return nil, ErrWakeNothingLeft
	}
	return s, nil
}

// readWakeState is WakeState in tx, and reports true when it ended the
// started wake instead.
func readWakeState(ctx context.Context, tx *sql.Tx, runs string, stepsOn []int, member domain.MemberID, id string) (*WakeState, bool, error) {
	b, err := scanWakeBatch(tx.QueryRowContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE id = ? AND member_id = ?`, id, member))
	if err != nil {
		return nil, false, mapNoRows(err)
	}
	if b.State != WakeBatchClosed {
		return nil, false, ErrWakeBatchOpen
	}
	var starting bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_wakes WHERE batch_id = ? AND state = ? AND sent_at IS NULL)`,
		id, WakeStarting).Scan(&starting); err != nil {
		return nil, false, err
	}
	if starting {
		now := time.Now().UTC()
		if err = settleStaleWoken(ctx, tx, id, now); err != nil {
			return nil, false, err
		}
		var left int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE batch_id = ? AND state = ?`, id, MemberEventWoken).Scan(&left); err != nil {
			return nil, false, err
		}
		if left == 0 {
			_, err = endWake(ctx, tx, id, now, WakeEnd{State: WakeSkipped, Reason: "nothing left to prepare", Unhandled: MemberEventInbox,
				Refund: true, From: WakeStarting})
			return nil, true, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events e WHERE member_id = ? AND batch_id = ? AND state = ?
			AND `+wokenValid+` AND NOT `+questionClosed+` AND NOT `+reportSuperseded+`
		ORDER BY created_at, id`,
		member, id, MemberEventWoken)
	if err != nil {
		return nil, false, err
	}
	s := &WakeState{Batch: b, Questions: map[string]*Question{}, Runs: map[domain.RunID]*domain.Run{},
		Authority: map[domain.WorkspaceID]*Authority{}}
	if s.Events, err = collect(rows, scanMemberEvent); err != nil {
		return nil, false, err
	}
	var workspaces []domain.WorkspaceID
	for _, e := range s.Events {
		b.NeedKeys = append(b.NeedKeys, e.NeedKey)
		if qid, ok := strings.CutPrefix(e.NeedKey, domain.QuestionNeed("")); ok && s.Questions[qid] == nil {
			q, qerr := scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, qid))
			switch {
			case qerr == nil:
				s.Questions[qid] = q
				workspaces = append(workspaces, q.WorkspaceID)
			case !errors.Is(qerr, sql.ErrNoRows):
				return nil, false, fmt.Errorf("question %s: %w", qid, qerr)
			}
		}
		if e.RunID != "" && s.Runs[e.RunID] == nil {
			r, rerr := scanRun(tx.QueryRowContext(ctx, runSnapshotQuery(runs, `runs.id = ?`), e.RunID))
			switch {
			case rerr == nil:
				s.Runs[e.RunID] = r
				workspaces = append(workspaces, r.WorkspaceID)
			case !errors.Is(rerr, sql.ErrNoRows):
				return nil, false, fmt.Errorf("session %s: %w", e.RunID, rerr)
			}
		}
	}
	slices.Sort(workspaces)
	for _, ws := range slices.Compact(workspaces) {
		if ws == "" {
			continue
		}
		a, aerr := readAuthority(ctx, tx, member, ws, stepsOn)
		switch {
		case aerr == nil:
			s.Authority[ws] = a
		case !errors.Is(aerr, ErrNotFound):
			return nil, false, fmt.Errorf("authority in %s: %w", ws, aerr)
		}
	}
	return s, false, nil
}
