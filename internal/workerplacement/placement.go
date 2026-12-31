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
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

var (
	// ErrExpired is a create asked for past its time to start. Its
	// reservation is closed for good. Whether a worker made its VM is not
	// known here: the caller reads that from the worker, stores what it
	// proves with Settle, and creates the session again only once the
	// worker holds nothing of it. A Placer never moves to another
	// generation.
	ErrExpired = errors.New("worker placement: the create's time to start has passed")
	// ErrReserved is a generation this controller already reserved for
	// another VM than the one asked for.
	ErrReserved = errors.New("worker placement: the generation is reserved for another VM")
	// ErrSuperseded is a reservation this team's controller stored at an
	// earlier epoch than this one's. It is ErrReserved too: nothing is
	// selected, created, first started, closed or settled under it, and
	// its generation is never this controller's to create. Superseded
	// reads it.
	ErrSuperseded = fmt.Errorf("%w: its controller's epoch was superseded", ErrReserved)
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
	// ErrLane is a generation whose calls are not this controller's
	// placement's alone to number: something else called for it, or its
	// reservation was stored without its calls. Nothing is sent for it.
	ErrLane = errors.New("worker placement: the generation's calls are not this placement's to number")
	// ErrUnsettled is a first boot of a create that no stored answer says
	// made its VM. The same Create, asked again, reads the worker's answer.
	ErrUnsettled = errors.New("worker placement: the create is not answered as made")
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
	// Session is the whole run ID or the opaque name of a worker VM.
	Session    string
	Generation int64
	// Kind defaults to vmkind.Session.
	Kind  vmkind.Kind
	Class string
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
	Key      ed25519.PrivateKey
	Selector Selector
	// Holder is nil unless the caller sets it, and every create's window
	// then opens at its selection. With it, Select holds a worker and
	// opens no window: the Create that follows opens it, so what the
	// create starts from is staged outside the window. A Create with no
	// Select before it is selected by Selector as without a Holder.
	Holder       Holder
	Reservations Reservations
	// Authorized returns the team's assignment to worker as the
	// controller's verified, current view of its assignments has it when
	// asked, for a new create. A worker that is withdrawn, kept only for
	// what it already runs, assigned at another epoch or not in a view
	// that is current is an error.
	Authorized func(ctx context.Context, scope Scope, worker string) (Assignment, error)
	// Limits refuses the VM of r that the limits applied to scope's team
	// now do not allow, and any VM while it cannot tell. r is the create
	// as it was reserved, the same at every attempt. Each attempt asks
	// twice: before a worker is selected and before the statement is signed.
	Limits func(ctx context.Context, scope Scope, r Request) error
	// Unused returns nil only while this controller's record of the calls
	// it makes to machines holds none for generation of session. It is
	// checked before numbering a generation's calls and again before
	// returning an editor hold. The caller keeps every other caller off
	// a generation it gives a Placer for as long as that generation lasts.
	Unused func(ctx context.Context, scope Scope, session string, generation int64) error
	// Called returns the highest number that record holds for generation
	// of session, 0 where it holds none, and an error while what one of
	// its calls did is not known. It is asked before a first boot its
	// worker refused is numbered anew, by a caller that keeps every other
	// call off the session meanwhile.
	Called func(ctx context.Context, scope Scope, session string, generation int64) (int64, error)
	// Worker returns the calls of a link this controller holds to the
	// worker of a, admitted under that assignment.
	Worker func(ctx context.Context, scope Scope, a Assignment) (Calls, error)
	Now    func() time.Time
	// check is the launch check Compose installs on the admitted link.
	check func(context.Context, Reservation) error
}

// Placer creates session VMs on workers for one controller.
type Placer struct {
	cfg Config
	// mu is held while a reservation is read and then written.
	mu sync.Mutex
}

