package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

type PeerPolicyStore struct {
	DB  *DB
	Now func() time.Time
	// SignedIn checks the server's current sign-in state without contacting an agent.
	SignedIn func(context.Context, *sql.Tx, domain.MemberID) (bool, error)
}

func (s PeerPolicyStore) device(ctx context.Context, d peer.Device, ws domain.WorkspaceID, op func(*sql.Tx, permissions.Actor) error) error {
	err := (PeerStore{DB: s.DB}).inTx(ctx, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM member_devices
			WHERE id=? AND member_id=? AND status=?)`, d.ID, d.Member, domain.DeviceApproved).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return peer.ErrUnavailable
		}
		a, err := peerActor(ctx, tx, d.Member, ws)
		if err != nil {
			return err
		}
		if err = op(tx, a); err != nil {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return peer.ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: team policy: %w", err)
	}
	return nil
}

func peerMemberPolicy(ctx context.Context, tx *sql.Tx, member domain.MemberID, ws domain.WorkspaceID) (peer.MemberPolicy, error) {
	var p peer.MemberPolicy
	var at int64
	err := tx.QueryRowContext(ctx, `SELECT mode,responder,revision,enrolled_at FROM peer_member_policy
		WHERE member_id=? AND workspace_id=?`, member, ws).Scan(&p.Mode, &p.Responder, &p.Revision, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return peer.MemberPolicy{}, nil
	}
	if err != nil {
		return peer.MemberPolicy{}, err
	}
	p.EnrolledAt = decodeTime(at)
	return p, nil
}

func peerWorkspacePolicy(ctx context.Context, tx *sql.Tx, ws domain.WorkspaceID) (peer.WorkspacePolicy, error) {
	var p peer.WorkspacePolicy
	err := tx.QueryRowContext(ctx, "SELECT enabled,revision FROM peer_workspace_policy WHERE workspace_id=?", ws).Scan(&p.Enabled, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return peer.WorkspacePolicy{Enabled: true}, nil
	}
	return p, err
}

func peerMutePolicy(ctx context.Context, tx *sql.Tx, recipient, asker domain.MemberID) (peer.MutePolicy, error) {
	var p peer.MutePolicy
	err := tx.QueryRowContext(ctx, "SELECT muted,revision FROM peer_mute WHERE recipient=? AND asker=?", recipient, asker).Scan(&p.Muted, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return peer.MutePolicy{}, nil
	}
	return p, err
}

func (s PeerPolicyStore) Member(ctx context.Context, d peer.Device, ws domain.WorkspaceID) (peer.MemberPolicy, error) {
	var p peer.MemberPolicy
	err := s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		var err error
		p, err = peerMemberPolicy(ctx, tx, d.Member, ws)
		return err
	})
	return p, err
}

func (s PeerPolicyStore) Workspace(ctx context.Context, d peer.Device, ws domain.WorkspaceID) (peer.WorkspacePolicy, error) {
	var p peer.WorkspacePolicy
	err := s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		var err error
		p, err = peerWorkspacePolicy(ctx, tx, ws)
		return err
	})
	return p, err
}

func peerMuteScope(ctx context.Context, tx *sql.Tx, d peer.Device, ws domain.WorkspaceID, target domain.MemberID) error {
	if target == d.Member {
		return peer.ErrInvalid
	}
	p, err := peerMemberPolicy(ctx, tx, d.Member, ws)
	if err != nil {
		return err
	}
	if p.Revision == 0 {
		return peer.ErrUnavailable
	}
	_, err = peerActor(ctx, tx, target, ws)
	return err
}

func (s PeerPolicyStore) Mute(ctx context.Context, d peer.Device, ws domain.WorkspaceID, target domain.MemberID) (peer.MutePolicy, error) {
	var p peer.MutePolicy
	err := s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		if err := peerMuteScope(ctx, tx, d, ws, target); err != nil {
			return err
		}
		var err error
		p, err = peerMutePolicy(ctx, tx, d.Member, target)
		return err
	})
	return p, err
}

func (s PeerPolicyStore) ready(ctx context.Context, tx *sql.Tx, member domain.MemberID, explicit bool) error {
	var off bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM assistant_settings WHERE member_id=? AND assistant_off)", member).Scan(&off); err != nil {
		return err
	}
	if off && !explicit || s.SignedIn == nil {
		return peer.ErrUnavailable
	}
	ok, err := s.SignedIn(ctx, tx, member)
	if err != nil {
		return err
	}
	if !ok {
		return peer.ErrUnavailable
	}
	return nil
}

// Decide applies personal and workspace policy. The authenticated caller
// separately enforces the release switches and turn context.
func (s PeerPolicyStore) Decide(ctx context.Context, tx *sql.Tx, b peer.Binding, r peer.Request) (peer.Decision, error) {
	var none peer.Decision
	if _, _, err := PeerActors(ctx, tx, b, r); err != nil {
		return none, err
	}
	ws, err := peerWorkspacePolicy(ctx, tx, r.Workspace)
	if err != nil {
		return none, err
	}
	if !ws.Enabled {
		return none, peer.ErrUnavailable
	}
	mute, err := peerMutePolicy(ctx, tx, r.To, b.Member)
	if err != nil {
		return none, err
	}
	if mute.Muted {
		return none, peer.ErrUnavailable
	}
	var recipient peer.MemberPolicy
	for _, member := range []domain.MemberID{b.Member, r.To} {
		p, err := peerMemberPolicy(ctx, tx, member, r.Workspace)
		if err != nil {
			return none, err
		}
		if p.Revision == 0 || p.Mode == "off" {
			return none, peer.ErrUnavailable
		}
		paused, err := getPause(ctx, tx, member)
		if err != nil {
			return none, err
		}
		if paused != nil {
			return none, peer.ErrUnavailable
		}
		if member == r.To {
			recipient = p
		}
	}
	if err := s.ready(ctx, tx, b.Member, false); err != nil {
		return none, err
	}
	if err := s.ready(ctx, tx, r.To, r.Kind == "ask_person"); err != nil {
		return none, err
	}
	if recipient.Mode == "ask" {
		return peer.Decision{Kind: "ask_person"}, nil
	}
	model := r.Kind == "why" || r.Kind == "prefers" || r.Kind == "doing"
	return peer.Decision{Kind: r.Kind, Responder: model && recipient.Responder}, nil
}

func (s PeerPolicyStore) audit(ctx context.Context, tx *sql.Tx, d peer.Device, op string) error {
	return addAudit(ctx, tx, &AuditEntry{At: s.Now(), Member: d.Member, Via: "device", Method: "assistant.peer." + op})
}

// Enroll is called only for a personal setup choice. Repeating setup
// preserves the member's existing settings.
func (s PeerPolicyStore) Enroll(ctx context.Context, d peer.Device, ws domain.WorkspaceID) error {
	return s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		if err := s.ready(ctx, tx, d.Member, false); err != nil {
			return err
		}
		now, err := encodeTime(s.Now())
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO peer_member_policy(member_id,workspace_id,enrolled_at,mode,responder,revision)
			VALUES(?,?,?,'automatic',0,1) ON CONFLICT(member_id,workspace_id) DO NOTHING`, d.Member, ws, now)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		return s.audit(ctx, tx, d, "enroll")
	})
}

