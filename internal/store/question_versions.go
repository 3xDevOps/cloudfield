package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ErrQuestionReplaceChanges refuses a replacement that changes more of a
// question than its pictures, pick and reason; it keeps the deadline.
var ErrQuestionReplaceChanges = errors.New("store: a replacement changes only the pictures, pick and reason")

// QuestionVersion is one version of a question: the options and pictures
// it offered and the asker's pick, as asked at CreatedAt.
type QuestionVersion struct {
	Version   int
	Options   []QuestionOption
	Pick      string
	Reason    string
	CreatedAt time.Time
}

func insertQuestionVersion(ctx context.Context, tx *sql.Tx, q *Question, options string, createdAt int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO question_versions (question_id, version, run_id, idempotency_key, options, asker_pick, asker_reason, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, q.ID, q.Version, q.RunID, q.IdempotencyKey, options, q.Pick, q.Reason, createdAt)
	if errors.Is(mapConstraint(err, ErrNotFound), ErrConflict) {
		return fmt.Errorf("%w: %q", ErrQuestionKeyConflict, q.IdempotencyKey)
	}
	return err
}

// questionByKey returns the question run asked, replaced or matched under
// key as it stands, and as that key asked it; replaced says the key made a
// replacement.
func questionByKey(ctx context.Context, tx *sql.Tx, run domain.RunID, key string) (now, asked *Question, replaced bool, err error) {
	var (
		id      string
		version int
		options string
		pick    string
		reason  string
	)
	if err = tx.QueryRowContext(ctx, `SELECT question_id, version, options, asker_pick, asker_reason, version > 1 FROM question_versions WHERE run_id = ?1 AND idempotency_key = ?2
		UNION ALL SELECT v.question_id, v.version, v.options, v.asker_pick, v.asker_reason, 0 FROM question_keys k
			JOIN question_versions v ON v.question_id = k.question_id AND v.version = k.version WHERE k.run_id = ?1 AND k.idempotency_key = ?2`,
		run, key).Scan(&id, &version, &options, &pick, &reason, &replaced); err != nil {
		return nil, nil, false, err
	}
	if now, err = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?`, id)); err != nil {
		return nil, nil, false, err
	}
	then := *now
	then.Version, then.Pick, then.Reason, then.Options = version, pick, reason, nil
	if err = json.Unmarshal([]byte(options), &then.Options); err != nil {
		return nil, nil, false, fmt.Errorf("question %s version %d options: %w", id, version, err)
	}
	return now, &then, replaced, nil
}

// askedAlike reports whether q asks what a asked, apart from its source
// and in_person: the server's own picture fields are not compared.
func askedAlike(a, q *Question) bool {
	return a.Pick == q.Pick && a.Reason == q.Reason && sameFrame(a, q) &&
		slices.EqualFunc(a.Options, q.Options, func(x, y QuestionOption) bool {
			return slices.EqualFunc(x.Pictures, y.Pictures, func(p, r QuestionPicture) bool {
				return p.PacketID == r.PacketID && p.ArtifactID == r.ArtifactID && p.Viewport == r.Viewport && p.Caption == r.Caption && p.Alt == r.Alt
			})
		})
}

// plainAsk reports whether q shows no pictures and no group, as every
// question did before versions: such asks match as they did then.
func plainAsk(q *Question) bool {
	return q.GroupID == "" && !slices.ContainsFunc(q.Options, func(o QuestionOption) bool { return len(o.Pictures) > 0 })
}

// sameFrame reports whether q keeps what a replacement of a may not
// change: the text, the options' ids and labels, the default, urgency and
// group.
func sameFrame(a, q *Question) bool {
	return a.Text == q.Text && a.Default == q.Default && a.Urgency == q.Urgency &&
		a.GroupID == q.GroupID && a.GroupName == q.GroupName &&
		slices.EqualFunc(a.Options, q.Options, func(x, y QuestionOption) bool { return x.ID == y.ID && x.Label == y.Label })
}

// ReplaceQuestion makes q, asked under a new idempotency key, the next
// version of q.RunID's open question id: its options' pictures, the pick
// and the reason change, the earlier version stays in question_versions
// and the question stays open. It reports whether q made a new version; a
// retry under the key returns the question as it stands, or
// ErrQuestionKeyConflict unless it asks what the key asked; a key that
// asked a question, rather than replaced one, is a conflict too. It fails
// ErrNotFound when the run did not ask id, ErrQuestionNeedsInput for a
// needs-input question, ErrQuestionsOff while the workspace has the
// questions setting off, ErrQuestionClosed once the question left open,
// ErrQuestionReplaceChanges when q changes anything else and
// ErrQuestionVersionsFull at QuestionVersionCap versions.
func (d *DB) ReplaceQuestion(ctx context.Context, id string, q *Question) (bool, error) {
	if q == nil || q.RunID == "" || q.IdempotencyKey == "" {
		return false, errors.New("store: replace question: run_id and idempotency_key are required")
	}
	if q.Urgency == "" {
		q.Urgency = "soon"
	}
	if q.Options == nil {
		q.Options = []QuestionOption{}
	}
	options, err := json.Marshal(q.Options)
	if err != nil {
		return false, fmt.Errorf("store: replace question %s: %w", id, err)
	}
	createdAt, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("store: replace question %s: %w", id, err)
	}
	replaced := false
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		now, asked, replacedBy, txErr := questionByKey(ctx, tx, q.RunID, q.IdempotencyKey)
		if txErr == nil {
			if now.Source == QuestionFromNeedsInput {
				return ErrQuestionNeedsInput
			}
			if !replacedBy || now.ID != id || now.InPerson != q.InPerson || !askedAlike(asked, q) || q.DeadlineMinutes != 0 && q.DeadlineMinutes != now.DeadlineMinutes {
				return fmt.Errorf("%w: %q", ErrQuestionKeyConflict, q.IdempotencyKey)
			}
			*q = *now
			return nil
		}
		if !errors.Is(txErr, sql.ErrNoRows) {
			return txErr
		}
		cur, txErr := scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ? AND run_id = ?`, id, q.RunID))
		if txErr != nil {
			return mapNoRows(txErr)
		}
		on, txErr := workspaceQuestionsOn(ctx, tx, cur.WorkspaceID)
		switch {
		case txErr != nil:
			return txErr
		case !on:
			return ErrQuestionsOff
		case cur.Source == QuestionFromNeedsInput:
			return ErrQuestionNeedsInput
		case cur.State != "open":
			return ErrQuestionClosed
		case cur.InPerson != q.InPerson || !sameFrame(cur, q) || q.DeadlineMinutes != 0 && q.DeadlineMinutes != cur.DeadlineMinutes:
			return ErrQuestionReplaceChanges
		case cur.Version >= QuestionVersionCap:
			return &QuestionVersionsFullError{ID: id, NoDefault: cur.Default == ""}
		}
		if _, txErr = tx.ExecContext(ctx, `UPDATE questions SET version = version + 1, options = ?, asker_pick = ?, asker_reason = ?
			WHERE id = ? AND state = 'open' AND version = ?`, string(options), q.Pick, q.Reason, id, cur.Version); txErr != nil {
			return txErr
		}
		cur.Version, cur.Options, cur.Pick, cur.Reason = cur.Version+1, q.Options, q.Pick, q.Reason
		next := *cur
		next.IdempotencyKey = q.IdempotencyKey
		if txErr = insertQuestionVersion(ctx, tx, &next, string(options), createdAt); txErr != nil {
			return txErr
		}
		*q = *cur
		replaced = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: replace question %s: %w", id, err)
	}
	return replaced, nil
}

