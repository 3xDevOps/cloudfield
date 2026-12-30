package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// InstallAccess comes from the server. TrustedTurn, Turn and Door are
// required while issuing and deciding. Permission and isolation remain
// required for the worker and the member's result.
type InstallAccess struct {
	InstallAuthority
	Turn, Door                        string
	Granted, TrustedTurn, OutsideRead bool
	WorkerEditor                      bool
}

// The server resolves the current member and grant against the same snapshot.
type environmentRecords struct {
	now     func() time.Time
	current func(context.Context, *sql.Tx, domain.MemberID) (InstallAccess, error)
}

func newEnvironmentRecords(ctx context.Context, db *sql.DB, current func(context.Context, *sql.Tx, domain.MemberID) (InstallAccess, error)) (environmentRecords, error) {
	if db == nil || current == nil {
		return environmentRecords{}, ErrInstallDenied
	}
	_, err := db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS install_cards(
 id TEXT PRIMARY KEY, terms BLOB NOT NULL, door TEXT NOT NULL, turn_id TEXT NOT NULL, created_ns INTEGER NOT NULL,
 decision INTEGER, failure TEXT NOT NULL DEFAULT '', revoked INTEGER NOT NULL DEFAULT 0, claimed INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS install_jobs(
 id TEXT PRIMARY KEY, payload BLOB NOT NULL, generation INTEGER NOT NULL, result BLOB);
 CREATE TABLE IF NOT EXISTS install_queue(
 id TEXT PRIMARY KEY, payload BLOB NOT NULL, generation INTEGER NOT NULL, placing INTEGER NOT NULL CHECK(placing IN (0,1)));
 CREATE INDEX IF NOT EXISTS install_unfinished ON install_jobs(id) WHERE result IS NULL;
 CREATE TABLE IF NOT EXISTS install_recent(member TEXT PRIMARY KEY, id TEXT NOT NULL);`)
	return environmentRecords{time.Now, current}, err
}

func (r environmentRecords) issue(ctx context.Context, tx *sql.Tx, s *Service, m *member, op environmentOperation, expectedTurn string) (*Card, error) {
	origin, turn := m.turn()
	card, err := s.environmentCard(ctx, m, op, true)
	if err != nil {
		return nil, err
	}
	if origin.Door != card.Origin.Door || turn == "" || turn != expectedTurn {
		return nil, ErrInstallDenied
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO install_cards(id,terms,door,turn_id,created_ns) VALUES(?,?,?,?,?)", op.ID, card.Params, origin.Door, turn, card.CreatedAt.UnixNano()); err != nil {
		return nil, err
	}
	if _, err = r.load(ctx, tx, op.ID, false); err != nil {
		return nil, err
	}
	return card, nil
}

func (r environmentRecords) load(ctx context.Context, tx *sql.Tx, id string, approved bool) (environmentOperation, error) {
	var raw []byte
	var door, turn string
	var op environmentOperation
	err := tx.QueryRowContext(ctx, `SELECT terms,door,turn_id FROM install_cards WHERE id=? AND revoked=0 AND
 ((? AND decision=1) OR (NOT ? AND decision IS NULL))`, id, approved, approved).Scan(&raw, &door, &turn)
	if err != nil {
		return op, err
	}
	if json.Unmarshal(raw, &op) != nil || op.ID != id {
		return environmentOperation{}, ErrInstallDenied
	}
	live, err := r.current(ctx, tx, op.Member)
	if err != nil {
		return environmentOperation{}, err
	}
	expected, err := op.confirmation(live.TrustedTurn, r.now())
	if err != nil || string(expected.Params) != string(raw) || live.InstallAuthority != op.InstallAuthority || !live.Granted || live.OutsideRead || live.Turn != turn || turn == "" || turn == flushEntry || live.Door != door || Door(door).Door != door {
		return environmentOperation{}, ErrInstallDenied
	}
	if live.WorkerEditor {
		// A worker's first placement is keyed by session and generation one.
		// Its journal survives release, so a new edit needs a fresh session.
		var used bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM install_jobs
 WHERE id<>? AND json_extract(CAST(payload AS TEXT),'$.Session')=?)`, op.ID, op.Session).Scan(&used)
		if err != nil {
			return environmentOperation{}, err
		}
		if used {
			return environmentOperation{}, ErrInstallDenied
		}
	}
	return op, nil
}

func (r environmentRecords) decide(ctx context.Context, tx *sql.Tx, actor domain.MemberID, op environmentOperation, approve bool) error {
	saved, err := r.load(ctx, tx, op.ID, false)
	if err != nil {
		return err
	}
	if actor != saved.Member || saved != op {
		return ErrInstallDenied
	}
	var id string
	return tx.QueryRowContext(ctx, "UPDATE install_cards SET decision=? WHERE id=? AND decision IS NULL AND revoked=0 RETURNING id", approve, op.ID).Scan(&id)
}

