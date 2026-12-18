package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

const peerRetention = 30 * 24 * time.Hour

// PeerCheck verifies participation, server policy and the supplied evidence
// in the caller's transaction. The current binding can differ from the
// request's origin on replay. A denial returns peer.ErrUnavailable.
type PeerCheck func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error

type PeerStore struct {
	DB    *DB
	Now   func() time.Time
	Check PeerCheck
}

// SQLite can wait for a writer inside BEGIN IMMEDIATE past context
// cancellation. Limit that wait on the checked-out connection only.
func (s PeerStore) inTx(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return s.DB.inTx(ctx, fn)
	}
	conn, err := s.DB.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var prior int64
	if err = conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&prior); err != nil {
		return err
	}
	wait := min(prior, max(0, time.Until(deadline).Milliseconds()), 50)
	defer func() {
		if _, resetErr := conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("PRAGMA busy_timeout=%d", prior)); resetErr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, fmt.Errorf("restore busy timeout: %w", resetErr))
		}
	}()
	if _, err = conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d", wait)); err != nil {
		return err
	}
	// Retry only acquisition. The transaction body must run at most once.
	tx, err := conn.BeginTx(ctx, nil)
	for isBusy(err) {
		if wait == 0 || ctx.Err() != nil || !time.Now().Before(deadline) {
			return peer.ErrUnavailable
		}
		tx, err = conn.BeginTx(ctx, nil)
	}
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type PeerReceipt struct {
	ID, State, AnsweredBy string
	ExpiresAt             *time.Time
	Answer                *peer.Answer
}

// PeerActors resolves both sides in the same snapshot as their work.
func PeerActors(ctx context.Context, tx *sql.Tx, b peer.Binding, r peer.Request) (permissions.Actor, permissions.Actor, error) {
	if err := r.Validate(b); err != nil {
		return permissions.Actor{}, permissions.Actor{}, err
	}
	a, err := peerActor(ctx, tx, b.Member, r.Workspace)
	if err != nil {
		return permissions.Actor{}, permissions.Actor{}, err
	}
	owner, err := peerActor(ctx, tx, r.To, r.Workspace)
	return a, owner, err
}

func peerActor(ctx context.Context, tx *sql.Tx, id domain.MemberID, ws domain.WorkspaceID) (permissions.Actor, error) {
	actor := permissions.Actor{ID: id}
	err := tx.QueryRowContext(ctx, `SELECT role FROM members WHERE id=? AND pending=0 AND merged_into=''
		AND EXISTS (SELECT 1 FROM workspaces WHERE id=?)`, id, ws).Scan(&actor.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return permissions.Actor{}, peer.ErrUnavailable
	}
	if err != nil {
		return permissions.Actor{}, err
	}
	if actor.Access, err = memberWorkspaces(ctx, tx, id); err != nil {
		return permissions.Actor{}, err
	}
	if role, ok := actor.RoleIn(ws); !ok || role != domain.RoleAdmin && role != domain.RoleCollaborator {
		return permissions.Actor{}, peer.ErrUnavailable
	}
	return actor, nil
}

type peerRow struct {
	peer.Record
	hash                     []byte
	revoked, deliveryStopped bool
}

const peerColumns = `id, from_member, origin, approval, card_id, workspace_id, to_member, kind, subject,
	topic_tag, note, idempotency_key, payload_hash, state, answered_by, effective_kind, COALESCE(reuse_of,''),
	recipient_visible, created_at, closed_at, expires_at, revoked, delivery_stopped`

func scanPeer(row *sql.Row) (peerRow, error) {
	var p peerRow
	var subject string
	var created int64
	var closed, expires *int64
	b, r := &p.Binding, &p.Request
	if err := row.Scan(&p.ID, &b.Member, &b.Turn, &b.Approval, &b.CardID, &r.Workspace, &r.To, &r.Kind, &subject,
		&r.Topic, &r.Note, &r.Key, &p.hash, &p.State, &p.AnsweredBy, &p.EffectiveKind, &p.ReuseOf,
		&p.RecipientVisible, &created, &closed, &expires, &p.revoked, &p.deliveryStopped); err != nil {
		return peerRow{}, err
	}
	if err := json.Unmarshal([]byte(subject), &r.Subject); err != nil {
		return peerRow{}, err
	}
	p.CreatedAt, p.ClosedAt, p.ExpiresAt = decodeTime(created), decodeTimePtr(closed), decodeTimePtr(expires)
	return p, nil
}

