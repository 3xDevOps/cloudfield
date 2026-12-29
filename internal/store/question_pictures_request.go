package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// PicturesRequest is a person's request for new pictures for one version
// of a question.
type PicturesRequest struct {
	Version int
	At      time.Time
	By      domain.MemberID
	ByName  string
	Key     string
}

// ErrQuestionRunEnded is a request for new pictures from a session that
// ended, which nothing would read.
var ErrQuestionRunEnded = errors.New("store: the session that asked has ended")

// ErrQuestionNoPictures is a request for new pictures for a question
// version that shows none, so it has nothing to take again.
var ErrQuestionNoPictures = errors.New("store: the question version shows no pictures")

// ErrQuestionAnswerFirst is a request for new pictures while the session
// that asked also waits on an open needs-input question.
var ErrQuestionAnswerFirst = errors.New("store: the session waits on a needs-input question")

// RequestQuestionPictures records r as the request for new pictures for
// version r.Version of open question id, and writes mail, addressed to the
// run that asked it, in the same transaction. It reports false, writing
// nothing, when another request for that version came first; a retry by
// r.By under r.Key reports true and writes nothing. It fails ErrNotFound,
// ErrQuestionsOff, ErrQuestionNeedsInput, ErrQuestionClosed,
// ErrQuestionChanged, ErrQuestionNoPictures, ErrQuestionRunEnded or
// ErrQuestionAnswerFirst, returning the question as it is for the last five.
func (d *DB) RequestQuestionPictures(ctx context.Context, id string, r PicturesRequest, mail *RunMessage) (bool, *RunMessage, *Question, error) {
	if r.Version < 1 || r.By == "" || r.Key == "" || mail == nil {
		return false, nil, nil, errors.New("store: request question pictures: version, member, key and mail are required")
	}
	at, err := encodeTime(r.At)
	if err != nil {
		return false, nil, nil, fmt.Errorf("store: request question pictures: %w", err)
	}
	var (
		q         *Question
		wrote     *RunMessage
		requested bool
	)
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		if q, txErr = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, id)); txErr != nil {
			return mapNoRows(txErr)
		}
		if p := q.PicturesRequested; p != nil && p.Version == r.Version && p.By == r.By && p.Key == r.Key {
			requested = true
			return nil
		}
		on, txErr := workspaceQuestionsOn(ctx, tx, q.WorkspaceID)
		var live, waits bool
		if txErr == nil {
			txErr = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND `+liveRunStatus+`)`, q.RunID).Scan(&live)
		}
		if txErr == nil {
			txErr = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM questions WHERE run_id = ? AND source = ? AND state = 'open')`,
				q.RunID, QuestionFromNeedsInput).Scan(&waits)
		}
		switch {
		case txErr != nil:
			return txErr
		case !on:
			return ErrQuestionsOff
		case q.Source == QuestionFromNeedsInput:
			return ErrQuestionNeedsInput
		case q.State != "open":
			return ErrQuestionClosed
		case q.Version != r.Version:
			return ErrQuestionChanged
		case !slices.ContainsFunc(q.Options, func(o QuestionOption) bool { return len(o.Pictures) > 0 }):
			return ErrQuestionNoPictures
		case !live:
			return ErrQuestionRunEnded
		case waits:
			return ErrQuestionAnswerFirst
		case q.PicturesRequested != nil && q.PicturesRequested.Version == q.Version:
			return nil
		}
		if _, txErr = tx.ExecContext(ctx, `UPDATE questions SET pictures_requested_version = version, pictures_requested_at = ?,
			pictures_requested_by = ?, pictures_requested_by_name = ?, pictures_requested_key = ? WHERE id = ? AND state = 'open' AND version = ?`,
			at, r.By, r.ByName, r.Key, id, r.Version); txErr != nil {
			return txErr
		}
		mail.WorkspaceID, mail.FromRun, mail.ToRun = q.WorkspaceID, q.RunID, q.RunID
		if txErr = insertQuestionMail(ctx, tx, mail, RunMessageKindMessage); txErr != nil {
			return txErr
		}
		wrote, requested = mail, true
		q.PicturesRequested = &r
		return nil
	})
	if err != nil {
		return false, nil, q, fmt.Errorf("store: request pictures for question %s: %w", id, err)
	}
	return requested, wrote, q, nil
}
