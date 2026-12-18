package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func (s PeerPolicyStore) fyiEnabled() bool {
	return s.DB.memory.team.Load() && s.DB.AssistantMemoryOn()
}

func (s PeerPolicyStore) fyiPolicy(ctx context.Context, tx *sql.Tx, b peer.Binding, r peer.Request) error {
	decision, err := s.Decide(ctx, tx, b, r)
	if err != nil {
		return err
	}
	if !s.fyiEnabled() || decision.Kind != "fyi" {
		return peer.ErrUnavailable
	}
	if r.Subject.Run != "" {
		_, err = peerSubjectReach(ctx, tx, b, r)
		return err
	}
	return nil
}

// SendFYI requires the listener to authorize the current turn, subject and
// words. The sender gets the same outcome regardless of delivery.
func (s PeerPolicyStore) SendFYI(ctx context.Context, b peer.Binding, r peer.Request, authorize PeerCheck) (PeerReceipt, error) {
	unavailable := PeerReceipt{State: "unavailable"}
	if !s.fyiEnabled() || authorize == nil {
		return unavailable, nil
	}
	if r.Kind != "fyi" {
		return PeerReceipt{}, peer.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	refused := errors.New("store: team turn unavailable")
	db := PeerStore{DB: s.DB, Now: s.Now, Check: func(ctx context.Context, tx *sql.Tx, caller peer.Binding, p peer.Record, a, owner permissions.Actor, reads []peer.Read) error {
		if err := authorize(ctx, tx, caller, p, a, owner, reads); err != nil {
			if errors.Is(err, peer.ErrUnavailable) {
				return refused
			}
			return err
		}
		if err := s.fyiPolicy(ctx, tx, caller, p.Request); err != nil {
			if errors.Is(err, peer.ErrUnavailable) {
				return peer.ErrUnavailable
			}
			return refused
		}
		return nil
	}}
	_, _, err := db.reserve(ctx, b, r, authorize)
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, refused) || errors.Is(err, peer.ErrUnavailable) {
		return unavailable, nil
	}
	return unavailable, err
}

const openFYI = `to_member=? AND kind='fyi' AND effective_kind='fyi' AND state='pending'
	AND recipient_visible=1 AND revoked=0 AND delivery_stopped=0 AND expires_at>?
	AND EXISTS (SELECT 1 FROM audit WHERE target=peer_request.id AND member_id='' AND method='assistant.peer.fyi.delivery' AND pending=1)`

func (s PeerPolicyStore) CountFYI(ctx context.Context, member domain.MemberID) (int, error) {
	if !s.fyiEnabled() || member == "" {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if uses, err := s.DB.UsesAssistant(ctx, member); err != nil || !uses {
		return 0, err
	}
	var deadlines []int64
	err := (PeerStore{DB: s.DB}).inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT from_member,origin,workspace_id,subject,topic_tag,idempotency_key,expires_at
			FROM peer_request WHERE `+openFYI, member, s.Now().UnixNano())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var sender peer.Binding
			var subject []byte
			var expires int64
			r := peer.Request{To: member, Kind: "fyi"}
			if err := rows.Scan(&sender.Member, &sender.Turn, &r.Workspace, &subject, &r.Topic, &r.Key, &expires); err != nil {
				return err
			}
			if err := json.Unmarshal(subject, &r.Subject); err != nil {
				return err
			}
			if err := s.fyiPolicy(ctx, tx, sender, r); errors.Is(err, peer.ErrUnavailable) {
				continue
			} else if err != nil {
				return err
			}
			deadlines = append(deadlines, expires)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, fmt.Errorf("store: count peer FYIs: %w", err)
	}
	now, count := s.Now().UnixNano(), 0
	for _, expires := range deadlines {
		if now < expires {
			count++
		}
	}
	return count, nil
}

// FYIReadCheck authorizes the recipient's current turn and subject reach
// before any team text can leave the transaction.
type FYIReadCheck func(context.Context, *sql.Tx, peer.Binding, domain.WorkspaceID, peer.Subject) error

func (s PeerPolicyStore) ReadFYI(ctx context.Context, b peer.Binding, id string, authorize FYIReadCheck) (peer.FYI, error) {
	if !s.fyiEnabled() || authorize == nil || b.Member == "" || b.Turn == "" || id == "" {
		return peer.FYI{}, peer.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var note peer.FYI
	err := (PeerStore{DB: s.DB}).inTx(ctx, func(tx *sql.Tx) error {
		p, err := scanPeer(tx.QueryRowContext(ctx, "SELECT "+peerColumns+" FROM peer_request WHERE id=? AND "+openFYI, id, b.Member, s.Now().UnixNano()))
		if err != nil {
			return err
		}
		if err = s.fyiPolicy(ctx, tx, p.Binding, p.Request); err != nil {
			return err
		}
		if err = authorize(ctx, tx, b, p.Request.Workspace, p.Request.Subject); err != nil {
			return err
		}
		if err = s.fyiPolicy(ctx, tx, p.Binding, p.Request); err != nil {
			return err
		}
		now := s.Now().UTC()
		// A consumed FYI has no answer for the sender.
		err = tx.QueryRowContext(ctx, `UPDATE peer_request SET state='unavailable',closed_at=?,expires_at=NULL
			WHERE id=? AND `+openFYI+" RETURNING workspace_id,topic_tag,note", now.UnixNano(), id, b.Member, now.UnixNano()).Scan(&note.Workspace, &note.Topic, &note.Note)
		if err != nil {
			return err
		}
		return finishFYIAudit(ctx, tx, &AuditEntry{Member: b.Member, Method: "assistant.peer.fyi.read", Via: "assistant",
			Target: id, At: now, Approval: b.Approval, CardID: b.CardID})
	})
	if ctx.Err() != nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, peer.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
		return peer.FYI{}, peer.ErrUnavailable
	}
	if err != nil {
		return peer.FYI{}, fmt.Errorf("store: read peer FYI: %w", err)
	}
	return note, nil
}

func finishFYIAudit(ctx context.Context, tx *sql.Tx, e *AuditEntry) error {
	at, err := encodeTime(e.At)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE audit SET ts=?,member_id=?,via=?,method=?,approval=?,card_id=?,pending=0
		WHERE target=? AND member_id='' AND method='assistant.peer.fyi.delivery' AND pending=1`,
		at, e.Member, e.Via, e.Method, e.Approval, e.CardID, e.Target)
	if err != nil {
		return fmt.Errorf("store: record FYI outcome: %w", err)
	}
	if e.Member == "" {
		return nil
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return peer.ErrUnavailable
	}
	return trimAudit(ctx, tx, e)
}