func (s PeerPolicyStore) SetMember(ctx context.Context, d peer.Device, ws domain.WorkspaceID, rev int64, mode string, responder bool) error {
	if mode != "automatic" && (responder || mode != "ask" && mode != "off") {
		return peer.ErrInvalid
	}
	return s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		p, err := peerMemberPolicy(ctx, tx, d.Member, ws)
		if err != nil {
			return err
		}
		if p.Revision == 0 {
			return peer.ErrUnavailable
		}
		if rev != p.Revision {
			return peer.ErrConflict
		}
		if responder && !p.Responder {
			if err = s.ready(ctx, tx, d.Member, false); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE peer_member_policy SET mode=?,responder=?,revision=revision+1
			WHERE member_id=? AND workspace_id=?`, mode, responder, d.Member, ws)
		if err != nil {
			return err
		}
		switch {
		case mode == "off":
			err = s.stopDelivery(ctx, tx, "workspace_id=? AND ? IN (from_member,to_member)", ws, d.Member)
		case mode == "ask" && p.Mode == "automatic":
			err = s.stopDelivery(ctx, tx, "workspace_id=? AND to_member=? AND effective_kind<>'ask_person'", ws, d.Member)
		case p.Responder && !responder:
			err = s.stopDelivery(ctx, tx, `workspace_id=? AND to_member=? AND
				(answered_by='responder' OR (state='pending' AND effective_kind IN ('why','prefers','doing')))`, ws, d.Member)
		}
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, d, "member")
	})
}

func (s PeerPolicyStore) SetWorkspace(ctx context.Context, d peer.Device, ws domain.WorkspaceID, rev int64, enabled bool) error {
	return s.device(ctx, d, ws, func(tx *sql.Tx, a permissions.Actor) error {
		if err := permissions.Check(permissions.WorkspaceAdmin, a, permissions.Target{Workspace: ws}); err != nil {
			return peer.ErrUnavailable
		}
		p, err := peerWorkspacePolicy(ctx, tx, ws)
		if err != nil {
			return err
		}
		if rev != p.Revision {
			return peer.ErrConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO peer_workspace_policy(workspace_id,enabled,revision)
			VALUES(?,?,1) ON CONFLICT(workspace_id) DO UPDATE SET enabled=excluded.enabled,revision=revision+1`, ws, enabled)
		if err != nil {
			return err
		}
		if !enabled {
			if err = s.stopDelivery(ctx, tx, "workspace_id=?", ws); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, d, "workspace")
	})
}