func New(cfg Config) (*Placer, error) {
	switch {
	case cfg.Selector == nil || cfg.Reservations == nil || cfg.Authorized == nil || cfg.Limits == nil || cfg.Unused == nil || cfg.Called == nil || cfg.Worker == nil || cfg.Now == nil:
		return nil, errors.New("worker placement: a placer has a selection service, reservations, assignments, limits, a record of its calls and their numbers, workers and a clock")
	case cfg.Scope.Operator == "" || cfg.Scope.Team == "" || cfg.Scope.Epoch < 1:
		return nil, errors.New("worker placement: a placer is of an operator's team, at an epoch that starts at 1")
	case len(cfg.Key) != ed25519.PrivateKeySize || placementv1.ControllerName(cfg.Key.Public().(ed25519.PublicKey)) != cfg.Scope.Controller:
		return nil, errors.New("worker placement: the key is not the one the scope names its controller by")
	}
	return &Placer{cfg: cfg}, nil
}

// Create makes, and does not start, the session VM of want on a worker the
// selection service gives: spec is the VM the worker's create takes. Asked
// for past the create's time to start, it closes the reservation and asks
// nobody.
//
// The create's identity, its time to start and its calls are stored
// before anything is asked, and are the same at every attempt: asked again
// after a lost answer, a failure or a restart, the service is sent the
// same request and the worker the same statement and the same call, so
// one worker is reserved and one VM made. The calls are numbered from the
// generation's first, which only a generation nothing else calls for
// allows: the worker's own admit is 1, the create 2 and the first boot 3.
// The generation is the Placer's alone from then on.
// The VM is checked against the limits applied to the team before the
// service is asked, so a create they refuse reserves no worker. A selection
// that names another worker or order than the one stored is refused. Before
// the statement is signed the selection is checked against the team's
// assignments as the controller verified them, and the VM against the
// limits again, as they are after the selection. That the create is about to
// leave is stored before it does, and its answer once the worker gave
// one. An error leaves the reservation as it is.
func (p *Placer) Create(ctx context.Context, want Want, spec *hostpb.HostSpec) (*hostpb.CallReply, error) {
	r, statement, a, err := p.choose(ctx, want, spec, false)
	if err != nil {
		return nil, err
	}
	doc, err := placementv1.SignStatement(p.cfg.Key, statement)
	if err != nil {
		return nil, err
	}
	calls, err := p.cfg.Worker(ctx, p.cfg.Scope, a)
	if err != nil {
		return nil, fmt.Errorf("worker placement: the link to worker %q: %w", a.Worker, err)
	}
	if err = p.record(r, createOf, Sent); err != nil {
		return nil, err
	}
	req := &hostpb.CallRequest{OpId: r.Create.ID, RunId: want.Session, Generation: want.Generation, Seq: r.Create.Seq, Op: "create", Spec: spec}
	return p.answer(r, createOf, req)(calls.Create(ctx, doc, req))
}

// Select has the selection service give a worker for the create of want,
// as Create does and with every check Create makes before it signs, and
// sends no worker anything. It returns the reservation with the selection
// stored: Create, asked afterwards for the same VM, is sent the same
// selection. A confirmed VM keeps its stored selection after the create
// window closes. Selecting it again never reopens that window.
//
// With a Holder the worker is held and no window to start is opened: the
// reservation's IssuedAt and CreateBy stay zero until that Create, however
// long after. A hold that fails selects nothing, and nothing falls back
// to a selection with a window.
func (p *Placer) Select(ctx context.Context, want Want, spec *hostpb.HostSpec) (Reservation, error) {
	r, _, _, err := p.choose(ctx, want, spec, true)
	return r, err
}

