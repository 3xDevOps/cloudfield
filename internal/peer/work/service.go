package work

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type Service struct {
	DB       *store.DB
	Now      func() time.Time
	Eligible store.PeerCheck
	// Controller must respect the lookup deadline while sampling the lease.
	Controller func(context.Context, domain.RunID) (domain.MemberID, error)
	// Carry hides from each reader what a carried session wrote.
	Carry *carry.Service
}

func (s Service) store() store.PeerStore {
	return store.PeerStore{DB: s.DB, Now: s.Now, Check: func(ctx context.Context, tx *sql.Tx, caller peer.Binding, r peer.Record, a, b permissions.Actor, reads []peer.Read) error {
		if s.Eligible == nil {
			return peer.ErrInvalid
		}
		if err := s.Eligible(ctx, tx, caller, r, a, b, reads); err != nil {
			return err
		}
		if r.State == "answered" || len(reads) > 0 {
			return Recheck(ctx, tx, r, s.Carry, reads)
		}
		return nil
	}}
}

func unavailable(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, peer.ErrUnavailable) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func (s Service) Result(ctx context.Context, b peer.Binding, id string) (store.PeerReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	result, err := s.store().Result(ctx, b, id)
	if unavailable(ctx, err) {
		return store.PeerReceipt{State: "unavailable"}, nil
	}
	return result, err
}

func (s Service) Ask(ctx context.Context, b peer.Binding, r peer.Request) (result store.PeerReceipt, err error) {
	switch r.Kind {
	case "working_on", "owner_of", "status":
	default:
		return store.PeerReceipt{}, peer.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	defer func() {
		if unavailable(ctx, err) {
			result, err = store.PeerReceipt{State: "unavailable"}, nil
		}
	}()
	db := s.store()
	rec, fresh, err := db.Reserve(ctx, b, r)
	if err != nil {
		return store.PeerReceipt{}, err
	}
	if !fresh {
		return rec, nil
	}
	var record peer.Record
	var answer peer.Answer
	var reads []peer.Read
	err = db.Snapshot(ctx, b, rec.ID, func(tx *sql.Tx, p peer.Record) error {
		record = p
		var lookupErr error
		answer, reads, lookupErr = Lookup(ctx, tx, p, s.Carry, s.Now())
		return lookupErr
	})
	// A lease is sampled outside the database transaction, then ownership
	// and reach are checked again in Finish.
	if err == nil && r.Kind == "owner_of" {
		if s.Controller == nil {
			err = peer.ErrUnavailable
		} else if err = db.RecordOwnerRead(ctx, b, rec.ID, reads); err == nil {
			reads = nil
			var controller domain.MemberID
			controller, err = s.Controller(ctx, r.Subject.Run)
			if err == nil {
				answer, err = WithController(record, answer, controller, s.Now())
			}
		}
	}
	var publish *peer.Answer
	if err == nil {
		publish = &answer
	} else if !errors.Is(err, peer.ErrUnavailable) {
		return store.PeerReceipt{}, err
	}
	if err = db.Finish(ctx, b, rec.ID, reads, publish); err != nil {
		return store.PeerReceipt{}, err
	}
	return db.Result(ctx, b, rec.ID)
}
