package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// AgentLoginStore keeps a member's logins of an agent: the default login,
// in their home, and the logins they added. A member who added none has no
// row, and every query is keyed by the member, so another member's login id
// reads as not found.
type AgentLoginStore interface {
	// ListAgentLogins returns member's logins of agent in order; none when
	// they added none.
	ListAgentLogins(ctx context.Context, member domain.MemberID, agent string) ([]domain.AgentLogin, error)
	// AddAgentLogin inserts login before the named login or last when before
	// is empty, writing the default row on the first add. ErrConflict when
	// its name or id is taken.
	AddAgentLogin(ctx context.Context, login domain.AgentLogin, before domain.LoginID) (domain.AgentLogin, error)
	// RenameAgentLogin renames an added login; ErrConflict when the name is
	// taken.
	RenameAgentLogin(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, name string) error
	// DeleteAgentLogin deletes an added login, and the default login's row
	// with the last one, so a member left with none has no row.
	DeleteAgentLogin(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error
	// OrderAgentLogins puts member's logins of agent in the order of ids,
	// which names each of them once; ErrConflict otherwise.
	OrderAgentLogins(ctx context.Context, member domain.MemberID, agent string, ids []domain.LoginID) error
	SetAgentLoginAutomatic(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, on bool) error
	// AgentLoginUseAtLimit defaults to true, including for the home login
	// before the member adds a second login.
	AgentLoginUseAtLimit(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) (bool, error)
	SetAgentLoginUseAtLimit(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, on bool) error
	// AgentLoginOwner returns the member who holds the added login id of
	// agent; ErrNotFound when none does.
	AgentLoginOwner(ctx context.Context, agent string, id domain.LoginID) (domain.MemberID, error)
	LaterMergedMembers(ctx context.Context, from, owner domain.MemberID) ([]domain.MemberID, error)
}

// NewLoginID returns a new added login's id.
func NewLoginID() (domain.LoginID, error) {
	id, err := newID("lgn")
	return domain.LoginID(id), err
}

const agentLoginColumns = `member_id, agent, id, name, position, automatic, created_at`

func scanAgentLogin(row interface{ Scan(...any) error }) (*domain.AgentLogin, error) {
	var (
		l         domain.AgentLogin
		automatic int
		created   int64
	)
	if err := row.Scan(&l.MemberID, &l.Agent, &l.ID, &l.Name, &l.Position, &automatic, &created); err != nil {
		return nil, err
	}
	l.Automatic, l.CreatedAt = automatic != 0, decodeTime(created)
	return &l, nil
}

func (d *DB) ListAgentLogins(ctx context.Context, member domain.MemberID, agent string) ([]domain.AgentLogin, error) {
	logins, err := listAgentLogins(ctx, d.db, member, agent)
	if err != nil {
		return nil, fmt.Errorf("store: list logins: %w", err)
	}
	return logins, nil
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listAgentLogins(ctx context.Context, q queryer, member domain.MemberID, agent string) ([]domain.AgentLogin, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentLoginColumns+` FROM agent_logins
		WHERE member_id = ? AND agent = ? ORDER BY position, created_at`, member, agent)
	if err != nil {
		return nil, err
	}
	logins, err := collect(rows, scanAgentLogin)
	if err != nil {
		return nil, err
	}
	return derefAll(logins), nil
}

func (d *DB) AddAgentLogin(ctx context.Context, login domain.AgentLogin, before domain.LoginID) (domain.AgentLogin, error) {
	if !login.ID.Added() {
		return domain.AgentLogin{}, fmt.Errorf("store: add login: %q is not an added login's id", login.ID)
	}
	created, timeErr := encodeTime(login.CreatedAt)
	if timeErr != nil {
		return domain.AgentLogin{}, fmt.Errorf("store: add login: %w", timeErr)
	}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		// A sign-in that ends after its member was removed or merged into
		// another adds nothing: no one could list, use or remove it.
		var mergedInto string
		err := tx.QueryRowContext(ctx, `SELECT merged_into FROM members WHERE id = ?`, login.MemberID).Scan(&mergedInto)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && mergedInto != "") {
			return fmt.Errorf("%w: member %s", ErrNotFound, login.MemberID)
		}
		if err != nil {
			return err
		}
		var next int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM agent_logins WHERE member_id = ? AND agent = ?`,
			login.MemberID, login.Agent).Scan(&next); err != nil {
			return err
		}
		insert := `INSERT INTO agent_logins (` + agentLoginColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?)`
		if next == 0 {
			if _, err := tx.ExecContext(ctx, insert, login.MemberID, login.Agent, domain.DefaultLogin, domain.DefaultLogin, 0, true, created); err != nil {
				return mapConstraint(err, ErrNotFound)
			}
			next = 1
		}
		if before != "" {
			// A login removed meanwhile is no place to go before: the new one
			// goes last.
			var at int
			err := tx.QueryRowContext(ctx, `SELECT position FROM agent_logins WHERE member_id = ? AND agent = ? AND id = ?`,
				login.MemberID, login.Agent, before).Scan(&at)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			default:
				next = at
				if _, err := tx.ExecContext(ctx, `UPDATE agent_logins SET position = position + 1 WHERE member_id = ? AND agent = ? AND position >= ?`,
					login.MemberID, login.Agent, next); err != nil {
					return err
				}
			}
		}
		login.Automatic = login.Agent != "codex"
		if _, err := tx.ExecContext(ctx, insert, login.MemberID, login.Agent, login.ID, login.Name, next, login.Automatic, created); err != nil {
			return mapConstraint(err, ErrNotFound)
		}
		login.Position = next
		return nil
	})
	if err != nil {
		return domain.AgentLogin{}, fmt.Errorf("store: add login: %w", err)
	}
	return login, nil
}

