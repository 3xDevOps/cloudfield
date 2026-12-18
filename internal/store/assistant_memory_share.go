package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

// A checked share records the owner's version selection in the version row.
// The entry and its public history use the ordinary shareable setting.
const (
	changeShareSelected = "share_selected"
	peerShareEligible   = `m.kind <> 'rule' AND EXISTS (
		SELECT 1 FROM assistant_memory_versions v JOIN member_devices d ON d.id = v.device
		WHERE v.entry_id = m.id AND v.version = m.version AND d.member_id = m.member_id
		AND v.change = 'share' AND v.changed_by = 'person' AND v.share = 'shareable' AND v.share_selected = 1
		AND v.workspace_id = m.workspace_id AND v.body = m.body
	)`
)

// errShareUnreached refuses shareable for a workspace its owner no longer
// reaches.
var errShareUnreached = &memstore.ShareRefusal{Reason: "this entry is scoped to a workspace you no longer reach, so it cannot be shared"}

func memberReachesTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	m := &domain.Member{ID: member}
	if err := tx.QueryRowContext(ctx, `SELECT role FROM members WHERE id = ?`, member).Scan(&m.Role); err != nil {
		return false, err
	}
	access, err := memberWorkspaces(ctx, tx, member)
	if err != nil {
		return false, err
	}
	m.Access = access
	return permissions.ActorOf(m).Reaches(ws), nil
}

// ReachedWorkspaces are the workspaces member reaches now, by the same
// check as every scope check, sorted.
func (d *DB) ReachedWorkspaces(ctx context.Context, member domain.MemberID) ([]domain.WorkspaceID, error) {
	m, err := d.GetMember(ctx, member)
	if err != nil {
		return nil, err
	}
	all, err := d.ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	actor := permissions.ActorOf(m)
	var out []domain.WorkspaceID
	for _, w := range all {
		if actor.Reaches(w.ID) {
			out = append(out, w.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

type teamShareDeadlineKey struct{}

// WithTeamShareDeadline bounds the version selection for future Team
// lookups without cancelling a personal memory write while Team is off.
func WithTeamShareDeadline(ctx context.Context, until time.Time) context.Context {
	return context.WithValue(ctx, teamShareDeadlineKey{}, until)
}

// SetMemoryShare sets the person's share of an entry to mine or
// shareable. Shareable is refused for an entry NeverShareable names and
// for a workspace the owner does not reach now.
func (d *DB) SetMemoryShare(ctx context.Context, member domain.MemberID, id string, share memstore.Share, expectVersion int, device string) (memstore.Entry, error) {
	if d.memory.team.Load() && share == memstore.ShareShareable && expectVersion < 1 {
		return memstore.Entry{}, entryStale(id)
	}
	_, cur, err := d.changeMemoryEntry(ctx, member, id, expectVersion, d.memoryShareChange(ctx, member, share, device), memstore.ByPerson, device)
	return cur, err
}

func (d *DB) memoryShareChange(ctx context.Context, member domain.MemberID, share memstore.Share, device string) func(*sql.Tx, memstore.Entry) (memstore.Entry, string, error) {
	return func(tx *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
		switch share {
		case memstore.ShareMine:
			if e.Kind == memstore.KindPrivate {
				return e, "", memstore.NeverShareable(e)
			}
			e.Share = share
			return e, memstore.ChangeUnshare, nil
		case memstore.ShareShareable:
			if err := memstore.NeverShareable(e); err != nil {
				return e, "", err
			}
			team := d.memory.team.Load()
			if team && e.Kind == memstore.KindRule {
				return e, "", &memstore.ShareRefusal{Reason: "rules stay personal"}
			}
			var approved bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM member_devices
				WHERE id = ? AND member_id = ? AND status = 'approved')`, device, member).Scan(&approved); err != nil {
				return e, "", fmt.Errorf("store: check sharing device: %w", err)
			}
			if team && !approved {
				return e, "", memstore.ErrNoDevice
			}
			ok, err := memberReachesTx(ctx, tx, member, e.WorkspaceID)
			if err != nil {
				return e, "", fmt.Errorf("store: share memory entry: %w", err)
			}
			if !ok {
				return e, "", errShareUnreached
			}
			e.Share = share
			if !approved {
				return e, memstore.ChangeShare, nil
			}
			return e, changeShareSelected, nil
		}
		return e, "", &memstore.ShareRefusal{Reason: "share must be mine or shareable"}
	}
}

// SharedMemoryEntries returns owner's active, shareable entries scoped to
// ws, only while owner still reaches ws.
func (d *DB) SharedMemoryEntries(ctx context.Context, owner domain.MemberID, ws domain.WorkspaceID, q memstore.SharedQuery) ([]memstore.Entry, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("store: shared memory: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	limit := q.Limit
	if limit <= 0 || limit > memoryPageSize {
		limit = memoryPageSize
	}
	return sharedMemoryEntriesTx(ctx, tx, owner, ws, memstore.Audience{Kind: memstore.AudienceKindTeammate}, limit, "")
}

func sharedMemoryEntriesTx(ctx context.Context, tx *sql.Tx, owner domain.MemberID, ws domain.WorkspaceID, audience memstore.Audience, limit int, filter string, args ...any) ([]memstore.Entry, error) {
	if audience.Kind != memstore.AudienceKindTeammate {
		return nil, memstore.ErrNoAudience
	}
	ok, err := memberReachesTx(ctx, tx, owner, ws)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !ok) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: shared memory: %w", err)
	}
	args = append([]any{owner, ws}, args...)
	rows, err := tx.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory m
		WHERE m.member_id = ? AND m.workspace_id = ? AND m.share = 'shareable' AND m.state = 'active'
		AND m.touched_private = 0 AND m.person_only = 0 AND m.kind <> 'private' `+filter+`
		ORDER BY m.updated_at DESC, m.id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: shared memory: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Entry
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("store: shared memory: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// unshareLeftWorkspaceTx runs in a grant revoke's transaction, whatever
// the switch: member's shareable entries scoped to ws become mine, and no
// other row changes.
func unshareLeftWorkspaceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID) error {
	if _, err := tx.ExecContext(ctx, `UPDATE assistant_memory SET share = 'mine'
		WHERE member_id = ? AND workspace_id = ? AND share = 'shareable'`, member, ws); err != nil {
		return fmt.Errorf("store: unshare memory: %w", err)
	}
	return nil
}