// choose is a Create up to its signature: the reservation with the
// selection stored, the statement to sign and the assignment the
// selection was checked against. With staged set it is a Select, which a
// held create answers with no statement.
func (p *Placer) choose(ctx context.Context, want Want, spec *hostpb.HostSpec, staged bool) (Reservation, placementv1.Statement, Assignment, error) {
	fail := func(err error) (Reservation, placementv1.Statement, Assignment, error) {
		return Reservation{}, placementv1.Statement{}, Assignment{}, err
	}
	shape, digest, err := want.vm(spec)
	if err != nil {
		return fail(err)
	}
	_, sandbox := vmkind.WorkerSandbox(want.Session)
	if sandbox && (p.cfg.check == nil || p.cfg.Holder == nil) {
		return fail(ErrOff)
	}
	r, err := p.reserve(ctx, want, shape, digest, spec.GetImageDigest(), (staged || sandbox) && p.cfg.Holder != nil)
	if err != nil {
		return fail(err)
	}
	switch {
	case sandbox && !r.Held:
		return fail(ErrReserved)
	case staged && r.Create.State == statusDone:
		if err = p.limits(ctx, r); err != nil {
			return fail(err)
		}
		a, authErr := p.authorized(ctx, r)
		if authErr != nil {
			return fail(authErr)
		}
		return r, placementv1.Statement{}, a, nil
	case r.Held && staged:
		r, err = p.hold(ctx, r)
		return r, placementv1.Statement{}, Assignment{}, err
	case r.Held:
		return p.finalize(ctx, r)
	}
	if r.Expired(p.cfg.Now()) {
		return fail(p.close(r))
	}
	if err = p.limits(ctx, r); err != nil {
		return fail(err)
	}
	reply, err := p.cfg.Selector.Select(ctx, r.Request)
	if err != nil {
		return fail(err)
	}
	statement, err := r.Request.selected(reply)
	if err != nil {
		return fail(err)
	}
	if r, err = p.keep(r, statement.Worker, statement.Seq, reply.OrderRef, ""); err != nil {
		return fail(err)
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

func (p *Placer) limits(ctx context.Context, r Reservation) error {
	if err := p.cfg.Limits(ctx, p.cfg.Scope, r.Request); err != nil {
		return fmt.Errorf("worker placement: the team's limits: %w", err)
	}
	return nil
}

// FirstBoot starts the VM that Create made for generation of session, on
// the worker selected for it, once a stored answer of that worker says the
// create made it. The worker must still be the team's under the order the
// create was made under, for new creates: a worker kept only for what it
// already runs first starts nothing. Closing the create window does
// not prevent booting a VM confirmed made.
// A recorded refusal is final for that call ID. Only then may a retry
// take a new ID and a number above all settled calls of this generation.
// An unresolved resident call prevents renumbering.
func (p *Placer) FirstBoot(ctx context.Context, session string, generation int64) (*hostpb.CallReply, error) {
	r, ok, err := p.cfg.Reservations.Load(p.cfg.Scope.key(session, generation))
	switch {
	case err != nil:
		return nil, err
	case !ok || !r.selected():
		return nil, ErrNoSelection
	}
	if err = p.cfg.Scope.refuses(r); err != nil {
		return nil, err
	}
	if kind, sandbox := vmkind.WorkerSandbox(session); sandbox {
		if p.cfg.check == nil || p.cfg.Holder == nil {
			return nil, ErrOff
		}
		if !r.Held || r.HoldID == "" || r.Request.Kind != string(kind) || (kind == vmkind.Assistant && generation != 1) {
			return nil, ErrReserved
		}
	}
	switch {
	case r.Closed && r.Create.State != statusDone:
		return nil, ErrExpired
	case !r.numbered():
		return nil, fmt.Errorf("%w: its reservation holds no calls", ErrLane)
	case r.Create.State != statusDone:
		return nil, fmt.Errorf("%w: what is stored of its answer is %q", ErrUnsettled, r.Create.State)
	}
	a, err := p.authorized(ctx, r)
	if err != nil {
		return nil, err
	}
	calls, err := p.cfg.Worker(ctx, p.cfg.Scope, a)
	if err != nil {
		return nil, fmt.Errorf("worker placement: the link to worker %q: %w", a.Worker, err)
	}
	if r.Boot.State == statusRefused {
		var last int64
		if last, err = p.cfg.Called(ctx, p.cfg.Scope, session, generation); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrLane, err)
		}
		if r, err = p.renumber(r, last); err != nil {
			return nil, err
		}
	}
	if err = p.record(r, bootOf, Sent); err != nil {
		return nil, err
	}
	req := &hostpb.CallRequest{OpId: r.Boot.ID, RunId: session, Generation: generation, Seq: r.Boot.Seq, Op: "boot"}
	reply, err := calls.FirstBoot(ctx, req)
	if err == nil && hostcall.NeverReceived(reply) {
		// No refusal of the boot: the call may still reach the worker.
		return nil, fmt.Errorf("worker placement: worker %q has no record of first boot %q", a.Worker, req.GetOpId())
	}
	return p.answer(r, bootOf, req)(reply, err)
}