// QuestionVersions returns every version of the questions ids, oldest
// first, by question.
func (d *DB) QuestionVersions(ctx context.Context, ids []string) (map[string][]QuestionVersion, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("store: question versions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT question_id, version, options, asker_pick, asker_reason, created_at FROM question_versions
		WHERE question_id IN (SELECT value FROM json_each(?)) ORDER BY question_id, version`, string(list))
	if err != nil {
		return nil, fmt.Errorf("store: question versions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	out := map[string][]QuestionVersion{}
	for rows.Next() {
		var (
			id, options string
			v           QuestionVersion
			created     int64
		)
		if err = rows.Scan(&id, &v.Version, &options, &v.Pick, &v.Reason, &created); err != nil {
			return nil, fmt.Errorf("store: question versions: %w", err)
		}
		if err = json.Unmarshal([]byte(options), &v.Options); err != nil {
			return nil, fmt.Errorf("store: question %s version %d options: %w", id, v.Version, err)
		}
		v.CreatedAt = decodeTime(created)
		out[id] = append(out[id], v)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: question versions: %w", err)
	}
	return out, nil
}

// QuestionForReader returns question id to reader, the run that asked it
// or a run its reply mail went to, and ErrNotFound to any other run.
func (d *DB) QuestionForReader(ctx context.Context, id string, reader domain.RunID) (*Question, error) {
	q, err := scanQuestion(d.db.QueryRowContext(ctx, `SELECT `+questionCols+` FROM questions WHERE id = ?1 AND (run_id = ?2
		OR EXISTS (SELECT 1 FROM run_messages m WHERE m.correlation_id = questions.id AND m.from_run = questions.run_id
			AND m.to_run = ?2 AND m.kind = 'reply'))`, id, reader))
	if err != nil {
		return nil, fmt.Errorf("store: question %s for session %s: %w", id, reader, mapNoRows(err))
	}
	return q, nil
}
