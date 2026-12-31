package draftterminal

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// Current must check current membership and authorization, the queued edit
// and the writer fence in tx. It returns the trusted capture sequence within
// the edit, the current source and, for a claim, the exact reservation.
// It must not issue work.
type Current func(context.Context, *sql.Tx, draft.Request, Transfer) (int64, workerrecovery.Target, error)

type SQLiteJournal struct {
	db      *sql.DB
	owner   draft.Owner
	objects *artifact.Folder
	current Current
}

func NewJournal(ctx context.Context, db *sql.DB, owner draft.Owner, objects *artifact.Folder, current Current) (*SQLiteJournal, error) {
	if db == nil || objects == nil || current == nil {
		return nil, errors.New("missing draft journal resources")
	}
	_, err := db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS draft_points(
 cluster TEXT, team TEXT, member TEXT, sequence INTEGER NOT NULL, point BLOB NOT NULL,
 PRIMARY KEY(cluster,team,member));
 CREATE TABLE IF NOT EXISTS draft_claims(
 cluster TEXT, team TEXT, run TEXT, generation INTEGER, transfer BLOB NOT NULL,
 PRIMARY KEY(cluster,team,run,generation));`)
	if err != nil {
		return nil, err
	}
	return &SQLiteJournal{db, owner, objects, current}, nil
}

var errMismatch = errors.New("draft journal mismatch")

func (j *SQLiteJournal) Retain(ctx context.Context, t Transfer) error {
	if t.Target.Worker != "" || t.Target.Generation != 0 {
		return errMismatch
	}
	return j.record(ctx, t, retain, nil)
}

func (j *SQLiteJournal) Claim(ctx context.Context, t Transfer) error {
	if t.Target.Worker == "" || t.Target.Generation <= t.Target.Source.Generation {
		return errMismatch
	}
	return j.record(ctx, t, claimDestination, nil)
}

// PendingStage resumes only an identical, unacknowledged upload. Its
// caller serializes uploads and fences the acknowledged destination in
// Current. The worker must bind repeated transfers to one immutable disk.
type PendingStage struct{ *SQLiteJournal }

func (p PendingStage) Claim(ctx context.Context, t Transfer) error {
	if t.Target.Worker == "" || t.Target.Generation <= t.Target.Source.Generation {
		return errMismatch
	}
	return p.record(ctx, t, resumeDestination, nil)
}

type journalAction int

const (
	retain journalAction = iota
	claimDestination
	resumeDestination
	readLatest
)

// Latest returns the verified source only. Claim rechecks the reservation.
func (j *SQLiteJournal) Latest(ctx context.Context, e Edit) (Transfer, error) {
	return j.latest(ctx, e, nil)
}

// Publishable returns a clean point for an active editor. It runs check
// against the original edit in the same transaction as the writer fence.
func (j *SQLiteJournal) Publishable(ctx context.Context, e Edit, check func(context.Context, *sql.Tx, draft.Request) error) (Transfer, error) {
	if check == nil {
		return Transfer{}, errMismatch
	}
	return j.latest(ctx, e, check)
}

type checkFinish func(context.Context, *sql.Tx, draft.Request) error

func (j *SQLiteJournal) latest(ctx context.Context, e Edit, check checkFinish) (Transfer, error) {
	if e.Owner != j.owner {
		return Transfer{}, errMismatch
	}
	var raw []byte
	err := j.db.QueryRowContext(ctx, "SELECT point FROM draft_points WHERE cluster=? AND team=? AND member=?", e.Cluster, e.Team, e.Member).Scan(&raw)
	if err != nil {
		return Transfer{}, err
	}
	var t Transfer
	if json.Unmarshal(raw, &t) != nil || t.Edit != e || t.Target.Worker != "" || t.Target.Generation != 0 {
		return Transfer{}, errMismatch
	}
	if err := j.record(ctx, t, readLatest, check); err != nil {
		return Transfer{}, err
	}
	return t, nil
}

func (j *SQLiteJournal) record(ctx context.Context, t Transfer, action journalAction, check checkFinish) error {
	a := Adapter{Owner: j.owner, Objects: j.objects, Journal: j}
	if err := a.check(t); err != nil {
		return err
	}
	if t.Point.Manifest == (artifact.Digest{}) {
		return errMismatch
	}
	if err := j.objects.CheckState(ctx, t.Point); err != nil {
		return err
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Serialize with draft edits before reading the receipt or current fence.
	if _, err = tx.ExecContext(ctx, "UPDATE draft_points SET sequence=sequence WHERE cluster=? AND 0", t.Cluster); err != nil {
		return err
	}
	if err = j.recordTx(ctx, tx, t, action, check); err != nil {
		return err
	}
	return tx.Commit()
}

// The caller holds the SQLite writer lock and has checked the immutable point.
func (j *SQLiteJournal) recordTx(ctx context.Context, tx *sql.Tx, t Transfer, action journalAction, check checkFinish) error {
	var request, result []byte
	var editor string
	err := tx.QueryRowContext(ctx, `SELECT o.request,o.result,d.editor FROM drafts d JOIN draft_operations o ON o.operation=?
 WHERE d.cluster=? AND d.team=? AND d.member=? AND d.draft=? AND d.generation=? AND d.published<d.generation`,
		t.Operation, t.Cluster, t.Team, t.Member, t.Draft, t.Generation).Scan(&request, &result, &editor)
	if err != nil {
		return err
	}
	var r draft.Request
	want := draft.Result{Version: 1, Owner: t.Owner, Draft: t.Draft, Operation: t.Operation, Generation: t.Generation, Status: "editing"}
	var got draft.Result
	if json.Unmarshal(request, &r) != nil || json.Unmarshal(result, &got) != nil || got != want ||
		r.Version != 1 || r.Owner != t.Owner || r.Draft != t.Draft || r.Operation != t.Operation || r.Action != "edit" || r.Scope != "edit" ||
		r.Expected != t.Generation-1 || r.Session != string(t.Target.Source.Run) || (editor != r.Session && (action == retain || editor != "")) {
		return errMismatch
	}
	if check != nil {
		if editor == "" || !t.Point.Clean {
			return errMismatch
		}
		if err = check(ctx, tx, r); err != nil {
			return err
		}
	}
	if editor == "" {
		var retained int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM (SELECT CAST(result AS TEXT) AS receipt, operation FROM draft_operations)
 WHERE json_extract(receipt,'$.Version')=1 AND json_extract(receipt,'$.Cluster')=?
 AND json_extract(receipt,'$.Team')=? AND json_extract(receipt,'$.Member')=?
 AND json_extract(receipt,'$.Draft')=? AND json_extract(receipt,'$.Generation')=?
 AND json_extract(receipt,'$.Operation')=operation AND json_extract(receipt,'$.Status')='failed'
 AND json_extract(receipt,'$.Failure') IN ('interrupted','oversize') LIMIT 1`, t.Cluster, t.Team, t.Member, t.Draft, t.Generation).Scan(&retained)
		if err != nil {
			return err
		}
	}
	seq, target, err := j.current(ctx, tx, r, t)
	if err != nil {
		return err
	}
	if seq <= 0 || target != t.Target {
		return errMismatch
	}
	point := t
	point.Target = workerrecovery.Target{Source: t.Target.Source}
	raw, err := json.Marshal(point)
	if err != nil {
		return err
	}
	var old []byte
	var prior int64
	err = tx.QueryRowContext(ctx, "SELECT sequence,point FROM draft_points WHERE cluster=? AND team=? AND member=?", t.Cluster, t.Team, t.Member).Scan(&prior, &old)
	if err == nil {
		var previous Transfer
		if json.Unmarshal(old, &previous) != nil || previous.Version != 1 || previous.Owner != t.Owner || previous.Draft != t.Draft || previous.Generation <= 0 || previous.Generation > t.Generation || prior <= 0 {
			return errMismatch
		}
		same := prior == seq && bytes.Equal(raw, old)
		if action != retain && !same {
			return errMismatch
		}
		if previous.Generation == t.Generation && (previous.Edit != t.Edit || previous.Target.Source.Generation > t.Target.Source.Generation || (seq <= prior && !same)) {
			return errMismatch
		}
	} else if action != retain || !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if action == readLatest {
		return nil
	}
	if action == claimDestination || action == resumeDestination {
		full, marshalErr := json.Marshal(t)
		if marshalErr != nil {
			return marshalErr
		}
		if action == resumeDestination {
			var saved []byte
			err = tx.QueryRowContext(ctx, "SELECT transfer FROM draft_claims WHERE cluster=? AND team=? AND run=? AND generation=?", t.Cluster, t.Team, r.Session, t.Target.Generation).Scan(&saved)
			if err == nil {
				if !bytes.Equal(saved, full) {
					return errMismatch
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO draft_claims(cluster,team,run,generation,transfer) VALUES(?,?,?,?,?)", t.Cluster, t.Team, r.Session, t.Target.Generation, full); err != nil {
			return err
		}
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO draft_points(cluster,team,member,sequence,point) VALUES(?,?,?,?,?)
 ON CONFLICT(cluster,team,member) DO UPDATE SET sequence=excluded.sequence,point=excluded.point`, t.Cluster, t.Team, t.Member, seq, raw)
		if err != nil {
			return err
		}
	}
	return nil
}