func (r environmentRecords) revoke(ctx context.Context, tx *sql.Tx, actor domain.MemberID, op environmentOperation) error {
	if actor != op.Member {
		return ErrInstallDenied
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	var id string
	return tx.QueryRowContext(ctx, "UPDATE install_cards SET revoked=1 WHERE id=? AND terms=? RETURNING id", op.ID, raw).Scan(&id)
}

func (r environmentRecords) claimInstall(ctx context.Context, tx *sql.Tx, op environmentOperation, generation int64) error {
	saved, err := r.load(ctx, tx, op.ID, true)
	if err != nil {
		return err
	}
	if saved != op || generation != op.Generation+1 {
		return ErrInstallDenied
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, "UPDATE install_cards SET claimed=1 WHERE id=? AND decision=1 AND claimed=0 AND revoked=0 AND failure='' RETURNING terms", op.ID).Scan(&raw); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO install_jobs(id,payload,generation) VALUES(?,?,?)", op.ID, raw, generation); err != nil {
		return err
	}
	// Earlier jobs cannot acquire this marker on restart.
	_, err = tx.ExecContext(ctx, "INSERT INTO install_queue(id,payload,generation,placing) VALUES(?,?,?,0)", op.ID, raw, generation)
	return err
}

func (out environmentResult) validFor(op environmentOperation) bool {
	if out.Schema != 1 || out.Operation != op || out.Generation != op.Generation+1 {
		return false
	}
	published := out.Status == "published" && environmentDigest.MatchString(out.Digest) && out.UncompressedBytes > 0 && out.Failure == ""
	failed := out.Status == "failed" && out.Failure != "" && out.Digest == "" && out.UncompressedBytes == 0
	expired := out.Status == "expired" && out.Failure == "" && out.Digest == "" && out.UncompressedBytes == 0 && out.InterruptedBy == (InstallAuthority{})
	return published || failed || expired
}

// A running job can finish after a newer proposal has already failed.
func (op environmentOperation) recordLatest(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO install_recent(member,id) VALUES(?,?)
 ON CONFLICT(member) DO UPDATE SET id=excluded.id`, op.Member, op.ID)
	return err
}

// Only the server records a confirmed result for an already claimed job.
func (r environmentRecords) completeInstall(ctx context.Context, tx *sql.Tx, out environmentResult) error {
	op := out.Operation
	if !out.validFor(op) {
		return ErrInstallDenied
	}
	terms, err := json.Marshal(op)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	var id string
	if err = tx.QueryRowContext(ctx, "UPDATE install_jobs SET result=? WHERE id=? AND payload=? AND generation=? AND result IS NULL RETURNING id", raw, op.ID, terms, out.Generation).Scan(&id); err != nil {
		return err
	}
	return op.recordLatest(ctx, tx)
}

func (r environmentRecords) outcome(ctx context.Context, tx *sql.Tx, actor domain.MemberID, op environmentOperation) (environmentResult, error) {
	if actor != op.Member {
		return environmentResult{}, ErrInstallDenied
	}
	live, err := r.current(ctx, tx, actor)
	if err != nil {
		return environmentResult{}, err
	}
	if !live.Granted || live.OutsideRead || live.Member != op.Member || live.Cluster != op.Cluster ||
		live.Team != op.Team || live.Session != op.Session {
		return environmentResult{}, ErrInstallDenied
	}
	out, err := storedOutcome(ctx, tx, op)
	if err != nil {
		if errors.Is(err, errEnvironmentPending) && live.InstallAuthority != op.InstallAuthority {
			return environmentResult{}, ErrInstallDenied
		}
		return environmentResult{}, err
	}
	authority := op.InstallAuthority
	if out.InterruptedBy != (InstallAuthority{}) {
		if out.Status != "failed" || out.Failure != "interrupted" {
			return environmentResult{}, ErrInstallDenied
		}
		authority = out.InterruptedBy
	}
	if live.InstallAuthority != authority {
		return environmentResult{}, ErrInstallDenied
	}
	return out, nil
}

// storedOutcome checks the original receipt. The caller checks today's
// authority for either the member's card or a separately authorized pin.
func storedOutcome(ctx context.Context, tx *sql.Tx, op environmentOperation) (environmentResult, error) {
	terms, err := json.Marshal(op)
	if err != nil {
		return environmentResult{}, err
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT result FROM install_jobs JOIN install_cards USING(id)
 WHERE id=? AND payload=? AND generation=? AND revoked=0 AND terms=payload AND claimed=1 AND decision=1`, op.ID, terms, op.Generation+1).Scan(&raw)
	if err != nil {
		return environmentResult{}, err
	}
	if raw == nil {
		return environmentResult{}, errEnvironmentPending
	}
	var out environmentResult
	if json.Unmarshal(raw, &out) != nil || !out.validFor(op) {
		return environmentResult{}, ErrInstallDenied
	}
	return out, nil
}