// Reservation returns what is stored of the create of generation of
// session, and whether anything is. One stored in another controller's
// name is ErrReserved, and ErrSuperseded where that controller was this
// team's at an earlier epoch.
func (p *Placer) Reservation(session string, generation int64) (Reservation, bool, error) {
	r, ok, err := p.cfg.Reservations.Load(p.cfg.Scope.key(session, generation))
	if err != nil || !ok {
		return Reservation{}, false, err
	}
	if err = p.cfg.Scope.refuses(r); err != nil {
		return Reservation{}, false, err
	}
	return r, true, nil
}

// Superseded returns what this team's controller stored of the create of
// generation of session at an earlier epoch than this one's, exactly as it
// was stored, and whether there is such a reservation. It is that
// controller's record and gives this one nothing to act under: no call
// here takes it, and nothing stores it anew. That the epoch rose says
// nothing of what the create left on its worker. A reservation of this
// controller's own is none, and one of another controller at this epoch
// or a later one is ErrReserved.
func (p *Placer) Superseded(session string, generation int64) (Reservation, bool, error) {
	r, ok, err := p.cfg.Reservations.Load(p.cfg.Scope.key(session, generation))
	if err != nil || !ok {
		return Reservation{}, false, err
	}
	if err = p.cfg.Scope.refuses(r); errors.Is(err, ErrSuperseded) {
		return r, true, nil
	}
	return Reservation{}, false, err
}

// Close closes the reservation of generation of session once its create's
// time to start has passed, and returns it as it is stored. No create
// leaves under a closed reservation, so one whose create is stored as
// never sent never reaches a worker. Before that time it closes nothing
// and is an error.
func (p *Placer) Close(session string, generation int64) (Reservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.Reservation(session, generation)
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok:
		return Reservation{}, ErrNoSelection
	case r.Closed:
		return r, nil
	case !r.Expired(p.cfg.Now()):
		return Reservation{}, errors.New("worker placement: the create's time to start has not passed")
	}
	r.Closed = true
	r.Revision++
	if err = p.cfg.Reservations.Save(r); err != nil {
		return Reservation{}, err
	}
	return r, nil
}

// Abandon closes the reservation of generation of session, whose create
// never left, whether or not its time to start has passed or was opened,
// and gives the room held for it back. No create leaves under it from then
// on. One that left, or may have, is ErrUnsettled and is not touched. Asked
// again it gives the room back again. Editors require ReleaseEditorHold.
func (p *Placer) Abandon(ctx context.Context, session string, generation int64) (Reservation, error) {
	r, err := p.abandon(session, generation, nil)
	if err != nil {
		return Reservation{}, err
	}
	if releaser, ok := p.cfg.Holder.(Releaser); ok {
		if err = releaser.Release(ctx, r.holdRequest()); err != nil {
			return Reservation{}, err
		}
	}
	return r, nil
}