func peerByID(ctx context.Context, tx *sql.Tx, b peer.Binding, id string, now time.Time) (peerRow, error) {
	if b.Member == "" || b.Turn == "" || id == "" {
		return peerRow{}, peer.ErrInvalid
	}
	p, err := scanPeer(tx.QueryRowContext(ctx, "SELECT "+peerColumns+" FROM peer_request WHERE id=? AND from_member=?", id, b.Member))
	if errors.Is(err, sql.ErrNoRows) || err == nil && !now.Before(p.CreatedAt.Add(peerRetention)) {
		return peerRow{}, peer.ErrUnavailable
	}
	return p, err
}

func peerAudit(ctx context.Context, tx *sql.Tx, p peer.Record, at time.Time) error {
	entry := &AuditEntry{Member: p.Binding.Member, Method: "assistant.peer." + p.State, Via: "server", Target: p.ID, At: at}
	// Only the attempt belongs in the sender's personal FYI audit.
	if p.EffectiveKind == "fyi" {
		entry.Method = "assistant.peer.fyi." + p.State
		if p.State == "unavailable" {
			entry.Member = ""
			return finishFYIAudit(ctx, tx, entry)
		}
		// Each FYI reserves both sequence numbers on admission. Personal
		// audit pagination then follows attempts regardless of delivery.
		if err := addAudit(ctx, tx, &AuditEntry{Method: "assistant.peer.fyi.delivery", Via: "server", Target: p.ID, At: at, Pending: true}); err != nil {
			return err
		}
	}
	if p.State == "pending" {
		entry.Via = "assistant"
		entry.Approval, entry.CardID = p.Binding.Approval, p.Binding.CardID
	}
	return addAudit(ctx, tx, entry)
}

// Reserve returns true only to the caller that should perform the work.
func (s PeerStore) Reserve(ctx context.Context, b peer.Binding, r peer.Request) (PeerReceipt, bool, error) {
	return s.reserve(ctx, b, r, nil)
}

