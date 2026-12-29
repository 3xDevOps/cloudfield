package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	SideQuestionPending  = "pending"
	SideQuestionAnswered = "answered"
	SideQuestionFailed   = "failed"
)

// ErrSideQuestionBusy refuses a side question while another of the same
// session waits for its answer.
var ErrSideQuestionBusy = errors.New("store: a side question of the session is still pending")

// ErrSideQuestionKeyInUse refuses a side question under an idempotency key
// a different asker holds on the same session.
var ErrSideQuestionKeyInUse = errors.New("store: the idempotency key is in use on the session")

// SideQuestion is a question a person asked a session's agent beside its
// conversation, and its answer, or the error it failed with.
type SideQuestion struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	AskerMemberID domain.MemberID
	// Conversation is the agent's conversation the question was asked
	// about: a session can start a new one.
	Conversation   string
	Question       string
	Selection      string
	Answer         string
	State          string
	Error          string
	IdempotencyKey string
	CreatedAt      time.Time
	AnsweredAt     *time.Time
}

type SideQuestionStore interface {
	CreateSideQuestion(ctx context.Context, q *SideQuestion) (bool, error)
	FinishSideQuestion(ctx context.Context, id, answer, failure string) (*SideQuestion, error)
	SideQuestions(ctx context.Context, run domain.RunID, state string, limit int) ([]*SideQuestion, error)
	FailPendingSideQuestions(ctx context.Context, reason string) ([]*SideQuestion, error)
}

var _ SideQuestionStore = (*DB)(nil)

const sideQuestionCols = `id, run_id, workspace_id, asker_member_id, conversation, question, selection, answer, state, error, idempotency_key, created_at, answered_at`

func scanSideQuestion(row interface{ Scan(...any) error }) (*SideQuestion, error) {
	var (
		q          SideQuestion
		created    int64
		answeredAt *int64
	)
	if err := row.Scan(&q.ID, &q.RunID, &q.WorkspaceID, &q.AskerMemberID, &q.Conversation, &q.Question, &q.Selection, &q.Answer, &q.State, &q.Error,
		&q.IdempotencyKey, &created, &answeredAt); err != nil {
		return nil, err
	}
	q.CreatedAt, q.AnsweredAt = decodeTime(created), decodeTimePtr(answeredAt)
	return &q, nil
}

// CreateSideQuestion stores q pending and reports whether it is new: a
// retry by q's asker under q's idempotency key fills q with the question
// stored under it. It fails ErrSideQuestionKeyInUse when a different asker
// holds the key on the run, and ErrSideQuestionBusy while another question
// of the run is pending.
func (d *DB) CreateSideQuestion(ctx context.Context, q *SideQuestion) (bool, error) {
	id, ts, err := prepareCreate("sq", q.CreatedAt)
	if err != nil {
		return false, err
	}
	created := false
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		prior, txErr := scanSideQuestion(tx.QueryRowContext(ctx,
			`SELECT `+sideQuestionCols+` FROM side_questions WHERE run_id = ? AND idempotency_key = ? AND asker_member_id = ?`,
			q.RunID, q.IdempotencyKey, q.AskerMemberID))
		if txErr == nil {
			*q = *prior
			return nil
		}
		if !errors.Is(txErr, sql.ErrNoRows) {
			return txErr
		}
		var held bool
		if txErr = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM side_questions WHERE run_id = ? AND idempotency_key = ?)`,
			q.RunID, q.IdempotencyKey).Scan(&held); txErr != nil {
			return txErr
		}
		if held {
			return ErrSideQuestionKeyInUse
		}
		if txErr = tx.QueryRowContext(ctx, `SELECT workspace_id FROM visible_runs WHERE id = ?`, q.RunID).Scan(&q.WorkspaceID); txErr != nil {
			return mapNoRows(txErr)
		}
		_, txErr = tx.ExecContext(ctx, `INSERT INTO side_questions (`+sideQuestionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, '', ?, ?, NULL)`,
			id, q.RunID, q.WorkspaceID, q.AskerMemberID, q.Conversation, q.Question, q.Selection, SideQuestionPending, q.IdempotencyKey, ts.UnixNano())
		switch txErr = mapConstraint(txErr, ErrNotFound); {
		case errors.Is(txErr, ErrConflict):
			return ErrSideQuestionBusy
		case txErr != nil:
			return txErr
		}
		q.ID, q.CreatedAt, q.State = id, ts, SideQuestionPending
		created = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: create side question for %s: %w", q.RunID, err)
	}
	return created, nil
}

// FinishSideQuestion records the answer to pending question id, or, with
// failure set, why it has none.
func (d *DB) FinishSideQuestion(ctx context.Context, id, answer, failure string) (*SideQuestion, error) {
	state := SideQuestionAnswered
	if failure != "" {
		state, answer = SideQuestionFailed, ""
	}
	q, err := scanSideQuestion(d.db.QueryRowContext(ctx, `UPDATE side_questions SET answer = ?, error = ?, state = ?, answered_at = ?
		WHERE id = ? AND state = ? RETURNING `+sideQuestionCols, answer, failure, state, time.Now().UnixNano(), id, SideQuestionPending))
	if err != nil {
		return nil, fmt.Errorf("store: finish side question %s: %w", id, mapNoRows(err))
	}
	return q, nil
}

// SideQuestions lists run's newest limit side questions in state, every
// state for "", oldest first.
func (d *DB) SideQuestions(ctx context.Context, run domain.RunID, state string, limit int) ([]*SideQuestion, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT * FROM (SELECT `+sideQuestionCols+` FROM side_questions
		WHERE run_id = ?1 AND ?2 IN ('', state) ORDER BY created_at DESC, id DESC LIMIT ?3) ORDER BY created_at, id`, run, state, limit)
	if err != nil {
		return nil, fmt.Errorf("store: side questions of %s: %w", run, err)
	}
	list, err := collect(rows, scanSideQuestion)
	if err != nil {
		return nil, fmt.Errorf("store: side questions of %s: %w", run, err)
	}
	return list, nil
}

// FailPendingSideQuestions fails every pending side question with reason
// and returns them: at a server's start, no answer is coming for one.
func (d *DB) FailPendingSideQuestions(ctx context.Context, reason string) ([]*SideQuestion, error) {
	rows, err := d.db.QueryContext(ctx, `UPDATE side_questions SET state = ?, error = ?, answered_at = ? WHERE state = ?
		RETURNING `+sideQuestionCols, SideQuestionFailed, reason, time.Now().UnixNano(), SideQuestionPending)
	if err != nil {
		return nil, fmt.Errorf("store: fail pending side questions: %w", err)
	}
	failed, err := collect(rows, scanSideQuestion)
	if err != nil {
		return nil, fmt.Errorf("store: fail pending side questions: %w", err)
	}
	return failed, nil
}