func (d *DB) RenameAgentLogin(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, name string) error {
	if !id.Added() {
		return fmt.Errorf("store: rename login: %w", ErrNotFound)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE agent_logins SET name = ? WHERE member_id = ? AND agent = ? AND id = ?`, name, member, agent, id)
	if err != nil {
		return fmt.Errorf("store: rename login: %w", mapConstraint(err, ErrNotFound))
	}
	return requireRow(res, "rename login")
}

func (d *DB) DeleteAgentLogin(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error {
	if !id.Added() {
		return fmt.Errorf("store: remove login: %w", ErrNotFound)
	}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		res, delErr := tx.ExecContext(ctx, `DELETE FROM agent_logins WHERE member_id = ? AND agent = ? AND id = ?`, member, agent, id)
		if delErr != nil {
			return delErr
		}
		if rowErr := requireRow(res, "remove login"); rowErr != nil {
			return rowErr
		}
		if _, err := tx.ExecContext(ctx, clearLoginLimitOptOut, member, agent, id); err != nil {
			return err
		}
		return dropLoneDefault(ctx, tx, member, agent)
	})
	if err != nil {
		return fmt.Errorf("store: remove login: %w", err)
	}
	return nil
}

func (d *DB) OrderAgentLogins(ctx context.Context, member domain.MemberID, agent string, ids []domain.LoginID) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		logins, err := listAgentLogins(ctx, tx, member, agent)
		if err != nil {
			return err
		}
		if len(logins) == 0 {
			return ErrNotFound
		}
		have := make([]domain.LoginID, len(logins))
		for i, l := range logins {
			have[i] = l.ID
		}
		want := slices.Clone(ids)
		slices.Sort(have)
		slices.Sort(want)
		if !slices.Equal(have, want) {
			return fmt.Errorf("%w: the order must name each of your logins once", ErrConflict)
		}
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_logins SET position = ? WHERE member_id = ? AND agent = ? AND id = ?`, i, member, agent, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: order logins: %w", err)
	}
	return nil
}

func (d *DB) SetAgentLoginAutomatic(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, on bool) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE agent_logins SET automatic = ? WHERE member_id = ? AND agent = ? AND id = ?`, on, member, agent, id)
		if err != nil {
			return fmt.Errorf("store: set login automatic: %w", err)
		}
		if err = requireRow(res, "set login automatic"); err != nil {
			return err
		}
		if err = dropLoneDefault(ctx, tx, member, agent); err != nil {
			return fmt.Errorf("store: set login automatic: %w", err)
		}
		return nil
	})
}

// Only Automatic off needs a row for a lone default login.
func dropLoneDefault(ctx context.Context, tx *sql.Tx, member domain.MemberID, agent string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM agent_logins WHERE member_id = ?1 AND agent = ?2 AND id = ?3 AND automatic = 1
		AND NOT EXISTS (SELECT 1 FROM agent_logins WHERE member_id = ?1 AND agent = ?2 AND id <> ?3)`, member, agent, domain.DefaultLogin)
	return err
}