func (s PeerStore) reserve(ctx context.Context, b peer.Binding, r peer.Request, authorizeMiss PeerCheck) (PeerReceipt, bool, error) {
	if err := r.Validate(b); err != nil {
		return PeerReceipt{}, false, err
	}
	if s.Check == nil || r.Kind == "fyi" && authorizeMiss == nil {
		return PeerReceipt{}, false, peer.ErrInvalid
	}
	var receipt PeerReceipt
	var fresh bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now().UTC()
		h := r.Hash()
		prior, err := scanPeer(tx.QueryRowContext(ctx, "SELECT "+peerColumns+" FROM peer_request WHERE from_member=? AND idempotency_key=?", b.Member, r.Key))
		if err == nil {
			match := bytes.Equal(prior.hash, h[:])
			if authorizeMiss != nil {
				a, owner, actorErr := PeerActors(ctx, tx, b, r)
				if actorErr != nil && (a.ID == "" || !errors.Is(actorErr, peer.ErrUnavailable)) {
					return actorErr
				}
				p := peer.Record{Binding: b, Request: r, EffectiveKind: r.Kind}
				if r.Kind == "fyi" && match && actorErr == nil {
					return s.Check(ctx, tx, b, p, a, owner, nil)
				}
				if r.Kind != "fyi" && match {
					p = prior.Record
				}
				if authErr := authorizeMiss(ctx, tx, b, p, a, owner, nil); authErr != nil || r.Kind == "fyi" && match {
					return authErr
				}
			}
			if !match {
				return peer.ErrConflict
			}
			receipt, err = s.receipt(ctx, tx, b, prior, now)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		id, err := newID("prq")
		if err != nil {
			return err
		}
		deadline := now.Add(5 * time.Second)
		switch r.Kind {
		case "working_on", "owner_of", "status", "may_i":
			deadline = now.Add(2 * time.Second)
		case "fyi":
			deadline = now.Add(24 * time.Hour)
		}
		p := peer.Record{ID: id, Binding: b, Request: r, EffectiveKind: r.Kind, State: "pending", CreatedAt: now, ExpiresAt: &deadline}
		a, owner, policyErr := PeerActors(ctx, tx, b, r)
		if policyErr != nil && a.ID == "" {
			return policyErr
		}
		if policyErr == nil {
			policyErr = s.Check(ctx, tx, b, p, a, owner, nil)
		} else if authorizeMiss != nil && errors.Is(policyErr, peer.ErrUnavailable) {
			// An absent recipient still costs the sender a lookup. Verify the
			// turn before recording that miss, with no recipient authority.
			if err = authorizeMiss(ctx, tx, b, p, a, owner, nil); err != nil {
				return err
			}
		}
		if policyErr != nil && !errors.Is(policyErr, peer.ErrUnavailable) {
			return policyErr
		}
		source, err := peer.Check(ctx, tx, b, r, p.EffectiveKind, now)
		if errors.Is(err, peer.ErrFYIOpen) {
			policyErr = peer.ErrUnavailable
		} else if err != nil {
			return err
		}
		subject, err := json.Marshal(r.Subject)
		if err != nil {
			return err
		}
		created, err := encodeTime(now)
		if err != nil {
			return err
		}
		expires, err := encodeTime(deadline)
		if err != nil {
			return err
		}
		p.RecipientVisible = r.Kind == "fyi" && policyErr == nil
		_, err = tx.ExecContext(ctx, `INSERT INTO peer_request
			(id,from_member,origin,approval,card_id,workspace_id,to_member,kind,effective_kind,subject,
			 topic_tag,note,idempotency_key,payload_hash,state,created_at,expires_at,recipient_visible)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.ID, b.Member, b.Turn, b.Approval, b.CardID, r.Workspace, r.To, r.Kind, p.EffectiveKind, string(subject),
			r.Topic, r.Note, r.Key, h[:], p.State, created, expires, p.RecipientVisible)
		if err != nil {
			return err
		}
		if p.RecipientVisible && r.Subject.Run != "" {
			read := peer.Read{Method: "run.get", Target: string(r.Subject.Run), AsMember: b.Member, At: now}
			if err = savePeerReads(ctx, tx, p, []peer.Read{read}, now); err != nil {
				return err
			}
		}
		if err = peerAudit(ctx, tx, p, now); err != nil {
			return err
		}
		if policyErr != nil {
			receipt = PeerReceipt{ID: id, State: "unavailable"}
			return closePeer(ctx, tx, p, now, false)
		}
		if source != "" {
			original, err := peerByID(ctx, tx, b, source, now)
			if err != nil {
				return err
			}
			replay, err := s.receipt(ctx, tx, b, original, now)
			if err != nil {
				return err
			}
			now = s.Now().UTC()
			if replay.Answer == nil || !now.Before(deadline) || !now.Before(replay.Answer.ObservedAt.Add(peer.ReuseWindow)) {
				receipt = PeerReceipt{ID: id, State: "unavailable"}
				return closePeer(ctx, tx, p, now, false)
			}
			p.ReuseOf, p.AnsweredBy = source, replay.AnsweredBy
			if err := closePeer(ctx, tx, p, now, true); err != nil {
				return err
			}
			replay.ID = p.ID
			receipt = replay
			return nil
		}
		receipt = PeerReceipt{ID: id, State: p.State, ExpiresAt: p.ExpiresAt}
		fresh = true
		return nil
	})
	if err != nil {
		return PeerReceipt{}, false, fmt.Errorf("store: reserve peer request: %w", err)
	}
	return receipt, fresh, nil
}

func closePeer(ctx context.Context, tx *sql.Tx, p peer.Record, now time.Time, answered bool) error {
	p.State = "unavailable"
	if answered {
		p.State = "answered"
		if p.ReuseOf == "" {
			p.AnsweredBy = "server"
		}
	}
	at, err := encodeTime(now)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE peer_request SET state=?,answered_by=?,recipient_visible=?,closed_at=?,expires_at=NULL,reuse_of=NULLIF(?, '')
		WHERE id=? AND state='pending'`, p.State, p.AnsweredBy, answered, at, p.ReuseOf, p.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return peer.ErrConflict
	}
	return peerAudit(ctx, tx, p, now)
}

func peerReads(ctx context.Context, tx *sql.Tx, id string) ([]peer.Read, error) {
	rows, err := tx.QueryContext(ctx, "SELECT method,target,version,as_member,at FROM peer_read WHERE request_id=? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var reads []peer.Read
	for rows.Next() {
		var r peer.Read
		var at int64
		if err := rows.Scan(&r.Method, &r.Target, &r.Version, &r.AsMember, &at); err != nil {
			return nil, err
		}
		r.At = decodeTime(at)
		reads = append(reads, r)
	}
	return reads, rows.Err()
}

func savePeerReads(ctx context.Context, tx *sql.Tx, p peer.Record, reads []peer.Read, now time.Time) error {
	for i, r := range reads {
		if r.AsMember != p.Binding.Member || r.Method == "" || r.Target == "" || r.At.Before(p.CreatedAt) || r.At.After(now) {
			return peer.ErrInvalid
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO peer_read(request_id,seq,method,target,version,as_member,at)
			VALUES(?,?,?,?,?,?,?)`, p.ID, i, r.Method, r.Target, r.Version, r.AsMember, r.At.UnixNano()); err != nil {
			return err
		}
	}
	return nil
}

func savePeerAnswer(ctx context.Context, tx *sql.Tx, p peer.Record, reads []peer.Read, answer *peer.Answer, now time.Time) error {
	if answer == nil {
		return nil
	}
	if answer.Kind != p.EffectiveKind || len(answer.Facts) > 4096 || !json.Valid(answer.Facts) || bytes.TrimSpace(answer.Facts)[0] != '{' ||
		len(answer.Cites) == 0 || len(answer.Cites) > 5 || answer.ObservedAt.IsZero() || answer.ObservedAt.After(now) {
		return peer.ErrInvalid
	}
	for _, cite := range answer.Cites {
		found := false
		for _, r := range reads {
			if cite.Method == r.Method && cite.Target == r.Target && cite.Version == r.Version && cite.Version != "" {
				found = true
				break
			}
		}
		if !found {
			return peer.ErrInvalid
		}
	}
	cites, err := json.Marshal(answer.Cites)
	if err != nil {
		return err
	}
	observed, err := encodeTime(answer.ObservedAt)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO peer_answer(request_id,answer_kind,facts,cites,observed_at)
		VALUES(?,?,?,?,?)`, p.ID, answer.Kind, string(answer.Facts), string(cites), observed)
	return err
}

// Finish publishes a server answer. A nil answer records a completed lookup
// with no result. Only the initiating turn can finish the reservation.
func (s PeerStore) Finish(ctx context.Context, b peer.Binding, id string, reads []peer.Read, answer *peer.Answer) error {
	return s.finish(ctx, b, id, reads, answer, false)
}

func (s PeerStore) finish(ctx context.Context, b peer.Binding, id string, reads []peer.Read, answer *peer.Answer, emptySearch bool) error {
	if s.Check == nil {
		return peer.ErrInvalid
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now().UTC()
		p, err := peerByID(ctx, tx, b, id, now)
		if err != nil {
			return err
		}
		if p.Binding != b {
			return peer.ErrUnavailable
		}
		if !peer.ReadOnly(p.EffectiveKind) {
			return peer.ErrInvalid
		}
		// A retry, expiry or policy change may close an in-flight lookup.
		// Keep its observations without publishing or changing the outcome.
		if p.State == "unavailable" {
			return savePeerReads(ctx, tx, p.Record, reads, now)
		}
		if p.State != "pending" {
			return peer.ErrConflict
		}
		if p.EffectiveKind == "owner_of" && answer != nil {
			if len(reads) != 0 {
				return peer.ErrInvalid
			}
			reads, err = peerReads(ctx, tx, id)
			if err != nil {
				return err
			}
		} else if err = savePeerReads(ctx, tx, p.Record, reads, now); err != nil {
			return err
		}
		if p.revoked || !now.Before(*p.ExpiresAt) {
			answer = nil
		} else {
			a, owner, policyErr := PeerActors(ctx, tx, p.Binding, p.Request)
			if policyErr == nil {
				policyErr = s.Check(ctx, tx, b, p.Record, a, owner, reads)
			}
			if policyErr != nil && !errors.Is(policyErr, peer.ErrUnavailable) {
				return policyErr
			}
			now = s.Now().UTC()
			if policyErr != nil || !now.Before(*p.ExpiresAt) {
				answer = nil
			} else if emptySearch && answer == nil && s.DB.memory.team.Load() {
				if err = markPeerEmpty(ctx, tx, p.Record); err != nil {
					return err
				}
			}
		}
		if err = savePeerAnswer(ctx, tx, p.Record, reads, answer, now); err != nil {
			return err
		}
		return closePeer(ctx, tx, p.Record, now, answer != nil)
	})
	if err != nil {
		return fmt.Errorf("store: finish peer request: %w", err)
	}
	return nil
}

func (s PeerStore) receipt(ctx context.Context, tx *sql.Tx, b peer.Binding, p peerRow, now time.Time) (PeerReceipt, error) {
	if !now.Before(p.CreatedAt.Add(peerRetention)) {
		return PeerReceipt{}, peer.ErrUnavailable
	}
	missing := PeerReceipt{ID: p.ID, State: "unavailable"}
	if p.Request.Kind == "fyi" || p.State == "unavailable" || p.revoked || p.deliveryStopped {
		return missing, nil
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return missing, closePeer(ctx, tx, p.Record, now, false)
	}
	source := p.ID
	if p.ReuseOf != "" {
		source = p.ReuseOf
	}
	a, owner, err := PeerActors(ctx, tx, p.Binding, p.Request)
	if err == nil {
		reads, readErr := peerReads(ctx, tx, source)
		if readErr != nil {
			return PeerReceipt{}, readErr
		}
		err = s.Check(ctx, tx, b, p.Record, a, owner, reads)
	}
	if errors.Is(err, peer.ErrUnavailable) {
		if p.State == "pending" {
			return missing, closePeer(ctx, tx, p.Record, now, false)
		}
		_, err = tx.ExecContext(ctx, "UPDATE peer_request SET revoked=1 WHERE id=?", source)
		return missing, err
	}
	if err != nil {
		return PeerReceipt{}, err
	}
	now = s.Now().UTC()
	if !now.Before(p.CreatedAt.Add(peerRetention)) {
		return missing, nil
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return missing, closePeer(ctx, tx, p.Record, now, false)
	}
	result := PeerReceipt{ID: p.ID, State: p.State, ExpiresAt: p.ExpiresAt}
	if p.State == "answered" {
		var answer peer.Answer
		var facts, cites string
		var at int64
		err = tx.QueryRowContext(ctx, `SELECT a.answer_kind,a.facts,a.cites,a.observed_at FROM peer_answer a
			JOIN peer_request r ON r.id=a.request_id WHERE r.id=? AND r.revoked=0 AND r.delivery_stopped=0 AND r.state='answered'
			AND r.from_member=? AND r.payload_hash=? AND r.created_at>?`, source, p.Binding.Member, p.hash, now.Add(-peerRetention).UnixNano()).Scan(&answer.Kind, &facts, &cites, &at)
		if errors.Is(err, sql.ErrNoRows) {
			return missing, nil
		}
		if err != nil {
			return PeerReceipt{}, err
		}
		if err = json.Unmarshal([]byte(cites), &answer.Cites); err != nil {
			return PeerReceipt{}, err
		}
		answer.Facts = json.RawMessage(facts)
		answer.ObservedAt = decodeTime(at)
		result.AnsweredBy = p.AnsweredBy
		result.Answer = &answer
	}
	return result, nil
}

func (s PeerStore) Result(ctx context.Context, b peer.Binding, id string) (PeerReceipt, error) {
	if s.Check == nil {
		return PeerReceipt{}, peer.ErrInvalid
	}
	var result PeerReceipt
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now().UTC()
		p, err := peerByID(ctx, tx, b, id, now)
		if err != nil {
			return err
		}
		result, err = s.receipt(ctx, tx, b, p, now)
		return err
	})
	if err != nil {
		return PeerReceipt{}, fmt.Errorf("store: peer result: %w", err)
	}
	return result, nil
}

func (s PeerStore) Prune(ctx context.Context) error {
	return s.prune(ctx, false)
}

// Drain also closes unexpired requests when the server starts with Team off.
func (s PeerStore) Drain(ctx context.Context) error {
	return s.prune(ctx, true)
}

func (s PeerStore) prune(ctx context.Context, drain bool) error {
	err := s.DB.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now().UTC()
		cutoff, err := encodeTime(now.Add(-peerRetention))
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM peer_request WHERE created_at<=?", cutoff); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `UPDATE peer_request SET state='unavailable', expires_at=NULL, closed_at=?
			WHERE state='pending' AND (? OR expires_at<=?) RETURNING id,from_member,effective_kind`, now.UnixNano(), drain, now.UnixNano())
		if err != nil {
			return err
		}
		due, err := collect(rows, func(row interface{ Scan(...any) error }) (*peer.Record, error) {
			p := &peer.Record{State: "unavailable"}
			return p, row.Scan(&p.ID, &p.Binding.Member, &p.EffectiveKind)
		})
		if err != nil {
			return err
		}
		for _, p := range due {
			if err = peerAudit(ctx, tx, *p, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: prune peer requests: %w", err)
	}
	return nil
}
