// Package workerplacement is a controller's side of creating a session VM
// on a worker it does not choose: it asks a selection service for a worker,
// checks the answer against what it asked and against the team's own
// current assignments, signs the create statement and hands it to the
// worker's create. It opens no connection and nothing calls it: the caller
// gives it the selection service, what it knows of the team's assignments
// and limits, and the calls of each worker's link.
//
// The selection service reserves room and decides nothing else. The worker
// admits the create under the statement, and what the worker later reports
// of itself says whether the VM exists: a Placer acknowledges nothing to
// the service, and takes no silence or timeout for an answer.
package workerplacement

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

var (
	// ErrExpired is a create asked for past its time to start. Its
	// reservation is closed for good. Whether a worker made its VM is not
	// known here: the caller reads that from the worker before it creates
	// the session again, and a Placer never moves to another generation.
	ErrExpired = errors.New("worker placement: the create's time to start has passed")
	// ErrReserved is a generation this controller already reserved for
	// another VM than the one asked for.
	ErrReserved = errors.New("worker placement: the generation is reserved for another VM")
	// ErrReply is an answer of the selection service that is not a
	// selection for the request it was sent.
	ErrReply = errors.New("worker placement: the selection service's answer is not for this request")
	// ErrMoved is a selection that differs from the one this controller
	// stored for the same create.
	ErrMoved = errors.New("worker placement: the selection is not the one stored for this create")
	// ErrNotAssigned is a selection the team's current assignments do not
	// bear out.
	ErrNotAssigned = errors.New("worker placement: the team's current assignments do not have the selected worker under that order")
	// ErrNoSelection is a first boot of a create this controller holds no
	// selection for.
	ErrNoSelection = errors.New("worker placement: no worker was selected for this create")
)

// Scope is the controller a Placer creates for. Every request, statement
// and call it makes is this team's, at this epoch, in this controller's
// name.
type Scope struct {
	Operator string
	// Cell is empty where there are no cells.
	Cell string
	Team string
	// Controller is placementv1.ControllerName of the key of the team
	// certificate, and Epoch that certificate's.
	Controller string
	Epoch      int64
}

// Want is one generation of one session to create. The VM's CPU and
// memory ceilings are those of the create call's spec, as the worker reads
// them.
type Want struct {
	// Session is the whole run ID.
	Session    string
	Generation int64
	Class      string
	// EndBy is the latest the VM may still exist on the worker.
	EndBy time.Time
}

// Assignment is a worker the team's controller may create on now, and the
// serve order that says so: its epoch, its seq and the reference of its
// signed envelope.
type Assignment struct {
	Worker string
	Epoch  int64
	Seq    int64
	Ref    string
}

// Calls are the create and the first boot of one worker, on the link of
// this controller's team. *fleetsession.Residents is the worker's end of
// both.
type Calls interface {
	Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error)
	FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error)
}

// Config is what a Placer is made of. Every field is required.
type Config struct {
	Scope Scope
	// Key is the private key of the team certificate Scope names.
	Key          ed25519.PrivateKey
	Selector     Selector
	Reservations Reservations
	// Authorized returns the team's assignment to worker as the
	// controller's verified, current view of its assignments has it when
	// asked, for a new create. A worker that is withdrawn, kept only for
	// what it already runs, assigned at another epoch or not in a view
	// that is current is an error.
	Authorized func(ctx context.Context, scope Scope, worker string) (Assignment, error)
	// Limits refuses the VM of r that the limits applied to scope's team
	// now do not allow, and any VM while it cannot tell. r is the create
	// as it was reserved, the same at every attempt.
	Limits func(ctx context.Context, scope Scope, r Request) error
	// Worker returns the calls of a link this controller holds to the
	// worker of a, admitted under that assignment.
	Worker func(ctx context.Context, scope Scope, a Assignment) (Calls, error)
	Now    func() time.Time
}

// Placer creates session VMs on workers for one controller.
type Placer struct {
	cfg Config
	// mu is held while a reservation is read and then written.
	mu sync.Mutex
}

func New(cfg Config) (*Placer, error) {
	switch {
	case cfg.Selector == nil || cfg.Reservations == nil || cfg.Authorized == nil || cfg.Limits == nil || cfg.Worker == nil || cfg.Now == nil:
		return nil, errors.New("worker placement: a placer has a selection service, reservations, assignments, limits, workers and a clock")
	case cfg.Scope.Operator == "" || cfg.Scope.Team == "" || cfg.Scope.Epoch < 1:
		return nil, errors.New("worker placement: a placer is of an operator's team, at an epoch that starts at 1")
	case len(cfg.Key) != ed25519.PrivateKeySize || placementv1.ControllerName(cfg.Key.Public().(ed25519.PublicKey)) != cfg.Scope.Controller:
		return nil, errors.New("worker placement: the key is not the one the scope names its controller by")
	}
	return &Placer{cfg: cfg}, nil
}