func agentLoginUseAtLimit(ctx context.Context, q queryRower, member domain.MemberID, agent string, id domain.LoginID) (bool, error) {
	var on bool
	err := q.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM agent_login_limit_opt_outs WHERE member_id = ?1 AND agent = ?2 AND login_id = ?3)
		FROM members WHERE id = ?1 AND merged_into = '' AND ?2 <> ''
		AND (?3 = ?4 OR EXISTS (SELECT 1 FROM agent_logins WHERE member_id = ?1 AND agent = ?2 AND id = ?3))`,
		member, agent, id, domain.DefaultLogin).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return on, err
}

func (d *DB) AgentLoginUseAtLimit(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) (bool, error) {
	on, err := agentLoginUseAtLimit(ctx, d.db, member, agent, id)
	if err != nil {
		return false, fmt.Errorf("store: read login use at limit: %w", err)
	}
	return on, nil
}

const clearLoginLimitOptOut = `DELETE FROM agent_login_limit_opt_outs WHERE member_id = ? AND agent = ? AND login_id = ?`

func (d *DB) SetAgentLoginUseAtLimit(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID, on bool) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		current, err := agentLoginUseAtLimit(ctx, tx, member, agent, id)
		if err != nil || current == on {
			return err
		}
		query := clearLoginLimitOptOut
		if !on {
			query = `INSERT INTO agent_login_limit_opt_outs (member_id, agent, login_id) VALUES (?, ?, ?)`
		}
		_, err = tx.ExecContext(ctx, query, member, agent, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: set login use at limit: %w", err)
	}
	return nil
}

func (d *DB) AgentLoginOwner(ctx context.Context, agent string, id domain.LoginID) (domain.MemberID, error) {
	if !id.Added() {
		return "", fmt.Errorf("store: login owner: %w", ErrNotFound)
	}
	var member domain.MemberID
	err := d.db.QueryRowContext(ctx, `SELECT member_id FROM agent_logins WHERE agent = ? AND id = ?`, agent, id).Scan(&member)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: login owner: %w", ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("store: login owner: %w", err)
	}
	return member, nil
}

// mergeLogins lists member's logins of every agent, for a merge plan.
func mergeLogins(ctx context.Context, tx *sql.Tx, member domain.MemberID) ([]domain.AgentLogin, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+agentLoginColumns+` FROM agent_logins WHERE member_id = ? ORDER BY agent, position, id`, member)
	if err != nil {
		return nil, err
	}
	logins, err := collect(rows, scanAgentLogin)
	if err != nil {
		return nil, err
	}
	return derefAll(logins), nil
}

// mergeAgentLogins gives survivor absorbed's added logins, after its own,
// renaming one whose name survivor uses. The merge archives absorbed's
// home, so its default login's row goes.
func mergeAgentLogins(ctx context.Context, tx *sql.Tx, survivor, absorbed domain.MemberID) error {
	agents, err := queryStrings(ctx, tx, `SELECT DISTINCT agent FROM agent_logins WHERE member_id = ? AND id <> ?`, absorbed, domain.DefaultLogin)
	if err != nil {
		return err
	}
	for _, agent := range agents {
		var moved, kept []domain.AgentLogin
		if moved, err = listAgentLogins(ctx, tx, absorbed, agent); err != nil {
			return err
		}
		if kept, err = listAgentLogins(ctx, tx, survivor, agent); err != nil {
			return err
		}
		names := map[string]bool{}
		next := 0
		for _, l := range kept {
			names[l.Name] = true
			next = max(next, l.Position+1)
		}
		if next == 0 {
			var created int64
			if created, err = encodeTime(moved[0].CreatedAt); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO agent_logins (`+agentLoginColumns+`) VALUES (?, ?, ?, ?, 0, 1, ?)`,
				survivor, agent, domain.DefaultLogin, domain.DefaultLogin, created); err != nil {
				return err
			}
			next = 1
		}
		for _, l := range moved {
			if !l.ID.Added() {
				continue
			}
			name := l.Name
			for n := 2; names[name]; n++ {
				suffix := fmt.Sprintf("-%d", n)
				name = l.Name[:min(len(l.Name), domain.MaxLoginNameLen-len(suffix))] + suffix
			}
			names[name] = true
			if _, err = tx.ExecContext(ctx, `UPDATE agent_logins SET member_id = ?, name = ?, position = ? WHERE member_id = ? AND agent = ? AND id = ?`,
				survivor, name, next, absorbed, agent, l.ID); err != nil {
				return err
			}
			next++
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM agent_login_limit_opt_outs WHERE member_id = ? AND login_id = ?`, absorbed, domain.DefaultLogin); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE agent_login_limit_opt_outs SET member_id = ? WHERE member_id = ?`, survivor, absorbed); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM agent_logins WHERE member_id = ?`, absorbed)
	return err
}

// requireRow maps an update or delete that changed nothing to ErrNotFound.
func requireRow(res sql.Result, op string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("store: %s: %w", op, ErrNotFound)
	}
	return nil
}

func (d *DB) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Merges flatten survivor_id, but each absorption inserts a row in the
// merge transaction. Use insertion order even when clocks tie or go back.
func (d *DB) LaterMergedMembers(ctx context.Context, from, owner domain.MemberID) ([]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT absorbed_id FROM member_merges
		WHERE survivor_id = ?2 AND rowid > (SELECT rowid FROM member_merges
			WHERE survivor_id = ?2 AND absorbed_id = ?1)
		ORDER BY rowid`, from, owner)
	if err != nil {
		return nil, fmt.Errorf("store: list later merges: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var members []domain.MemberID
	for rows.Next() {
		var member domain.MemberID
		if err := rows.Scan(&member); err != nil {
			return nil, fmt.Errorf("store: scan later merge: %w", err)
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate later merges: %w", err)
	}
	return members, nil
}