// ReleaseEditorHold closes only the first, unopened placement of this
// editor. A lost hold reply still leaves the exact request on disk. A
// local close alone never confirms that the service gave the room back.
func (p *Placer) ReleaseEditorHold(ctx context.Context, want Want, spec *hostpb.HostSpec) error {
	service, ok := p.cfg.Holder.(editorReleaser)
	if !ok || p.cfg.check == nil {
		return ErrOff
	}
	if want.Kind != vmkind.Terminal || want.Generation != 1 || want.Class == "" || want.EndBy.IsZero() {
		return ErrReserved
	}
	shape, sum, err := want.vm(spec)
	if err != nil {
		return err
	}
	r, found, err := p.Reservation(want.Session, want.Generation)
	if err != nil {
		return err
	}
	if !found {
		return ErrNoSelection
	}
	q := r.Request
	if !r.Held || !r.numbered() || r.Revision < 1 || r.Boot.Seq != bootSeq ||
		q.Version != placementv1.Version || q.Session != want.Session || q.Generation != want.Generation ||
		q.Kind != string(want.Kind) || q.Class != want.Class || q.Shape != shape || q.EndBy != signed.At(want.EndBy) ||
		q.CreateID == "" || r.Spec != sum || r.ImageDigest != spec.GetImageDigest() {
		return ErrReserved
	}
	if !q.IssuedAt.IsZero() || !q.CreateBy.IsZero() || r.Create.State != "" || r.Boot.State != "" {
		return ErrUnsettled
	}
	if r.selected() {
		if r.Seq < 1 || !isReference(r.OrderRef) || !isReference(r.HoldID) {
			return ErrReserved
		}
	} else if r.Seq != 0 || r.OrderRef != "" || r.HoldID != "" {
		return ErrReserved
	}
	if err = p.cfg.Unused(ctx, p.cfg.Scope, want.Session, want.Generation); err != nil {
		return fmt.Errorf("%w: %w", ErrLane, err)
	}
	r, err = p.abandon(want.Session, want.Generation, &r)
	if err != nil {
		return err
	}
	if err = service.releaseEditorHold(ctx, r.holdRequest()); err != nil {
		return err
	}
	current, found, err := p.Reservation(want.Session, want.Generation)
	if err != nil {
		return err
	}
	if !found || current != r {
		return ErrStale
	}
	return nil
}

func (p *Placer) abandon(session string, generation int64, expected *Reservation) (Reservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.Reservation(session, generation)
	kind, _ := vmkind.WorkerSandbox(session)
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok:
		return Reservation{}, ErrNoSelection
	case expected != nil && *expected != r:
		return Reservation{}, ErrStale
	case expected == nil && (kind == vmkind.Terminal || r.Request.Kind == string(vmkind.Terminal)):
		return Reservation{}, ErrReserved
	case r.Create.State != "":
		return Reservation{}, fmt.Errorf("%w: it left, and what is stored of its answer is %q", ErrUnsettled, r.Create.State)
	case r.Closed:
		return r, nil
	}
	r.Closed = true
	r.Revision++
	return r, p.cfg.Reservations.Save(r)
}

// Settle stores that the create of generation of session made its VM, and
// returns the reservation as it is stored. It is for a create that left
// and whose answer was lost: the caller read, from the selected worker's
// own record, that exactly this create made the VM. It asks nobody, and
// stores nothing for a create that never left.
func (p *Placer) Settle(session string, generation int64) (Reservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.Reservation(session, generation)
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok || !r.selected():
		return Reservation{}, ErrNoSelection
	case !r.numbered():
		return Reservation{}, fmt.Errorf("%w: its reservation holds no calls", ErrLane)
	case r.Create.State == "":
		return Reservation{}, fmt.Errorf("%w: it never left", ErrUnsettled)
	case r.Create.State == statusDone:
		return r, nil
	}
	r.Create.State = statusDone
	r.Revision++
	if err = p.cfg.Reservations.Save(r); err != nil {
		return Reservation{}, err
	}
	return r, nil
}

func (w Want) kind() vmkind.Kind { return cmp.Or(w.Kind, vmkind.Session) }

// vm is the CPU and memory ceilings of the VM spec asks for, as the
// worker's create reads them, and the SHA-256 of spec, when w is a create
// to ask for.
func (w Want) vm(spec *hostpb.HostSpec) (placementv1.Shape, string, error) {
	shape := placementv1.Shape{CPUMillis: int64(math.Ceil(spec.GetCpuLimit() * 1000)), MemoryBytes: spec.GetMemoryLimitBytes()}
	named := false
	switch w.kind() {
	case vmkind.Session:
		named = strings.HasPrefix(w.Session, "run-")
	case vmkind.SignIn:
		named = vmkind.IsSignIn(w.Session)
	case vmkind.Terminal, vmkind.Assistant:
		kind, ok := vmkind.WorkerSandbox(w.Session)
		named = ok && kind == w.Kind && (kind != vmkind.Assistant || w.Generation == 1)
	}
	switch {
	case !named || w.Generation < 1:
		return placementv1.Shape{}, "", errors.New("worker placement: a create needs a name and generation for its VM kind")
	case shape.CPUMillis < 1 || shape.MemoryBytes < 1:
		return placementv1.Shape{}, "", errors.New("worker placement: a VM made on a worker has a CPU and a memory ceiling")
	}
	sum, err := SpecSum(spec)
	if err != nil {
		return placementv1.Shape{}, "", err
	}
	return shape, sum, nil
}