// Create makes, and does not start, the session VM of want on a worker the
// selection service gives: req is the create Call the worker's create
// takes, of want's session and generation. Asked for past the create's time
// to start, it closes the reservation and asks nobody.
//
// The create's identity and its time to start are stored before anything
// is asked, and are the same at every attempt: asked again after a lost
// answer, a failure or a restart, the service is sent the same request and
// the worker the same statement, so one worker is reserved and one VM made.
// A selection that names another worker or order than the one stored is
// refused. Before the statement is signed the selection is checked against
// the team's assignments as the controller verified them, and the VM
// against the limits applied to the team. An error leaves the reservation
// as it is.
func (p *Placer) Create(ctx context.Context, want Want, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	shape, err := want.shape(req)
	if err != nil {
		return nil, err
	}
	r, err := p.reserve(want, shape)
	if err != nil {
		return nil, err
	}
	if r.Closed || p.cfg.Now().After(r.Request.CreateBy.Time) {
		return nil, p.close(r)
	}
	reply, err := p.cfg.Selector.Select(ctx, r.Request)
	if err != nil {
		return nil, err
	}
	statement, err := r.Request.selected(reply)
	if err != nil {
		return nil, err
	}
	if r, err = p.keep(r, statement, reply.OrderRef); err != nil {
		return nil, err
	}
	a, err := p.authorized(ctx, r)
	if err != nil {
		return nil, err
	}
	if err = p.cfg.Limits(ctx, p.cfg.Scope, r.Request); err != nil {
		return nil, fmt.Errorf("worker placement: the team's limits: %w", err)
	}
	doc, err := placementv1.SignStatement(p.cfg.Key, statement)
	if err != nil {
		return nil, err
	}
	calls, err := p.cfg.Worker(ctx, p.cfg.Scope, a)
	if err != nil {
		return nil, fmt.Errorf("worker placement: the link to worker %q: %w", a.Worker, err)
	}
	return answer(req)(calls.Create(ctx, doc, req))
}

// FirstBoot starts the VM that Create made for generation of session, on
// the worker selected for it: req is the boot Call the worker's first boot
// takes. The worker must still be the team's under the order the create
// was made under, for new creates: a worker kept only for what it already
// runs first starts nothing.
func (p *Placer) FirstBoot(ctx context.Context, session string, generation int64, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() != "boot" || req.GetRunId() != session || req.GetGeneration() != generation {
		return nil, fmt.Errorf("worker placement: the call is not a boot of generation %d of session %q", generation, session)
	}
	r, ok, err := p.cfg.Reservations.Load(p.cfg.Scope.key(session, generation))
	switch {
	case err != nil:
		return nil, err
	case !ok || !r.selected():
		return nil, ErrNoSelection
	case r.scope() != p.cfg.Scope:
		return nil, fmt.Errorf("%w: it was made in another controller's name", ErrReserved)
	case r.Closed:
		return nil, ErrExpired
	}
	a, err := p.authorized(ctx, r)
	if err != nil {
		return nil, err
	}
	calls, err := p.cfg.Worker(ctx, p.cfg.Scope, a)
	if err != nil {
		return nil, fmt.Errorf("worker placement: the link to worker %q: %w", a.Worker, err)
	}
	return answer(req)(calls.FirstBoot(ctx, req))
}

// shape is the CPU and memory ceilings of the VM req asks for, as the
// worker's create reads them from its spec, when req is a create of w.
func (w Want) shape(req *hostpb.CallRequest) (placementv1.Shape, error) {
	spec := req.GetSpec()
	shape := placementv1.Shape{CPUMillis: int64(math.Ceil(spec.GetCpuLimit() * 1000)), MemoryBytes: spec.GetMemoryLimitBytes()}
	switch {
	case !strings.HasPrefix(w.Session, "run-") || w.Generation < 1:
		return placementv1.Shape{}, errors.New("worker placement: a create is of a generation, from 1, of a session named by its whole run ID")
	case req.GetOp() != "create" || req.GetRunId() != w.Session || req.GetGeneration() != w.Generation:
		return placementv1.Shape{}, fmt.Errorf("worker placement: the call is not a create of generation %d of session %q", w.Generation, w.Session)
	case shape.CPUMillis < 1 || shape.MemoryBytes < 1:
		return placementv1.Shape{}, errors.New("worker placement: a VM made on a worker has a CPU and a memory ceiling")
	}
	return shape, nil
}

