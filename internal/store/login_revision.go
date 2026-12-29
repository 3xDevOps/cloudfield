package store

import (
	"context"
	"database/sql"
	"math"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	lr "github.com/cloudfield-ai/cloudfield/internal/scheduler/loginrefresh"
)

// LoginRevision binds a controller selection to one operation. Only the
// controller allocates the fresh home ID. It is never a path from a session.
type LoginRevision struct {
	db    *DB
	grant lr.Grant
	stage domain.LoginID
}

func (d *DB) LoginRevision(selected lr.Scope, g lr.Grant) (*LoginRevision, error) {
	if selected != g.Scope || selected.Team == "" || selected.Member == "" || selected.Provider == "" || !selected.Login.Added() || g.Version != 1 || g.Revision < 1 || g.Revision == math.MaxInt64 {
		return nil, lr.ErrUnavailable
	}
	id, err := NewLoginID()
	if err != nil {
		return nil, err
	}
	return &LoginRevision{d, g, id}, nil
}

func (r *LoginRevision) StageID() domain.LoginID { return r.stage }

const loginOwner = `EXISTS (SELECT 1 FROM agent_logins a JOIN members m ON m.id=a.member_id
 WHERE a.member_id=?2 AND a.agent=?3 AND a.id=?4 AND m.pending=0 AND m.merged_into='' AND m.role IN ('collaborator','admin','super_admin'))`

// Enroll records a separately confirmed initial home once. Keep disconnected
// rows across deletion so reuse of a login ID cannot restart its sequence.
func (r *LoginRevision) Enroll(ctx context.Context) error {
	g := r.grant
	if g.Revision != 1 {
		return lr.ErrUnavailable
	}
	return r.db.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS login_revisions (
 team TEXT NOT NULL, member TEXT NOT NULL, agent TEXT NOT NULL, login TEXT NOT NULL,
 version INTEGER NOT NULL, revision INTEGER NOT NULL, state TEXT NOT NULL, home TEXT NOT NULL,
 PRIMARY KEY(agent,login)
 );
 CREATE TRIGGER IF NOT EXISTS login_revision_delete AFTER DELETE ON agent_logins BEGIN
 UPDATE login_revisions SET state='disconnected',home='',revision=revision+1
 WHERE agent=OLD.agent AND login=OLD.id AND member=OLD.member_id;
 END;
 CREATE TRIGGER IF NOT EXISTS login_revision_move AFTER UPDATE OF member_id,agent,id ON agent_logins
 WHEN OLD.member_id<>NEW.member_id OR OLD.agent<>NEW.agent OR OLD.id<>NEW.id BEGIN
 UPDATE login_revisions SET state='disconnected',home='',revision=revision+1
 WHERE agent=OLD.agent AND login=OLD.id AND member=OLD.member_id;
 END;
 CREATE TRIGGER IF NOT EXISTS login_revision_member AFTER UPDATE OF pending,merged_into,role ON members
 WHEN NEW.pending OR NEW.merged_into<>'' OR NEW.role NOT IN ('collaborator','admin','super_admin') BEGIN
 UPDATE login_revisions SET state='disconnected',home='',revision=revision+1 WHERE member=OLD.id;
 END;
 CREATE TRIGGER IF NOT EXISTS login_revision_remove AFTER DELETE ON members BEGIN
 UPDATE login_revisions SET state='disconnected',home='',revision=revision+1 WHERE member=OLD.id;
 END;`)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO login_revisions
 SELECT ?1,?2,?3,?4,1,1,'ready',?5 WHERE `+loginOwner+` ON CONFLICT DO NOTHING`, g.Team, g.Member, g.Provider, g.Login, r.stage)
		if err != nil {
			return err
		}
		return requireRow(res, "enroll login revision")
	})
}

const currentLogin = `team=?1 AND member=?2 AND agent=?3 AND login=?4
 AND version=1 AND revision=?5 AND state=?6 AND ` + loginOwner

func (r *LoginRevision) Current(ctx context.Context) (domain.LoginID, error) {
	g := r.grant
	var id domain.LoginID
	err := r.db.db.QueryRowContext(ctx, `SELECT home FROM login_revisions WHERE `+currentLogin+` AND home<>''`, g.Team, g.Member, g.Provider, g.Login, g.Revision, lr.Ready).Scan(&id)
	return id, err
}

func (r *LoginRevision) CompareAndSwap(ctx context.Context, g lr.Grant, from, to lr.State, next int64, home string) (bool, error) {
	if g != r.grant {
		return false, nil
	}
	switch to {
	case lr.Pending:
		if from != lr.Ready || next != g.Revision || home != "" {
			return false, nil
		}
	case lr.Ready:
		if (from != lr.Ready && from != lr.Pending && from != lr.Disconnected) || next != g.Revision+1 || home != string(r.stage) {
			return false, nil
		}
	case lr.Disconnected:
		if (from != lr.Ready && from != lr.Pending) || next != g.Revision+1 || home != "" {
			return false, nil
		}
	default:
		return false, nil
	}
	res, err := r.db.db.ExecContext(ctx, `UPDATE login_revisions SET state=?7,revision=?8,
 home=CASE WHEN ?7='pending' THEN home ELSE ?9 END WHERE `+currentLogin+`
 AND (?7<>'ready' OR home<>?9)`, g.Team, g.Member, g.Provider, g.Login, g.Revision, from, to, next, home)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CurrentLoginGrant reads a fresh selection after controller authorization.
func (d *DB) CurrentLoginGrant(ctx context.Context, s lr.Scope) (lr.Grant, error) {
	g := lr.Grant{Scope: s, Version: 1}
	err := d.db.QueryRowContext(ctx, `SELECT revision FROM login_revisions WHERE
 team=?1 AND member=?2 AND agent=?3 AND login=?4 AND version=1 AND state='ready' AND home<>'' AND `+loginOwner, s.Team, s.Member, s.Provider, s.Login).Scan(&g.Revision)
	if err != nil {
		return lr.Grant{}, err
	}
	return g, nil
}