// SpecSum is the sum a Reservation keeps of the spec its create asks
// for: the SHA-256 of spec.
func SpecSum(spec *hostpb.HostSpec) (string, error) {
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("worker placement: the VM's spec: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func (s Scope) key(session string, generation int64) Key {
	return Key{Operator: s.Operator, Cell: s.Cell, Team: s.Team, Session: session, Generation: generation}
}

// refuses is nil for a reservation s's controller made itself. Any other
// is ErrReserved, and ErrSuperseded where it is of s's team at an earlier
// epoch, under whatever key: only the epoch orders a team's controllers.
func (s Scope) refuses(r Reservation) error {
	switch made := r.scope(); {
	case made == s:
		return nil
	case made.Operator == s.Operator && made.Cell == s.Cell && made.Team == s.Team && made.Epoch < s.Epoch:
		return fmt.Errorf("%w: it was made at epoch %d, and this controller is at %d", ErrSuperseded, made.Epoch, s.Epoch)
	}
	return fmt.Errorf("%w: it was made in another controller's name", ErrReserved)
}

// reserve returns the reservation of want, which it stores first where
// there is none: a create ID and two call IDs of its own, the calls'
// numbers and the window to start in, from now. A stored one is for the
// same VM, in this controller's name, with its calls. With held set a new
// reservation is of a held create, whose window is opened later.
func (p *Placer) reserve(ctx context.Context, want Want, shape placementv1.Shape, spec, imageDigest string, held bool) (Reservation, error) {
	scope := p.cfg.Scope
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.cfg.Reservations.Load(scope.key(want.Session, want.Generation))
	if err != nil {
		return Reservation{}, err
	}
	if ok {
		if err = scope.refuses(r); err != nil {
			return Reservation{}, err
		}
		q := r.Request
		switch {
		case q.Kind != string(want.kind()) || q.Class != want.Class || q.Shape != shape || !q.EndBy.Equal(signed.At(want.EndBy).Time):
			return Reservation{}, ErrReserved
		case !r.numbered():
			return Reservation{}, fmt.Errorf("%w: its reservation holds no calls", ErrLane)
		case r.Spec != spec || (r.ImageDigest != "" && r.ImageDigest != imageDigest):
			return Reservation{}, fmt.Errorf("%w: with another spec", ErrReserved)
		}
		return r, nil
	}
	if err = p.cfg.Unused(ctx, scope, want.Session, want.Generation); err != nil {
		return Reservation{}, fmt.Errorf("%w: %w", ErrLane, err)
	}
	var ids [3]string
	for i := range ids {
		id := make([]byte, 16)
		if _, err = rand.Read(id); err != nil {
			return Reservation{}, fmt.Errorf("worker placement: %w", err)
		}
		ids[i] = hex.EncodeToString(id)
	}
	now := p.cfg.Now()
	r = Reservation{
		Operator: scope.Operator, Revision: 1, Spec: spec, Held: held,
		Admit: admitSeq, Create: Call{ID: ids[1], Seq: createSeq}, Boot: Call{ID: ids[2], Seq: bootSeq},
		Request: Request{
			Version: placementv1.Version, Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Epoch: scope.Epoch,
			Session: want.Session, Generation: want.Generation, Kind: string(want.kind()), Class: want.Class, Shape: shape,
			CreateID: ids[0], IssuedAt: signed.At(now), CreateBy: signed.At(now.Add(placementv1.Life)), EndBy: signed.At(want.EndBy),
		},
	}
	// Only a checked first boot needs the digest outside the spec. Older
	// controllers reject unknown fields in joined-machine reservations.
	if p.cfg.check != nil {
		r.ImageDigest = imageDigest
	}
	if !r.Request.EndBy.After(r.Request.CreateBy.Time) {
		return Reservation{}, errors.New("worker placement: a VM ends after its create's time to start")
	}
	if held {
		r.Request.IssuedAt, r.Request.CreateBy = signed.Time{}, signed.Time{}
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
	stored.Revision++
	if err = p.cfg.Reservations.Save(stored); err != nil {
		return err
	}
	return ErrExpired
}

// keep stores the selection of r's create, the first time it is made, and
// refuses one that differs from the selection stored. hold is the name of
// a held create's hold, and empty for any other.
func (p *Placer) keep(r Reservation, worker string, seq int64, ref, hold string) (Reservation, error) {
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
	case stored.selected() && (stored.Worker != worker || stored.Seq != seq || stored.OrderRef != ref || stored.HoldID != hold):
		return Reservation{}, fmt.Errorf("%w: worker %q under order %d was selected, and now %q under order %d", ErrMoved, stored.Worker, stored.Seq, worker, seq)
	case stored.selected():
		return stored, nil
	}
	stored.Worker, stored.Seq, stored.OrderRef, stored.HoldID = worker, seq, ref, hold
	stored.Revision++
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

// renumber stores, in place of the first boot of r that its worker
// refused, a call that worker has not seen, numbered after it and after
// last, the highest number of the generation's other calls. A boot
// another caller numbered meanwhile is returned as it is stored.
func (p *Placer) renumber(r Reservation, last int64) (Reservation, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return Reservation{}, fmt.Errorf("worker placement: %w", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok, err := p.cfg.Reservations.Load(r.key())
	switch {
	case err != nil:
		return Reservation{}, err
	case !ok || stored.Operator != r.Operator || stored.Request != r.Request || stored.Worker != r.Worker:
		return Reservation{}, fmt.Errorf("%w: the reservation changed while its first boot was numbered", ErrReserved)
	case stored.Boot.State != statusRefused:
		return stored, nil
	}
	stored.Boot = Call{ID: hex.EncodeToString(id), Seq: max(stored.Boot.Seq, last) + 1}
	stored.Revision++
	if err = p.cfg.Reservations.Save(stored); err != nil {
		return Reservation{}, err
	}
	return stored, nil
}

func createOf(r *Reservation) *Call { return &r.Create }

func bootOf(r *Reservation) *Call { return &r.Boot }

// record stores state as what is known of the call of r that call
// returns. Sent is stored once, for a call that has not left before, and
// under a closed reservation only for the first boot of a create stored
// as made. An answer takes the place of Sent and of an earlier answer, but
// for one that said the call was done.
func (p *Placer) record(r Reservation, call func(*Reservation) *Call, state string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok, err := p.cfg.Reservations.Load(r.key())
	switch {
	case err != nil:
		return err
	case !ok || stored.Operator != r.Operator || stored.Request != r.Request || stored.Worker != r.Worker:
		return fmt.Errorf("%w: the reservation changed while its call was made", ErrReserved)
	case stored.Closed && state == Sent && stored.Create.State != statusDone:
		return ErrExpired
	case call(&stored).ID != call(&r).ID:
		return fmt.Errorf("%w: the call was numbered anew while it was made", ErrReserved)
	}
	c := call(&stored)
	if c.State == state || c.State == statusDone || (state == Sent && c.State != "") {
		return nil
	}
	c.State = state
	stored.Revision++
	return p.cfg.Reservations.Save(stored)
}

// answer passes on a worker's answer to req, the call of r that call
// returns, and refuses one that answers another call. An answer that says
// what became of the call is stored first: one that does not, and no
// answer, leave the call as sent.
func (p *Placer) answer(r Reservation, call func(*Reservation) *Call, req *hostpb.CallRequest) func(*hostpb.CallReply, error) (*hostpb.CallReply, error) {
	return func(reply *hostpb.CallReply, err error) (*hostpb.CallReply, error) {
		if err != nil {
			return nil, err
		}
		if reply.GetOpId() != req.GetOpId() {
			return nil, fmt.Errorf("worker placement: the worker answered call %q, not %q", reply.GetOpId(), req.GetOpId())
		}
		if status := reply.GetStatus(); status != "" && status != statusRunning {
			if err = p.record(r, call, status); err != nil {
				return nil, err
			}
		}
		return reply, nil
	}
}
