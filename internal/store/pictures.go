package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Picture is a GitHub picture the server keeps, a member's or a
// repository owner's: the bytes GitHub sent and their sniffed type, their
// sha256 in hex and GitHub's ETag for them, all empty before the first
// one arrived. Hues are a member's picture's candidate hues. FetchedAt is
// when the bytes arrived, CheckedAt when GitHub last gave a definite
// answer, and LastError the last failure, "" after a success.
type Picture struct {
	GitHubID    int64
	SHA256      string
	ContentType string
	Bytes       []byte
	ETag        string
	Hues        []attribution.Candidate
	FetchedAt   time.Time
	CheckedAt   time.Time
	LastError   string
}

// pictureVersion is the SQL of the version the wire carries for the
// picture in the row: the first 12 hex digits of its sha256.
const pictureVersion = "substr(sha256, 1, 12)"

func versionOf(sha string) string { return sha[:min(len(sha), 12)] }

func fromNanos(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return decodeTime(n)
}

// scanPicture reads the picture row holds, ErrNotFound for none; what
// names the picture in other errors.
func scanPicture(row interface{ Scan(...any) error }, what string, extra ...any) (*Picture, error) {
	var (
		p                Picture
		fetched, checked int64
	)
	err := row.Scan(append([]any{&p.GitHubID, &p.SHA256, &p.ContentType, &p.Bytes, &p.ETag, &fetched, &checked, &p.LastError}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", what, err)
	}
	p.FetchedAt, p.CheckedAt = fromNanos(fetched), fromNanos(checked)
	return &p, nil
}

const pictureCols = `github_id, sha256, content_type, bytes, etag, fetched_at, checked_at, last_error`

// MemberPicture is member's picture; ErrNotFound before the server first
// asked GitHub for it.
func (d *DB) MemberPicture(ctx context.Context, member domain.MemberID) (*Picture, error) {
	var hues string
	p, err := scanPicture(d.db.QueryRowContext(ctx, `SELECT `+pictureCols+`, hues FROM member_pictures WHERE member_id = ?`, member),
		"member picture", &hues)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(hues), &p.Hues); err != nil {
		return nil, fmt.Errorf("store: member picture: hues: %w", err)
	}
	return p, nil
}

// OwnerPicture is the picture of GitHub account owner, a lowercase login;
// ErrNotFound before the server first asked GitHub for it.
func (d *DB) OwnerPicture(ctx context.Context, owner string) (*Picture, error) {
	return scanPicture(d.db.QueryRowContext(ctx, `SELECT `+pictureCols+` FROM owner_pictures WHERE owner = ?`, owner), "owner picture")
}

// WorkspaceIcon is the picture of the GitHub account the workspace's icon
// comes from; ErrNotFound when it has none.
func (d *DB) WorkspaceIcon(ctx context.Context, id domain.WorkspaceID) (*Picture, error) {
	return scanPicture(d.db.QueryRowContext(ctx, `SELECT `+pictureCols+` FROM owner_pictures
		WHERE owner = (SELECT icon_owner FROM workspaces WHERE id = ?)`, id), "workspace icon")
}

