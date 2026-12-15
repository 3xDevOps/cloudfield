package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

// AskShared is the quote-only path. The listener supplies authorization for
// the current turn, including on a retry from another turn.
func (s PeerPolicyStore) AskShared(ctx context.Context, b peer.Binding, r peer.Request, authorize PeerCheck) (result PeerReceipt, err error) {
	unavailable := PeerReceipt{State: "unavailable"}
	if !s.DB.memory.team.Load() || !s.DB.AssistantMemoryOn() || authorize == nil {
		return unavailable, nil
	}
	switch r.Kind {
	case "decision", "preference", "why", "prefers", "doing":
	default:
		return PeerReceipt{}, peer.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Only the lookup admitted by this call may close on a later refusal.
	var admitted string
	refused := errors.New("store: team turn unavailable")
	defer func() {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, refused) || errors.Is(err, peer.ErrUnavailable) {
			result, err = unavailable, nil
		}
	}()
	db := PeerStore{DB: s.DB, Now: s.Now, Check: func(ctx context.Context, tx *sql.Tx, caller peer.Binding, p peer.Record, a, owner permissions.Actor, reads []peer.Read) error {
		if authErr := authorize(ctx, tx, caller, p, a, owner, reads); authErr != nil {
			if errors.Is(authErr, peer.ErrUnavailable) && (p.ID != admitted || p.State != "pending") {
				return refused
			}
			return authErr
		}
		if p.State == "answered" || len(reads) > 0 && reads[len(reads)-1].Version != "" {
			return s.Recheck(ctx, tx, p, reads, s.Now())
		}
		_, reachErr := s.quoteReach(ctx, tx, p)
		return reachErr
	}}
	rec, fresh, err := db.reserve(ctx, b, r, authorize)
	if err != nil || !fresh {
		if rec.State == "pending" {
			return unavailable, nil
		}
		return rec, err
	}
	admitted = rec.ID
	var answer peer.Answer
	var reads []peer.Read
	err = db.Snapshot(ctx, b, rec.ID, func(tx *sql.Tx, p peer.Record) error {
		var lookupErr error
		answer, reads, lookupErr = s.Lookup(ctx, tx, p, s.Now())
		return lookupErr
	})
	var publish *peer.Answer
	if err == nil {
		publish = &answer
	} else if !errors.Is(err, peer.ErrUnavailable) {
		return PeerReceipt{}, err
	}
	if err = db.finish(ctx, b, rec.ID, reads, publish, errors.Is(err, errEmptySearch)); err != nil {
		return PeerReceipt{}, err
	}
	return db.Result(ctx, b, rec.ID)
}