func (s Scope) key(session string, generation int64) Key {
	return Key{Operator: s.Operator, Cell: s.Cell, Team: s.Team, Session: session, Generation: generation}
}

// reserve returns the reservation of want, which it stores first where
// there is none: a create ID of its own and the window to start in, from
// now. A stored one is for the same VM, in this controller's name.
func (p *Placer) reserve(want Want, shape placementv1.Shape) (Reservation, error) {
	scope := p.cfg.Scope
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.cfg.Reservations.Load(scope.key(want.Session, want.Generation))
	if err != nil {
		return Reservation{}, err
	}
	if ok {
		q := r.Request
		if r.scope() != scope || q.Kind != string(vmkind.Session) || q.Class != want.Class || q.Shape != shape || !q.EndBy.Equal(signed.At(want.EndBy).Time) {
			return Reservation{}, ErrReserved
		}
		return r, nil
	}
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return Reservation{}, fmt.Errorf("worker placement: %w", err)
	}
	now := p.cfg.Now()
	r = Reservation{Operator: scope.Operator, Request: Request{
		Version: placementv1.Version, Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Epoch: scope.Epoch,
		Session: want.Session, Generation: want.Generation, Kind: string(vmkind.Session), Class: want.Class, Shape: shape,
		CreateID: hex.EncodeToString(id), IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)), EndBy: signed.At(want.EndBy),
	}}
	if !r.Request.EndBy.After(r.Request.CreateBy.Time) {
		return Reservation{}, errors.New("worker placement: a VM ends after its create's time to start")
	}
	if err = p.cfg.Reservations.Save(r); err != nil {
		return Reservation{}, err
	}
	return r, nil
}

// close stores that r's create was asked for past its time to start, the
// first time it is, and returns ErrExpired once that is stored.
func (p *Placer) close(r Reservation) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok, err := p.cfg.Reservations.Load(r.key())
	switch {
	case err != nil:
		return err
	case !ok || stored.Operator != r.Operator || stored.Request != r.Request:
		return fmt.Errorf("%w: the reservation changed while it was being closed", ErrReserved)
	case stored.Closed:
		return ErrExpired
	}
	stored.Closed = true
	if err = p.cfg.Reservations.Save(stored); err != nil {
		return err
	}
	return ErrExpired
}

// keep stores the selection of r's create, the first time it is made, and
// refuses one that differs from the selection stored.
func (p *Placer) keep(r Reservation, s placementv1.Statement, ref string) (Reservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok, err := p.cfg.Reservations.Load(r.key())
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok || stored.Operator != r.Operator || stored.Request != r.Request:
		return Reservation{}, fmt.Errorf("%w: the reservation changed while the selection service was asked", ErrReserved)
	case stored.Closed:
		return Reservation{}, ErrExpired
	case stored.selected() && (stored.Worker != s.Worker || stored.Seq != s.Seq || stored.OrderRef != ref):
		return Reservation{}, fmt.Errorf("%w: worker %q under order %d was selected, and now %q under order %d", ErrMoved, stored.Worker, stored.Seq, s.Worker, s.Seq)
	case stored.selected():
		return stored, nil
	}
	stored.Worker, stored.Seq, stored.OrderRef = s.Worker, s.Seq, ref
	if err = p.cfg.Reservations.Save(stored); err != nil {
		return Reservation{}, err
	}
	return stored, nil
}

// authorized returns the team's assignment to the worker selected for r
// when it is, now, the one the selection was made under.
func (p *Placer) authorized(ctx context.Context, r Reservation) (Assignment, error) {
	a, err := p.cfg.Authorized(ctx, p.cfg.Scope, r.Worker)
	if err != nil {
		return Assignment{}, fmt.Errorf("%w: %w", ErrNotAssigned, err)
	}
	if want := (Assignment{Worker: r.Worker, Epoch: r.Request.Epoch, Seq: r.Seq, Ref: r.OrderRef}); a != want {
		return Assignment{}, fmt.Errorf("%w: worker %q is under order %d at epoch %d, and the selection under order %d at epoch %d", ErrNotAssigned, r.Worker, a.Seq, a.Epoch, want.Seq, want.Epoch)
	}
	return a, nil
}

// answer passes on a worker's answer to req, and refuses one that answers
// another call.
func answer(req *hostpb.CallRequest) func(*hostpb.CallReply, error) (*hostpb.CallReply, error) {
	return func(reply *hostpb.CallReply, err error) (*hostpb.CallReply, error) {
		if err != nil {
			return nil, err
		}
		if reply.GetOpId() != req.GetOpId() {
			return nil, fmt.Errorf("worker placement: the worker answered call %q, not %q", reply.GetOpId(), req.GetOpId())
		}
		return reply, nil
	}
}