// DeleteUnusedOwnerPictures deletes the picture of every owner no
// workspace's icon comes from.
func (d *DB) DeleteUnusedOwnerPictures(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM owner_pictures WHERE owner NOT IN (SELECT icon_owner FROM workspaces)`); err != nil {
		return fmt.Errorf("store: delete unused owner pictures: %w", err)
	}
	return nil
}

// StoreOwnerPicture stores p as owner's picture. When its sha256 is new it
// returns, as stored, every workspace whose icon comes from owner.
func (d *DB) StoreOwnerPicture(ctx context.Context, owner string, p *Picture) ([]*domain.Workspace, error) {
	var changed []*domain.Workspace
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT sha256 FROM owner_pictures WHERE owner = ?`, owner).Scan(&old); err != nil &&
			!errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO owner_pictures (owner, `+pictureCols+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, owner, p.GitHubID, p.SHA256, p.ContentType, p.Bytes, p.ETag,
			nanos(p.FetchedAt), nanos(p.CheckedAt), p.LastError); err != nil {
			return err
		}
		if p.SHA256 == old {
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+workspaceCols+` FROM workspaces WHERE icon_owner = ? ORDER BY created_at, rowid`, owner)
		if err != nil {
			return err
		}
		changed, err = collect(rows, scanWorkspace)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: store owner picture: %w", err)
	}
	return changed, nil
}

// StoreMemberPicture stores p as member's picture. When its sha256 is new
// it becomes the member's picture, and a member whose color was drawn gets
// it drawn again from p's hues, on each theme, with every other member's
// held. It returns the member as stored when either changed, else nil.
func (d *DB) StoreMemberPicture(ctx context.Context, member domain.MemberID, p *Picture) (*domain.Member, error) {
	hues, merr := json.Marshal(p.Hues)
	if merr != nil {
		return nil, fmt.Errorf("store: store member picture: %w", merr)
	}
	var changed *domain.Member
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		members, err := listMembers(ctx, tx)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(members, func(m *domain.Member) bool { return m.ID == member })
		if at < 0 {
			return fmt.Errorf("%w: member %s", ErrNotFound, member)
		}
		var old string
		if err = tx.QueryRowContext(ctx, `SELECT sha256 FROM member_pictures WHERE member_id = ?`, member).Scan(&old); err != nil &&
			!errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO member_pictures (member_id, `+pictureCols+`, hues)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, member, p.GitHubID, p.SHA256, p.ContentType, p.Bytes, p.ETag,
			nanos(p.FetchedAt), nanos(p.CheckedAt), p.LastError, string(hues)); err != nil {
			return err
		}
		if p.SHA256 == old {
			return nil
		}
		me := members[at]
		me.Picture = versionOf(p.SHA256)
		if _, err = tx.ExecContext(ctx, `UPDATE members SET picture = ? WHERE id = ?`, me.Picture, member); err != nil {
			return err
		}
		if !me.ColorChosen {
			all, herr := memberHues(ctx, tx)
			if herr != nil {
				return herr
			}
			drawColors(members, func(m *domain.Member, _ attribution.Theme) bool { return m == me }, all)
			if err = storeColors(ctx, tx, me); err != nil {
				return err
			}
		}
		changed = me
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: store member picture: %w", err)
	}
	return changed, nil
}

// memberHues are the candidate hues of every member's picture.
func memberHues(ctx context.Context, q queryer) (map[domain.MemberID][]attribution.Candidate, error) {
	rows, err := q.QueryContext(ctx, `SELECT member_id, hues FROM member_pictures`)
	if err != nil {
		return nil, fmt.Errorf("read picture hues: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MemberID][]attribution.Candidate{}
	for rows.Next() {
		var (
			id   domain.MemberID
			hues string
			c    []attribution.Candidate
		)
		if err = rows.Scan(&id, &hues); err != nil {
			return nil, fmt.Errorf("read picture hues: %w", err)
		}
		if err = json.Unmarshal([]byte(hues), &c); err != nil {
			return nil, fmt.Errorf("read picture hues of member %s: %w", id, err)
		}
		out[id] = c
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read picture hues: %w", err)
	}
	return out, nil
}

// MemberGitHubIDs is the numeric GitHub user id of every member who signs
// in with GitHub: the account their picture came from while it stays
// theirs, else the one they bound first. A subject that is not a numeric
// id names no GitHub account.
func (d *DB) MemberGitHubIDs(ctx context.Context) (map[domain.MemberID]int64, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT i.member_id, i.subject FROM member_identities i
		LEFT JOIN member_pictures p ON p.member_id = i.member_id
		WHERE i.provider = ?
		ORDER BY i.subject = CAST(p.github_id AS TEXT) DESC, i.created_at, i.subject`, edgeproto.ProviderGitHub)
	if err != nil {
		return nil, fmt.Errorf("store: member github ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MemberID]int64{}
	for rows.Next() {
		var (
			member  domain.MemberID
			subject string
		)
		if err = rows.Scan(&member, &subject); err != nil {
			return nil, fmt.Errorf("store: member github ids: %w", err)
		}
		id, perr := strconv.ParseInt(subject, 10, 64)
		if _, seen := out[member]; seen || perr != nil || id <= 0 || strconv.FormatInt(id, 10) != subject {
			continue
		}
		out[member] = id
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: member github ids: %w", err)
	}
	return out, nil
}

// SetWorkspaceIconOwner makes the picture of owner, a lowercase GitHub
// login or "" for none, the workspace's icon. It returns the workspace as
// stored when its icon changed, else nil.
func (d *DB) SetWorkspaceIconOwner(ctx context.Context, id domain.WorkspaceID, owner string) (*domain.Workspace, error) {
	var changed *domain.Workspace
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		get := func() (*domain.Workspace, error) {
			return scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceCols+` FROM workspaces WHERE id = ?`, id))
		}
		was, err := get()
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: workspace %s", ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE workspaces SET icon_owner = ? WHERE id = ?`, owner, id); err != nil {
			return err
		}
		now, err := get()
		if err == nil && now.Icon != was.Icon {
			changed = now
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: set workspace icon owner: %w", err)
	}
	return changed, nil
}
