package workerplacement

import (
	"context"
	"errors"
	"fmt"

	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// HoldRequest asks the selection service to hold a worker for one create
// before that create's window to start is opened: the fields of Request
// less the window, and the SHA-256 of the spec the create will ask for. A
// controller sends the same HoldRequest at every attempt.
type HoldRequest struct {
	Version    int               `json:"v"`
	Cell       string            `json:"cell"`
	Team       string            `json:"team"`
	Controller string            `json:"controller"`
	Epoch      int64             `json:"epoch"`
	Session    string            `json:"session"`
	Generation int64             `json:"generation"`
	Kind       string            `json:"kind"`
	Class      string            `json:"class"`
	Shape      placementv1.Shape `json:"shape"`
	CreateID   string            `json:"create_id"`
	EndBy      signed.Time       `json:"end_by"`
	Spec       string            `json:"spec_sha256"`
}

// Hold is the service's answer to a HoldRequest: the worker it holds room
// on, the team's serve order there and that order's reference, and its
// own name for the hold. It admits nothing and opens no window.
type Hold struct {
	Worker   string `json:"worker"`
	Under    string `json:"under"`
	Seq      int64  `json:"seq"`
	OrderRef string `json:"order_ref"`
	ID       string `json:"hold_id"`
}

// FinalizeRequest opens the window of a held create: the HoldRequest as
// it was sent, the Hold as it was answered, and the window. A controller
// stores the window before it first sends one, and sends the same
// FinalizeRequest at every attempt.
type FinalizeRequest struct {
	HoldRequest
	Hold
	IssuedAt signed.Time `json:"issued_at"`
	CreateBy signed.Time `json:"create_by"`
}

// Holder holds a worker for a create and later opens that create's
// window. The same request holds, and finalizes, once however often it is
// sent, and is answered the same. A hold is finalized once: there is no
// second window for it.
type Holder interface {
	Hold(ctx context.Context, r HoldRequest) (Hold, error)
	// Finalize answers the selection of r's create: the unsigned
	// statement on the held worker, with r's window.
	Finalize(ctx context.Context, r FinalizeRequest) (Reply, error)
}

// Releaser is a Holder that gives a hold's room back once its create is
// known never to leave. One that holds nothing for r answers nil.
type Releaser interface {
	Release(ctx context.Context, r HoldRequest) error
}

// Editor holds have a separate release path that Abandon must never call.
type editorReleaser interface {
	releaseEditorHold(context.Context, HoldRequest) error
}

type editorHoldService struct {
	Service
	release string
}

func (s editorHoldService) releaseEditorHold(ctx context.Context, r HoldRequest) error {
	return s.post(ctx, s.release, r, nil)
}

// Holding returns s taking holds at hold and their finalizations at
// finalize, paths as At reads one, on the same pinned connection.
func (s Service) Holding(hold, finalize string) (Service, error) {
	if err := errors.Join(servicePath(hold), servicePath(finalize)); err != nil {
		return Service{}, err
	}
	s.hold, s.finalize = s.base+hold, s.base+finalize
	return s, nil
}

func (s Service) Hold(ctx context.Context, r HoldRequest) (Hold, error) {
	var h Hold
	if err := s.post(ctx, s.hold, r, &h); err != nil {
		return Hold{}, err
	}
	return h, nil
}

func (s Service) Finalize(ctx context.Context, r FinalizeRequest) (Reply, error) {
	var reply Reply
	if err := s.post(ctx, s.finalize, r, &reply); err != nil {
		return Reply{}, err
	}
	return reply, nil
}

func (r Reservation) holdRequest() HoldRequest {
	q := r.Request
	return HoldRequest{
		Version: q.Version, Cell: q.Cell, Team: q.Team, Controller: q.Controller, Epoch: q.Epoch,
		Session: q.Session, Generation: q.Generation, Kind: q.Kind, Class: q.Class, Shape: q.Shape,
		CreateID: q.CreateID, EndBy: q.EndBy, Spec: r.Spec,
	}
}

var errNoHolds = errors.New("worker placement: the create is held, and this placer takes no holds")

// hold has the service hold a worker for r's create, whose window is not
// opened by it, and returns r with that worker stored: Select for a held
// create. The checks are those of a selection.
func (p *Placer) hold(ctx context.Context, r Reservation) (Reservation, error) {
	switch {
	case p.cfg.Holder == nil:
		return Reservation{}, errNoHolds
	case r.Expired(p.cfg.Now()):
		return Reservation{}, p.close(r)
	}
	if err := p.limits(ctx, r); err != nil {
		return Reservation{}, err
	}
	h, err := p.cfg.Holder.Hold(ctx, r.holdRequest())
	if err != nil {
		return Reservation{}, err
	}
	switch {
	case h.Worker == "" || h.Seq < 1 || h.Under != placementv1.UnderOrder:
		return Reservation{}, fmt.Errorf("%w: its hold names no worker under a serve order", ErrReply)
	case !isReference(h.OrderRef) || !isReference(h.ID):
		return Reservation{}, fmt.Errorf("%w: its hold's name or order reference is not a SHA-256 in lower-case hex", ErrReply)
	}
	if r, err = p.keep(r, h.Worker, h.Seq, h.OrderRef, h.ID); err != nil {
		return Reservation{}, err
	}
	if _, err = p.authorized(ctx, r); err != nil {
		return Reservation{}, err
	}
	return r, p.limits(ctx, r)
}

// finalize is a Create of a held create up to its signature. The worker
// must be held already: nothing is selected here. The window is stored
// before the service is first asked to open it and is the same at every
// attempt, and the service's answer must be the statement of exactly that
// window on exactly the held worker.
func (p *Placer) finalize(ctx context.Context, r Reservation) (Reservation, placementv1.Statement, Assignment, error) {
	fail := func(err error) (Reservation, placementv1.Statement, Assignment, error) {
		return Reservation{}, placementv1.Statement{}, Assignment{}, err
	}
	switch {
	case p.cfg.Holder == nil:
		return fail(errNoHolds)
	case !r.selected() || r.HoldID == "":
		return fail(fmt.Errorf("%w: no worker is held for it", ErrNoSelection))
	}
	if _, err := p.authorized(ctx, r); err != nil {
		return fail(err)
	}
	r, err := p.open(r)
	if err != nil {
		return fail(err)
	}
	if r.Expired(p.cfg.Now()) {
		return fail(p.close(r))
	}
	if err = p.limits(ctx, r); err != nil {
		return fail(err)
	}
	reply, err := p.cfg.Holder.Finalize(ctx, FinalizeRequest{
		HoldRequest: r.holdRequest(),
		Hold:        Hold{Worker: r.Worker, Under: placementv1.UnderOrder, Seq: r.Seq, OrderRef: r.OrderRef, ID: r.HoldID},
		IssuedAt:    r.Request.IssuedAt, CreateBy: r.Request.CreateBy,
	})
	if err != nil {
		return fail(err)
	}
	statement, err := r.Request.selected(reply)
	if err != nil {
		return fail(err)
	}
	if statement.Worker != r.Worker || statement.Seq != r.Seq || reply.OrderRef != r.OrderRef {
		return fail(fmt.Errorf("%w: worker %q under order %d is held, and the window was opened on %q under order %d", ErrMoved, r.Worker, r.Seq, statement.Worker, statement.Seq))
	}
	a, err := p.authorized(ctx, r)
	if err != nil {
		return fail(err)
	}
	if err = p.limits(ctx, r); err != nil {
		return fail(err)
	}
	return r, statement, a, nil
}

// open stores the window of r's held create, from now, the first time it
// is asked, and returns r as it is stored.
func (p *Placer) open(r Reservation) (Reservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok, err := p.cfg.Reservations.Load(r.key())
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok || stored.Operator != r.Operator || stored.Request != r.Request || stored.Worker != r.Worker || stored.HoldID != r.HoldID:
		return Reservation{}, fmt.Errorf("%w: the reservation changed while its window was opened", ErrReserved)
	case stored.Closed || !stored.Request.IssuedAt.IsZero():
		return stored, nil
	}
	now := p.cfg.Now()
	stored.Request.IssuedAt, stored.Request.CreateBy = signed.At(now), signed.At(now.Add(placementv1.Life))
	if !stored.Request.EndBy.After(stored.Request.CreateBy.Time) {
		return Reservation{}, errors.New("worker placement: a VM ends after its create's time to start")
	}
	stored.Revision++
	if err = p.cfg.Reservations.Save(stored); err != nil {
		return Reservation{}, err
	}
	return stored, nil
}
