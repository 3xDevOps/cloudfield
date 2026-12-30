package workerplacement

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// Admitted is cfg with the Authorized and the Worker that links gives: a
// worker is the team's for a new create while the controller's verified
// view assigns it and its admitted link is open, and its calls go out on
// that link, which is asked again as each leaves.
func Admitted[C workeradmission.Calls](cfg Config, links *workeradmission.Links[C]) Config {
	return admitted(cfg, links, nil)
}

func admitted[C workeradmission.Calls](cfg Config, links *workeradmission.Links[C], check func(context.Context, Reservation) error) Config {
	cfg.Authorized = func(_ context.Context, scope Scope, worker string) (Assignment, error) {
		s, err := admissionScope(scope)
		if err != nil {
			return Assignment{}, err
		}
		e, err := links.Assigned(s, worker)
		if err != nil {
			return Assignment{}, err
		}
		return assignment(worker, e)
	}
	cfg.Worker = func(_ context.Context, scope Scope, a Assignment) (Calls, error) {
		s, err := admissionScope(scope)
		if err != nil {
			return nil, err
		}
		e, err := entry(a)
		if err != nil {
			return nil, err
		}
		if check == nil {
			return workeradmission.Creates(links, s, e), nil
		}
		return workeradmission.CheckedCreates(links, s, e, func(ctx context.Context, req *hostpb.CallRequest) error {
			r, ok, err := cfg.Reservations.Load(scope.key(req.GetRunId(), req.GetGeneration()))
			if err != nil {
				return err
			}
			if !ok || scope.refuses(r) != nil || r.Worker != a.Worker || r.Seq != a.Seq || r.OrderRef != a.Ref {
				return ErrReserved
			}
			call := r.Boot
			if req.GetOp() == "create" {
				call = r.Create
				sum, err := SpecSum(req.GetSpec())
				if err != nil || r.Closed || sum != r.Spec || req.GetSpec().GetImageDigest() != r.ImageDigest {
					return ErrReserved
				}
			}
			if call.ID != req.GetOpId() || call.Seq != req.GetSeq() {
				return ErrReserved
			}
			return check(ctx, r)
		}), nil
	}
	return cfg
}

var errOrderNumber = errors.New("worker placement: an epoch and an order's seq are from 1 to 2^63-1")

func admissionScope(s Scope) (workeradmission.Scope, error) {
	if s.Epoch < 1 {
		return workeradmission.Scope{}, errOrderNumber
	}
	return workeradmission.Scope{Operator: s.Operator, Cell: s.Cell, Team: s.Team, ControllerKey: s.Controller, Epoch: uint64(s.Epoch)}, nil
}

// assignment is e as a Placer compares it, when e assigns worker for new
// creates.
func assignment(worker string, e workeradmission.Entry) (Assignment, error) {
	switch {
	case e.Worker != worker || e.Action != workeradmission.Assign || e.ResidentOnly:
		return Assignment{}, fmt.Errorf("worker placement: the view's row does not assign worker %q for new creates", worker)
	case e.OrderEpoch < 1 || e.OrderEpoch > math.MaxInt64 || e.OrderSeq < 1 || e.OrderSeq > math.MaxInt64:
		return Assignment{}, errOrderNumber
	}
	return Assignment{Worker: e.Worker, Epoch: int64(e.OrderEpoch), Seq: int64(e.OrderSeq), Ref: e.OrderRef}, nil
}

// entry is the row of a view that a is.
func entry(a Assignment) (workeradmission.Entry, error) {
	if a.Epoch < 1 || a.Seq < 1 {
		return workeradmission.Entry{}, errOrderNumber
	}
	return workeradmission.Entry{
		Worker: a.Worker, Action: workeradmission.Assign, OrderEpoch: uint64(a.Epoch), OrderSeq: uint64(a.Seq), OrderRef: a.Ref,
	}, nil
}