func (s PeerPolicyStore) SetMute(ctx context.Context, d peer.Device, ws domain.WorkspaceID, target domain.MemberID, rev int64, muted bool) error {
	return s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		if err := peerMuteScope(ctx, tx, d, ws, target); err != nil {
			return err
		}
		p, err := peerMutePolicy(ctx, tx, d.Member, target)
		if err != nil {
			return err
		}
		if rev != p.Revision {
			return peer.ErrConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO peer_mute(recipient,asker,muted,revision)
			VALUES(?,?,?,1) ON CONFLICT(recipient,asker) DO UPDATE SET muted=excluded.muted,revision=revision+1`, d.Member, target, muted)
		if err != nil {
			return err
		}
		if muted {
			if err = s.stopDelivery(ctx, tx, "to_member=? AND from_member=?", d.Member, target); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, d, "mute")
	})
}

// Stopping delivery is permanent for these request IDs. Source revocation
// separately erases evidence from the participants' history.
func (s PeerPolicyStore) stopDelivery(ctx context.Context, tx *sql.Tx, scope string, args ...any) error {
	if _, err := tx.ExecContext(ctx, `UPDATE peer_request SET delivery_stopped=1
		WHERE (state IN ('answered','person_answered') OR (state='unavailable' AND suggestion_disposition IS NOT NULL))
		AND delivery_stopped=0 AND `+scope, args...); err != nil {
		return err
	}
	at := s.Now()
	rows, err := tx.QueryContext(ctx, `UPDATE peer_request SET state='unavailable',closed_at=?,expires_at=NULL,delivery_stopped=1
		WHERE state IN ('pending','passed_to_person') AND `+scope+" RETURNING id,from_member,effective_kind", append([]any{at.UnixNano()}, args...)...)
	if err != nil {
		return err
	}
	closed, err := collect(rows, func(row interface{ Scan(...any) error }) (*peer.Record, error) {
		p := &peer.Record{State: "unavailable"}
		return p, row.Scan(&p.ID, &p.Binding.Member, &p.EffectiveKind)
	})
	if err != nil {
		return err
	}
	for _, p := range closed {
		if err = peerAudit(ctx, tx, *p, at); err != nil {
			return err
		}
	}
	return nil
}
