package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/internal/workerreplace"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

var (
	// ErrOff is a New of a Config that is not switched on.
	ErrOff = errors.New("worker lifecycle: sessions on workers are off")
	// ErrState is a call on a session whose placement does not allow it.
	// Nothing was asked of a worker.
	ErrState = errors.New("worker lifecycle: the session's placement does not allow that")
	// ErrUnsettled is a create or a call whose outcome on the worker is
	// not known. The session's record is as it was: the same call again
	// asks the same worker the same thing.
	ErrUnsettled = errors.New("worker lifecycle: the worker's answer is not known")
	// ErrRefused is a worker's own answer that it did not do what was
	// asked.
	ErrRefused = errors.New("worker lifecycle: the worker refused")
	// ErrNotLost is a replacement of a session whose worker nothing
	// proves lost.
	ErrNotLost = errors.New("worker lifecycle: nothing proves the session's worker lost")
)

// The causes a session leaves a worker for, as Records.UnplaceRun keeps
// them.
const (
	// CauseReleased is a release the worker confirmed.
	CauseReleased = "released"
	// CauseNotMade is a create that made no sandbox: the worker refused
	// it, or its time to start passed and its worker, if one was
	// selected, confirmed that it holds nothing of it.
	CauseNotMade = "not-made"
	// CauseNotStarted is a sandbox that was made and removed before its
	// first boot.
	CauseNotStarted = "not-started"
)

// Records is the part of *store.DB that keeps where each session's
// sandbox is and the calls made on it. Every write is kept before it
// returns, and is store.ErrConflict where the session is not as the write
// expects.
type Records interface {
	WorkerPlacement(ctx context.Context, run domain.RunID) (store.WorkerPlacement, error)
	WorkerPlacements(ctx context.Context) (map[domain.RunID]store.WorkerPlacement, error)
	ReserveWorkerGeneration(ctx context.Context, run domain.RunID, expect int64, now time.Time) (int64, error)
	PlaceRunOnWorker(ctx context.Context, run domain.RunID, generation int64, worker string, now time.Time) error
	BeginWorkerRelease(ctx context.Context, run domain.RunID, generation int64, now time.Time) error
	UnplaceRun(ctx context.Context, run domain.RunID, generation int64, cause string, now time.Time) error
	ReturnRunToServer(ctx context.Context, run domain.RunID, now time.Time) error
	UnplaceUnstartedRun(ctx context.Context, run domain.RunID, generation int64, cause string, now time.Time) error
	NextWorkerCall(ctx context.Context, run domain.RunID, generation, after int64, op string, now time.Time) (store.WorkerCall, error)
	AnswerWorkerCall(ctx context.Context, id, state, errText string, now time.Time) error
	WorkerGenerationMade(ctx context.Context, run domain.RunID) (int64, error)
	UnplaceReleasedRun(ctx context.Context, run domain.RunID, src store.WorkerReturn, now time.Time) error
	WorkerReturnOf(ctx context.Context, run domain.RunID) (store.WorkerReturn, error)
	WorkerCallCount(ctx context.Context, run domain.RunID, generation int64) (int, error)
	WorkerCallOpen(ctx context.Context, run domain.RunID, generation int64) (bool, error)
	LastWorkerCall(ctx context.Context, run domain.RunID, generation int64) (int64, error)
	WorkerCallStatus(ctx context.Context, run domain.RunID, generation int64) (store.WorkerCall, string, error)
	CancelWorkerRelease(ctx context.Context, run domain.RunID, generation int64, now time.Time) error
	// GetHost is the joined machine of that ID, and store.ErrNotFound
	// where there is none.
	GetHost(ctx context.Context, id domain.HostID) (*domain.Host, error)
	LastRunHandover(ctx context.Context, run domain.RunID) (store.Handover, error)
}

var _ Records = (*store.DB)(nil)

// Unused is workerplacement.Config.Unused over records: nil only while no
// call is recorded for generation of session.
func Unused(records Records) func(ctx context.Context, scope workerplacement.Scope, session string, generation int64) error {
	return func(ctx context.Context, _ workerplacement.Scope, session string, generation int64) error {
		n, err := records.WorkerCallCount(ctx, domain.RunID(session), generation)
		if err == nil && n != 0 {
			err = fmt.Errorf("worker lifecycle: %d calls are recorded for session %s generation %d", n, session, generation)
		}
		return err
	}
}

// Called is workerplacement.Config.Called over records: the number of the
// last call recorded for generation of session, and an error while what a
// call of it did is not known.
func Called(records Records) func(ctx context.Context, scope workerplacement.Scope, session string, generation int64) (int64, error) {
	return func(ctx context.Context, _ workerplacement.Scope, session string, generation int64) (int64, error) {
		open, err := records.WorkerCallOpen(ctx, domain.RunID(session), generation)
		if err == nil && open {
			err = fmt.Errorf("worker lifecycle: what a call on session %s generation %d did is not known", session, generation)
		}
		if err != nil {
			return 0, err
		}
		return records.LastWorkerCall(ctx, domain.RunID(session), generation)
	}
}

// Placer is the part of a controller's placement a Lifecycle uses: the
// selection, create and first boot of *workerplacement.Placer, the
// reservation it keeps of a generation, read under its own scope, and
// what it stores of a create whose time to start has passed. Superseded
// reads a reservation of an earlier epoch, which nothing here acts under.
type Placer interface {
	Select(ctx context.Context, want workerplacement.Want, spec *hostpb.HostSpec) (workerplacement.Reservation, error)
	Create(ctx context.Context, want workerplacement.Want, spec *hostpb.HostSpec) (*hostpb.CallReply, error)
	FirstBoot(ctx context.Context, session string, generation int64) (*hostpb.CallReply, error)
	Reservation(session string, generation int64) (workerplacement.Reservation, bool, error)
	Superseded(session string, generation int64) (workerplacement.Reservation, bool, error)
	Close(session string, generation int64) (workerplacement.Reservation, error)
	Abandon(ctx context.Context, session string, generation int64) (workerplacement.Reservation, error)
	Settle(session string, generation int64) (workerplacement.Reservation, error)
}

// Worker is one worker as the controller reaches it on a link it admitted
// for this controller's team, at the controller's epoch.
type Worker interface {
	workerpoint.Worker
	// Call is a pause, resume or stop of a sandbox the worker holds.
	Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error)
	// List is every sandbox the worker holds for the team of the link.
	List(ctx context.Context) (*hostpb.ListReply, error)
	// Release is workerrelease.Send on the link.
	Release(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error)
	// Thaw lifts the hold the worker keeps on the team after it lost the
	// controller or restarted.
	Thaw(ctx context.Context) error
}

// Config is what a Lifecycle is made of. Callbacks are required unless marked optional.
type Config struct {
	// On is false unless the caller sets it, and New then makes nothing.
	On    bool
	Scope workerplacement.Scope

	Records Records
	Placer  Placer
	// Reach is worker on a link admitted for Scope now, and an error
	// while there is none. It is asked before every use: no answer is
	// kept from one call to the next. residentOnly is a link kept only
	// for what the worker already runs.
	Reach func(ctx context.Context, worker string) (w Worker, residentOnly bool, err error)

	// Stage has the worker r selected make the checkout of run anew, for
	// the create r is of, and returns nil only once that worker answered
	// that it keeps it where only a create of exactly r's session,
	// generation and create ID finds it. Asked again for the same
	// reservation it stages nothing twice. It sends no create.
	Stage func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error

	// StageSaved is Stage for a session that returns from src, the
	// release its record keeps: it has the worker r selected keep the
	// state disk and the checkout that exactly that confirmed operation
	// stored, each read back whole and checked against the operation's
	// own receipts, and nothing made anew. A release it cannot find as
	// recorded, or whose stored bytes do not read back, is an error and
	// stages nothing. It deletes nothing of what was saved.
	StageSaved func(ctx context.Context, run domain.RunID, r workerplacement.Reservation, src store.WorkerReturn) error
	// StageEnvironment runs after the checkout is bound, before the
	// held worker's create window opens. A sent create is never restaged.
	StageEnvironment func(context.Context, workerplacement.Reservation, *hostpb.HostSpec) error
	// Unstage has the worker r selected discard what Stage had it keep
	// for the create r is of, and returns nil only once that worker
	// answered that it holds nothing staged for it. It is asked for a
	// create that worker itself refused, and for one whose time to start
	// has passed, whose reservation may be closed. The worker takes it
	// for exactly r's team, session, generation and create ID, and never
	// for a create it admitted or made.
	Unstage func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error
	// Made reads the record the worker r selected keeps of the create it
	// admitted for r's generation, from that worker alone, and returns
	// nil only where that record is of exactly r's statement, its create
	// ID, its epoch and the serve order it was selected under, and the
	// worker's own record says that create was answered as made, as its
	// first boot requires. An admission alone is not that: a create the
	// worker stopped during has one, and is never first started. It is
	// asked for a create that left and has no answer stored, whether or
	// not r is closed. A record of another create, none, and a worker
	// that does not answer are each an error, and prove nothing.
	Made func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error
	// LeftNothing returns nil only once r, the reservation the team's
	// controller stored for a generation of run at an earlier epoch
	// (Placer.Superseded), is shown to have left nothing on a worker:
	// its create never left and can no longer start, with nothing staged
	// for it, or the worker it selected is confirmed lost by an authority
	// of its own. It asks no worker anything under r, and stores nothing.
	// That the epoch rose is not such a showing, and anything short of
	// one is an error.
	LeftNothing func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error

	// Recovery, Points and State are those of workerpoint.Points.
	Recovery workerpoint.Recovery
	Points   workerpoint.Records
	State    workerpoint.Mapping
	// KeepLive is workerpoint.Points.KeepLive. It is not required.
	KeepLive bool

	// Admitted is what the controller kept of the create of generation
	// of run when its worker first admitted it.
	Admitted func(ctx context.Context, run domain.RunID, generation int64) (workercapture.Admitted, error)
	DB       *store.DB
	Objects  *artifact.Folder
	// Kept keeps each release operation and its confirmation.
	Kept *workerrelease.Deliveries
	// BeforeRelease optionally checks the deployment's recovery copies
	// after local approval, while the session is still held.
	BeforeRelease func(context.Context, workerrelease.Operation) error

	// Lost answers when src's worker was first found lost, the same time
	// at every call, and an error unless that worker is fenced from the
	// team now (workerreplace.Replacement). It is asked of the source
	// alone, before any destination is.
	Lost func(ctx context.Context, src workerrecovery.Session) (time.Time, error)
	// Replacement is the machine and the generation a session leaving
	// src, lost at lostAt as Lost answered, is restored on, and the rest
	// of its workerreplace.Replacement: its Reserved checks that exact
	// pair under that loss at every call. Its Fenced is set to Lost,
	// held to lostAt.
	Replacement func(ctx context.Context, src workerrecovery.Session, lostAt time.Time) (workerrecovery.Target, workerreplace.Replacement, error)

	// Routed has the streams a sandbox opens to this controller taken
	// for generation of run from worker, and from no other machine or
	// generation, from what the controller itself kept for that
	// generation. It is asked just before the first boot and before each
	// later boot; asked again it changes nothing. Ended stops that for a
	// sandbox that stopped and may boot again, and Released for one that
	// is gone from its worker, each for exactly that generation: a newer
	// generation's is left as it is.
	//
	// HandedOver moves what was kept for generation from, which a
	// handover the controller's records hold moved the session off, to
	// generation to, so that Routed serves the destination from it. It
	// is asked before Routed and never after a Released of from; asked
	// again for the same handover it changes nothing.
	Routed     func(ctx context.Context, run domain.RunID, worker string, generation int64) error
	HandedOver func(ctx context.Context, run domain.RunID, from, to int64) error
	Ended      func(ctx context.Context, run domain.RunID, generation int64) error
	Released   func(ctx context.Context, run domain.RunID, generation int64) error

	// Held reports whether err is a worker's answer that it holds the
	// team and so did not take the call (linkwire.IsTeamHeld).
	Held func(err error) bool

	Now func() time.Time
}

// Lifecycle orders the lives of one controller's sessions on workers.
type Lifecycle struct {
	cfg    Config
	points workerpoint.Points

	mu sync.Mutex
	// busy is the sessions an operation holds.
	busy map[domain.RunID]*holding
}

// New returns the Lifecycle of cfg. It asks nothing of anybody.
func New(cfg Config) (*Lifecycle, error) {
	if !cfg.On {
		return nil, ErrOff
	}
	switch {
	case cfg.Records == nil || cfg.Placer == nil || cfg.Reach == nil || cfg.Stage == nil || cfg.Unstage == nil || cfg.StageSaved == nil || cfg.Made == nil || cfg.LeftNothing == nil || cfg.Held == nil || cfg.Routed == nil || cfg.HandedOver == nil || cfg.Ended == nil || cfg.Released == nil ||
		cfg.Recovery == nil || cfg.Points == nil || cfg.Admitted == nil || cfg.DB == nil || cfg.Objects == nil || cfg.Kept == nil ||
		cfg.Lost == nil || cfg.Replacement == nil || cfg.Now == nil:
		return nil, errors.New("worker lifecycle: incomplete configuration")
	case cfg.Scope.Operator == "" || cfg.Scope.Team == "" || cfg.Scope.Epoch < 1:
		return nil, errors.New("worker lifecycle: a lifecycle is of an operator's team, at an epoch that starts at 1")
	}
	l := &Lifecycle{cfg: cfg, busy: map[domain.RunID]*holding{}}
	l.points = workerpoint.Points{
		Recovery: cfg.Recovery, Records: cfg.Points, State: cfg.State, Now: cfg.Now, KeepLive: cfg.KeepLive,
		Reach: func(ctx context.Context, worker string) (workerpoint.Worker, error) { return l.reach(ctx, worker) },
		Hold:  l.kept,
	}
	return l, nil
}

func (l *Lifecycle) reach(ctx context.Context, worker string) (Worker, error) {
	w, _, err := l.cfg.Reach(ctx, worker)
	if err != nil {
		return nil, fmt.Errorf("worker lifecycle: reach worker %s: %w", worker, err)
	}
	return w, nil
}

type heldKey struct{}

// holding is one operation's hold of a session. giveUp is set for a save
// nobody asked for, which ends when any other operation wants the session.
type holding struct {
	giveUp context.CancelFunc
	done   chan struct{}
}

// hold takes run for one operation, against every other operation of this
// Lifecycle on it. A session another operation holds is refused, and
// nothing waits, except for a Save: that is ended, and stores nothing.
func (l *Lifecycle) hold(ctx context.Context, run domain.RunID) (context.Context, func(), error) {
	for {
		held, release := l.take(run, nil)
		switch {
		case held == nil:
			return context.WithValue(ctx, heldKey{}, run), release, nil
		case held.giveUp == nil:
			return nil, nil, fmt.Errorf("%w: session %s has another operation under way", ErrState, run)
		}
		held.giveUp()
		select {
		case <-held.done:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

// take holds run and answers what ends the hold, or answers the hold run
// is under already.
func (l *Lifecycle) take(run domain.RunID, giveUp context.CancelFunc) (held *holding, release func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if held = l.busy[run]; held != nil {
		return held, nil
	}
	mine := &holding{giveUp: giveUp, done: make(chan struct{})}
	l.busy[run] = mine
	return nil, func() {
		l.mu.Lock()
		delete(l.busy, run)
		l.mu.Unlock()
		close(mine.done)
	}
}

// kept is the Hold of the Lifecycle's Points: it answers only inside the
// operation that holds run, so a point and a release are taken under the
// one hold of the operation that asks for them.
func (l *Lifecycle) kept(ctx context.Context, run domain.RunID) (func(), error) {
	if held, _ := ctx.Value(heldKey{}).(domain.RunID); held != run || run == "" {
		return nil, fmt.Errorf("%w: session %s is not held by this operation", ErrState, run)
	}
	return func() {}, nil
}

// Create makes, and does not start, the sandbox of run on a worker the
// placer selects, and returns the session's placement once that worker
// answered that it made it. spec, class and endBy are the same at every
// attempt of a generation.
//
// The generation is reserved in the session's record before anything is
// asked, and the session's checkout is staged on the selected worker
// before the create is sent. A create that fails or is not answered leaves the session
// placing: the same Create asks again for the same generation, and never
// for another. A create the worker refused, and one whose time to start
// passed before any worker was selected, made no sandbox: the session is
// unplaced again with the generation used, and the error says why. Past
// its time to start with a worker selected, a create is asked of nobody
// again: the session is placed on that worker's own record of exactly that
// create, unplaced once the worker confirmed that it holds nothing of it,
// and placing until one of the two is known.
//
// A generation the team's controller reserved at an earlier epoch is
// never asked for under that reservation. The session stays placing
// until that create is shown to have left nothing, and is then unplaced
// with the generation used, as for a create that made no sandbox.
func (l *Lifecycle) Create(ctx context.Context, run domain.RunID, spec *hostpb.HostSpec, class string, endBy time.Time) (store.WorkerPlacement, error) {
	return l.create(ctx, run, spec, class, endBy, fresh, 0)
}

// Make is Create for a session no worker ever made a sandbox of and
// Return for every other, chosen from the session's record under the
// operation's own hold. A session whose record does not bear a return out
// is refused as Return refuses it: nothing is made anew for it.
//
// generation is the generation its caller takes the sandbox to be of. It
// is compared with the session's record under the hold, before anything
// is reserved, asked or sent: a caller whose generation the record has
// left behind, or not reached, does nothing.
func (l *Lifecycle) Make(ctx context.Context, run domain.RunID, generation int64, spec *hostpb.HostSpec, class string, endBy time.Time) (store.WorkerPlacement, error) {
	return l.create(ctx, run, spec, class, endBy, byRecord, generation)
}

// Route takes the streams of run's placed sandbox, as a boot does first.
// A sandbox the session was handed over to, as the store's record of the
// handover says, has them served from what its last generation kept. It is for a session whose sandbox is up and whose
// streams could not be taken then, as after a handover: nothing else is
// asked or changed.
func (l *Lifecycle) Route(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return err
	}
	h, err := l.cfg.Records.LastRunHandover(ctx, run)
	switch {
	case err == nil && h.ToMachine == p.Worker && h.ToGeneration == p.Generation:
		return l.handedOver(ctx, run, h.FromGeneration, p)
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return err
	}
	return l.routed(ctx, run, p)
}

func (l *Lifecycle) handedOver(ctx context.Context, run domain.RunID, from int64, p store.WorkerPlacement) error {
	if err := l.cfg.HandedOver(ctx, run, from, p.Generation); err != nil {
		return fmt.Errorf("%w: carry the streams of session %s from generation %d to %d: %w", ErrUnsettled, run, from, p.Generation, err)
	}
	return l.routed(ctx, run, p)
}

// EndStreams stops the streams of run's stopped sandbox, as Stop does,
// for a Stop that could not. It asks the worker first: a sandbox that is
// up, or that its worker does not list, keeps its streams.
func (l *Lifecycle) EndStreams(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return err
	}
	worker, err := l.reach(ctx, p.Worker)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsettled, err)
	}
	reply, err := worker.List(ctx)
	if err != nil {
		return fmt.Errorf("%w: list worker %s: %w", ErrUnsettled, p.Worker, err)
	}
	for _, vm := range reply.GetVms() {
		if vm.GetRunId() == string(run) && vm.GetGeneration() == p.Generation && vm.GetBooted() && (vm.GetExited() || !vm.GetUnitActive()) {
			return l.cfg.Ended(ctx, run, p.Generation)
		}
	}
	return fmt.Errorf("%w: worker %s does not list the sandbox of session %s generation %d as stopped", ErrState, p.Worker, run, p.Generation)
}

// Return makes, and does not start, the next sandbox of run, a session
// whose last sandbox left its worker by a release that worker confirmed,
// from what that release stored: the state disk and the checkout of
// exactly the confirmed operation the session's record keeps. It is
// Create in every other respect, and the worker may be the one the
// session left. A session that never had a sandbox, one no release of
// which was confirmed, and one whose record of it is not of the newest
// generation a worker made are refused before anything is reserved.
func (l *Lifecycle) Return(ctx context.Context, run domain.RunID, spec *hostpb.HostSpec, class string, endBy time.Time) (store.WorkerPlacement, error) {
	return l.create(ctx, run, spec, class, endBy, fromRelease, 0)
}

// The sources a sandbox's checkout and state are made from.
const (
	fresh = iota
	fromRelease
	byRecord
)

func (l *Lifecycle) create(ctx context.Context, run domain.RunID, spec *hostpb.HostSpec, class string, endBy time.Time, source int, expect int64) (store.WorkerPlacement, error) {
	none := store.WorkerPlacement{}
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return none, err
	}
	defer release()
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	// Only a session no worker ever made a sandbox of has its checkout
	// made anew. One that had a sandbox returns from what was saved of
	// it, which is not this path: unplaced alone does not say fresh.
	made, err := l.cfg.Records.WorkerGenerationMade(ctx, run)
	if err != nil {
		return none, err
	}
	if _, next := machineOf(p); expect != 0 && expect != next {
		return none, fmt.Errorf("%w: session %s is at generation %d, %s, and the call is of generation %d", ErrState, run, p.Generation, p.State, expect)
	}
	saved := source == fromRelease || source == byRecord && made != 0
	var src store.WorkerReturn
	switch {
	case p.State == store.WorkerPlaced:
	case !saved && made != 0:
		return none, fmt.Errorf("%w: session %s had a sandbox at generation %d, and its return from what was saved is not a new create", ErrState, run, made)
	case saved && made == 0:
		return none, fmt.Errorf("%w: session %s never had a sandbox to return from", ErrState, run)
	case saved:
		if src, err = l.cfg.Records.WorkerReturnOf(ctx, run); errors.Is(err, store.ErrNotFound) {
			return none, fmt.Errorf("%w: no release of session %s was confirmed", ErrState, run)
		}
		if err != nil {
			return none, err
		}
		if src.Generation != made {
			return none, fmt.Errorf("%w: session %s was released at generation %d, and a worker made generation %d since", ErrState, run, src.Generation, made)
		}
	}
	switch p.State {
	case store.WorkerUnplaced:
		if p.Generation, err = l.cfg.Records.ReserveWorkerGeneration(ctx, run, p.Generation, l.cfg.Now()); err != nil {
			return none, err
		}
		p.State = store.WorkerPlacing
	case store.WorkerPlacing:
	case store.WorkerPlaced:
		return p, nil
	default:
		return none, fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	want := workerplacement.Want{Session: string(run), Generation: p.Generation, Class: class, EndBy: endBy}
	// The worker is selected and the session's checkout staged on it, and
	// that staging kept there, before the create leaves: the same
	// reservation at every attempt, so one worker is selected and staged.
	//
	// A create that may have left already is only sent again: its worker
	// may hold the sandbox, where a second stage would be refused, and
	// nothing staged for it is touched until that worker answers.
	r, reserved, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		return l.superseded(ctx, run, p, err)
	}
	if err != nil {
		return p, fmt.Errorf("%w: read the create of session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
	}
	sent := reserved && r.Create.State != ""
	// Asked again past its time to start, the placer would close the
	// reservation and send nothing.
	if sent && r.Expired(l.cfg.Now()) {
		return l.late(ctx, run, p, r, workerplacement.ErrExpired)
	}
	if !sent {
		chosen, stageErr := l.cfg.Placer.Select(ctx, want, spec)
		if errors.Is(stageErr, workerplacement.ErrExpired) {
			return l.expired(ctx, run, p, stageErr)
		}
		if reserved && errors.Is(stageErr, workerplacement.ErrReserved) {
			// Reserved by a start that failed, for what a server of an
			// earlier release asked for. No clock ends a held reservation,
			// so nothing could ever be made of this generation.
			if err = l.unasked(ctx, run, p, "its create never left"); err != nil {
				return p, fmt.Errorf("%w: give up generation %d of session %s: %w", ErrUnsettled, p.Generation, run, err)
			}
			return none, fmt.Errorf("%w: %w", vm.ErrGivenUp, stageErr)
		}
		if stageErr == nil && chosen.Worker == "" {
			stageErr = errors.New("the placer selected no worker")
		}
		switch {
		case stageErr != nil:
		case saved:
			stageErr = l.cfg.StageSaved(ctx, run, chosen, src)
		default:
			stageErr = l.cfg.Stage(ctx, run, chosen)
		}
		if stageErr == nil && l.cfg.StageEnvironment != nil {
			stageErr = l.cfg.StageEnvironment(ctx, chosen, spec)
		}
		if stageErr != nil {
			return p, fmt.Errorf("%w: stage session %s generation %d: %w", ErrUnsettled, run, p.Generation, stageErr)
		}
	}
	reply, err := l.cfg.Placer.Create(ctx, want, spec)
	if errors.Is(err, workerplacement.ErrExpired) {
		return l.expired(ctx, run, p, err)
	}
	if err != nil {
		return p, fmt.Errorf("%w: create session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
	}
	switch status := reply.GetStatus(); {
	case status == hostcall.StatusDone:
	case status == hostcall.StatusRefused && !hostcall.NeverReceived(reply):
		return l.refused(ctx, run, p, fmt.Errorf("%w to create session %s generation %d: %s", ErrRefused, run, p.Generation, reply.GetError()))
	default:
		return p, fmt.Errorf("%w: create session %s generation %d: %s: %s", ErrUnsettled, run, p.Generation, status, reply.GetError())
	}
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err == nil && (!ok || r.Worker == "") {
		err = errors.New("the placer answered a create it keeps no selection for")
	}
	if err == nil {
		err = l.cfg.Records.PlaceRunOnWorker(ctx, run, p.Generation, r.Worker, l.cfg.Now())
	}
	if err != nil {
		return p, fmt.Errorf("%w: record the worker of session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
	}
	return store.WorkerPlacement{State: store.WorkerPlaced, Worker: r.Worker, Generation: p.Generation}, nil
}

// routed is nil once the streams of a placed session are taken. A failure
// leaves the session placed and its sandbox as it is, and is an error:
// the boot it came before is not sent, and the same call asks again.
func (l *Lifecycle) routed(ctx context.Context, run domain.RunID, p store.WorkerPlacement) error {
	if err := l.cfg.Routed(ctx, run, p.Worker, p.Generation); err != nil {
		return fmt.Errorf("%w: take the streams of session %s generation %d on %s: %w", ErrUnsettled, run, p.Generation, p.Worker, err)
	}
	return nil
}

// superseded answers a create whose generation the team's controller
// reserved at an earlier epoch. Nothing is selected, staged, sent, closed
// or settled under that reservation, and it stays as it was stored: the
// session is unplaced with the generation used only once leftNothing
// shows that the earlier create left nothing, and is placing until then.
func (l *Lifecycle) superseded(ctx context.Context, run domain.RunID, p store.WorkerPlacement, cause error) (store.WorkerPlacement, error) {
	if err := l.leftNothing(ctx, run, p); err != nil {
		return p, fmt.Errorf("%w: session %s generation %d: %w", ErrUnsettled, run, p.Generation, errors.Join(cause, err))
	}
	return l.notMade(ctx, run, p, cause)
}

// leftNothing is nil once the create the team's controller reserved for
// p's generation of run at an earlier epoch is shown to have left
// nothing, as Config.LeftNothing shows it.
func (l *Lifecycle) leftNothing(ctx context.Context, run domain.RunID, p store.WorkerPlacement) error {
	r, ok, err := l.cfg.Placer.Superseded(string(run), p.Generation)
	switch {
	case err != nil:
		return err
	case !ok:
		return errors.New("the reservation changed while it was read")
	}
	return l.cfg.LeftNothing(ctx, run, r)
}

// reserved is what is kept of the create of run's placed sandbox, for
// the calls that take the sandbox off its worker: its stop, its points
// and its release. A reservation the team's controller stored at an
// earlier epoch is read for them as it was stored, and only once
// Config.Admitted answered for exactly that generation. Nothing is
// created, first started, booted, staged or discarded under it.
func (l *Lifecycle) reserved(ctx context.Context, run domain.RunID, p store.WorkerPlacement) (workerplacement.Reservation, bool, error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if !errors.Is(err, workerplacement.ErrSuperseded) {
		return r, ok, err
	}
	if _, admitErr := l.cfg.Admitted(ctx, run, p.Generation); admitErr != nil {
		return workerplacement.Reservation{}, false, fmt.Errorf("%w: %w", err, admitErr)
	}
	return l.cfg.Placer.Superseded(string(run), p.Generation)
}

// expired answers a create asked for past its time to start. With no
// worker selected nothing was ever sent to one.
func (l *Lifecycle) expired(ctx context.Context, run domain.RunID, p store.WorkerPlacement, cause error) (store.WorkerPlacement, error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err != nil {
		return p, fmt.Errorf("%w: %w", ErrUnsettled, errors.Join(cause, err))
	}
	if ok {
		return l.late(ctx, run, p, r, cause)
	}
	return l.notMade(ctx, run, p, cause)
}

// late answers a create past its time to start with what settle
// reads of its reservation.
func (l *Lifecycle) late(ctx context.Context, run domain.RunID, p store.WorkerPlacement, r workerplacement.Reservation, cause error) (store.WorkerPlacement, error) {
	now, note, err := l.settle(ctx, run, p, r, newWorkerLists())
	switch {
	case err != nil:
		return p, fmt.Errorf("%w: %w", ErrUnsettled, errors.Join(cause, err))
	case now.State == store.WorkerPlaced:
		return now, nil
	case now.State == store.WorkerUnplaced:
		return now, cause
	}
	return p, fmt.Errorf("%w: session %s generation %d: %s: %w", ErrUnsettled, run, p.Generation, note, cause)
}

// settle moves run, placing at p with reservation r, only on
// what is kept or what the selected worker says of exactly r's create, and
// returns the session's placement with a note of what was read.
//
// A create stored as made places the session. So does one that left with
// no answer stored, once the worker lists the sandbox whole and its own
// record is of that create, which is then stored as the create's answer.
// A create that never left before its time to start unplaces the session
// once the worker confirmed that it holds nothing of it. So does one that
// left, but only where the worker answered a list with no sandbox of the
// session, past the time a worker within the clock tolerance of this
// controller still admits the statement. Everything else, and every
// silence, leaves the session placing.
func (l *Lifecycle) settle(ctx context.Context, run domain.RunID, p store.WorkerPlacement, r workerplacement.Reservation, lists workerLists) (store.WorkerPlacement, string, error) {
	now := l.cfg.Now()
	switch {
	case r.Worker == "" && (r.Create.State != "" || !r.Expired(now)):
		return p, "no worker is selected yet", nil
	case r.Worker == "":
		return l.discard(ctx, run, p, r, "no worker was selected before the create's time to start had passed")
	case r.Create.State == hostcall.StatusDone:
		return l.place(ctx, run, p, r.Worker, "its create was answered as made")
	case r.Create.State == "" && !r.Expired(now):
		return p, fmt.Sprintf("its create was not sent to worker %s yet", r.Worker), nil
	case r.Create.State == "":
		return l.discard(ctx, run, p, r, "its create was never sent before its time to start had passed")
	}
	vms, err := l.listed(ctx, r.Worker, lists)
	if err != nil {
		return p, fmt.Sprintf("worker %s did not answer: %v", r.Worker, err), nil
	}
	// A sandbox of the session that its worker lists is never discarded
	// from here, whatever its record says.
	if vm, ok := vms[string(run)]; ok {
		if vm.GetGeneration() != p.Generation || vm.GetPartial() {
			return p, fmt.Sprintf("worker %s lists a sandbox of the session that is not generation %d made whole", r.Worker, p.Generation), nil
		}
		if err = l.cfg.Made(ctx, run, r); err != nil {
			return p, fmt.Sprintf("worker %s lists the sandbox, and its record does not show that this create made it: %v", r.Worker, err), nil
		}
		if _, err = l.cfg.Placer.Settle(string(run), p.Generation); err != nil {
			return p, "", err
		}
		return l.place(ctx, run, p, r.Worker, fmt.Sprintf("worker %s's own record is of the sandbox its create made", r.Worker))
	}
	if !now.After(r.Request.CreateBy.Add(2 * signed.ClockTolerance)) {
		return p, fmt.Sprintf("worker %s does not list the sandbox of a create it may still take", r.Worker), nil
	}
	return l.discard(ctx, run, p, r, fmt.Sprintf("its create left and worker %s lists no sandbox of it", r.Worker))
}

func (l *Lifecycle) place(ctx context.Context, run domain.RunID, p store.WorkerPlacement, worker, note string) (store.WorkerPlacement, string, error) {
	if err := l.cfg.Records.PlaceRunOnWorker(ctx, run, p.Generation, worker, l.cfg.Now()); err != nil {
		return p, "", err
	}
	return store.WorkerPlacement{State: store.WorkerPlaced, Worker: worker, Generation: p.Generation}, note, nil
}

// discard unplaces run once the worker of r confirmed that it holds
// nothing of r's create. A create that never left has its reservation
// closed first, so that none leaves after the worker answered.
func (l *Lifecycle) discard(ctx context.Context, run domain.RunID, p store.WorkerPlacement, r workerplacement.Reservation, why string) (store.WorkerPlacement, string, error) {
	if r.Create.State == "" {
		closed, err := l.cfg.Placer.Close(string(run), p.Generation)
		if err == nil && (closed.Worker != r.Worker || closed.Request != r.Request || closed.Create.State != "") {
			err = errors.New("worker lifecycle: the reservation changed while its create was settled")
		}
		if err != nil {
			return p, "", err
		}
		r = closed
		// Closure and release are separate writes. Retry the release even
		// if the worker's name was never stored.
		if r.Held {
			if _, err = l.cfg.Placer.Abandon(ctx, string(run), p.Generation); err != nil {
				return p, "", err
			}
		}
	}
	if r.Worker != "" {
		if err := l.cfg.Unstage(ctx, run, r); err != nil {
			return p, fmt.Sprintf("%s, and worker %s did not confirm that it holds nothing of it: %v", why, r.Worker, err), nil
		}
		why = fmt.Sprintf("%s, and worker %s confirmed that it holds nothing of it", why, r.Worker)
	}
	if err := l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseNotMade, l.cfg.Now()); err != nil {
		return p, "", err
	}
	return store.WorkerPlacement{State: store.WorkerUnplaced, Generation: p.Generation}, why, nil
}

// refused answers a create its selected worker refused: the worker made
// nothing, so what was staged there for it is discarded, and only then is
// the session unplaced. While the discard is not confirmed the session
// stays placing, and the same Create comes here again.
func (l *Lifecycle) refused(ctx context.Context, run domain.RunID, p store.WorkerPlacement, cause error) (store.WorkerPlacement, error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err == nil && (!ok || r.Worker == "") {
		err = errors.New("the placer keeps no selection for a create a worker refused")
	}
	if err == nil {
		err = l.cfg.Unstage(ctx, run, r)
	}
	if err != nil {
		return p, fmt.Errorf("%w: discard what was staged for session %s generation %d: %w", ErrUnsettled, run, p.Generation, errors.Join(cause, err))
	}
	return l.notMade(ctx, run, p, cause)
}

func (l *Lifecycle) notMade(ctx context.Context, run domain.RunID, p store.WorkerPlacement, cause error) (store.WorkerPlacement, error) {
	if err := l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseNotMade, l.cfg.Now()); err != nil {
		return p, fmt.Errorf("%w: %w", ErrUnsettled, errors.Join(cause, err))
	}
	return store.WorkerPlacement{State: store.WorkerUnplaced, Generation: p.Generation}, cause
}

// FirstBoot starts the sandbox Create made for run, once, after its
// streams are taken. A sandbox whose
// worker is kept only for what it already runs first starts nothing.
func (l *Lifecycle) FirstBoot(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return err
	}
	if err = l.routed(ctx, run, p); err != nil {
		return err
	}
	reply, err := l.cfg.Placer.FirstBoot(ctx, string(run), p.Generation)
	if err != nil {
		return fmt.Errorf("%w: first boot of session %s generation %d: %w", ErrUnsettled, run, p.Generation, err)
	}
	return answered("boot", run, p, reply)
}

// placed is run's placement while it is placed.
func (l *Lifecycle) placed(ctx context.Context, run domain.RunID) (store.WorkerPlacement, error) {
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return store.WorkerPlacement{}, err
	}
	if p.State != store.WorkerPlaced || p.Worker == "" || p.Generation < 1 {
		return store.WorkerPlacement{}, fmt.Errorf("%w: session %s is %s", ErrState, run, p.State)
	}
	return p, nil
}

// settled reports whether reply says what became of a call: done, failed
// or refused as received.
func settled(reply *hostpb.CallReply) bool {
	switch reply.GetStatus() {
	case hostcall.StatusDone, hostcall.StatusFailed:
		return true
	case hostcall.StatusRefused:
		return !hostcall.NeverReceived(reply)
	}
	return false
}

// answered is nil for a worker's answer that op was done.
func answered(op string, run domain.RunID, p store.WorkerPlacement, reply *hostpb.CallReply) error {
	status := reply.GetStatus()
	switch {
	case status == hostcall.StatusDone:
		return nil
	case settled(reply):
		return fmt.Errorf("%w to %s session %s generation %d on %s: %s: %s", ErrRefused, op, run, p.Generation, p.Worker, status, reply.GetError())
	}
	return fmt.Errorf("%w: %s session %s generation %d on %s: %s: %s", ErrUnsettled, op, run, p.Generation, p.Worker, status, reply.GetError())
}

// session is run as workerpoint takes it, from the controller's records
// alone.
func (l *Lifecycle) session(ctx context.Context, run domain.RunID, p store.WorkerPlacement) (workerpoint.Session, error) {
	r, ok, err := l.reserved(ctx, run, p)
	if err != nil {
		return workerpoint.Session{}, err
	}
	return l.sessionOf(run, p, r, ok)
}

// releasing is session for a release already begun, from what the
// controller stored alone: the worker may have removed the sandbox, and
// then answers nothing of its create. A reservation of an earlier epoch
// is read as it was stored, only to tell whether the operation kept for
// the release is of its create; Config.Admitted answered for it before
// that operation was kept.
func (l *Lifecycle) releasing(run domain.RunID, p store.WorkerPlacement) (workerpoint.Session, error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		r, ok, err = l.cfg.Placer.Superseded(string(run), p.Generation)
		if err == nil && ok && r.Request.Controller != l.cfg.Scope.Controller {
			return workerpoint.Session{}, fmt.Errorf("%w: another controller made generation %d of session %s", workerplacement.ErrReserved, p.Generation, run)
		}
	}
	if err != nil {
		return workerpoint.Session{}, err
	}
	return l.sessionOf(run, p, r, ok)
}

func (l *Lifecycle) sessionOf(run domain.RunID, p store.WorkerPlacement, r workerplacement.Reservation, ok bool) (workerpoint.Session, error) {
	if !ok || r.Worker != p.Worker || r.Request.CreateID == "" {
		return workerpoint.Session{}, fmt.Errorf("worker lifecycle: no create is kept for session %s generation %d on %s", run, p.Generation, p.Worker)
	}
	return workerpoint.Session{
		Session:  workerrecovery.Session{Team: l.cfg.Scope.Team, Worker: p.Worker, Run: run, Generation: p.Generation},
		CreateID: r.Request.CreateID, Epoch: l.cfg.Scope.Epoch,
	}, nil
}

// call sends op, a pause, resume, stop or later boot, for run's sandbox.
// The call is recorded before it leaves, numbered after the generation's
// earlier calls and its first boot, and is the same call at every attempt
// until an answer that says what became of it is recorded.
//
// A worker that stopped during a call answers that call as interrupted
// for ever, and it may have run. That answer is recorded, and the same op
// is sent once more as a new call under the next number, as
// hostcall.After has it: its answer says what the sandbox became. Until an
// op is answered otherwise the records keep the generation open, for that
// op alone.
func (l *Lifecycle) call(ctx context.Context, run domain.RunID, op string) (store.WorkerPlacement, error) {
	p, err := l.placed(ctx, run)
	if err != nil {
		return store.WorkerPlacement{}, err
	}
	worker, err := l.reach(ctx, p.Worker)
	if err != nil {
		return p, err
	}
	r, _, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	// A sandbox of an earlier epoch is stopped, to be taken off its
	// worker, and never booted, paused or resumed.
	if op == "stop" && errors.Is(err, workerplacement.ErrSuperseded) {
		r, _, err = l.reserved(ctx, run, p)
	}
	if err != nil {
		return p, err
	}
	var reply *hostpb.CallReply
	for range 2 {
		var c store.WorkerCall
		if c, err = l.cfg.Records.NextWorkerCall(ctx, run, p.Generation, r.Boot.Seq, op, l.cfg.Now()); err != nil {
			return p, err
		}
		req := &hostpb.CallRequest{OpId: c.ID, RunId: string(run), Generation: p.Generation, Seq: c.Seq, Op: op}
		reply, err = worker.Call(ctx, req)
		// A held team did not take the call: once the worker thawed it, the
		// same call is sent again. Held a second time, it stays unanswered.
		if err != nil && l.cfg.Held(err) {
			if err = worker.Thaw(ctx); err == nil {
				reply, err = worker.Call(ctx, req)
			}
		}
		if err == nil && reply.GetOpId() != c.ID {
			err = fmt.Errorf("the worker answered call %q, not %q", reply.GetOpId(), c.ID)
		}
		if err != nil {
			return p, fmt.Errorf("%w: %s session %s generation %d on %s: %w", ErrUnsettled, op, run, p.Generation, p.Worker, err)
		}
		interrupted := reply.GetStatus() == hostcall.StatusInterrupted
		if settled(reply) || interrupted {
			if err = l.cfg.Records.AnswerWorkerCall(ctx, c.ID, reply.GetStatus(), reply.GetError(), l.cfg.Now()); err != nil {
				return p, fmt.Errorf("%w: record the answer to %s of session %s: %w", ErrUnsettled, op, run, err)
			}
		}
		if !interrupted {
			break
		}
	}
	return p, answered(op, run, p, reply)
}

// Pause pauses run's sandbox and stores the recovery point a pause owes.
// An error after the pause leaves the sandbox paused and the point owed:
// Point, with workerpoint.Points.Paused, stores it.
func (l *Lifecycle) Pause(ctx context.Context, run domain.RunID) (artifact.Point, error) {
	return l.callThenPoint(ctx, run, "pause", l.points.Paused)
}

// Stop stops run's sandbox and stores its state disk as a point. A
// sandbox its worker keeps up for the work on its checkout is not read
// here: its point is the release's, and the error says so.
func (l *Lifecycle) Stop(ctx context.Context, run domain.RunID) (artifact.Point, error) {
	return l.callThenPoint(ctx, run, "stop", l.points.Stopped)
}

func (l *Lifecycle) callThenPoint(ctx context.Context, run domain.RunID, op string, point func(context.Context, workerpoint.Session) (artifact.Point, error)) (artifact.Point, error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return artifact.Point{}, err
	}
	defer release()
	p, err := l.call(ctx, run, op)
	if err != nil {
		return artifact.Point{}, err
	}
	// The stopped sandbox's streams are stopped, and its point is taken
	// whether or not that succeeded: both are owed.
	var ended error
	if op == "stop" {
		if ended = l.cfg.Ended(ctx, run, p.Generation); ended != nil {
			ended = fmt.Errorf("%w: stop the streams of session %s generation %d: %w", ErrUnsettled, run, p.Generation, ended)
		}
	}
	taken, err := l.takePoint(ctx, run, p, point)
	return taken, errors.Join(err, ended)
}

func (l *Lifecycle) takePoint(ctx context.Context, run domain.RunID, p store.WorkerPlacement, point func(context.Context, workerpoint.Session) (artifact.Point, error)) (artifact.Point, error) {
	s, err := l.session(ctx, run, p)
	if err != nil {
		return artifact.Point{}, err
	}
	return point(ctx, s)
}

// Resume resumes run's paused sandbox on the worker that holds it. It
// asks no placer, and a link kept only for what the worker already runs
// carries it.
func (l *Lifecycle) Resume(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	_, err = l.call(ctx, run, "resume")
	return err
}

// Boot starts run's stopped sandbox again on the worker that holds it, as
// a numbered call like a resume: it asks no placer. A sandbox that never
// started is FirstBoot's, and is refused here. The sandbox's wake moves
// with the boot, so a point taken of it stopped no longer allows a
// release.
func (l *Lifecycle) Boot(ctx context.Context, run domain.RunID) error {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return err
	}
	started, err := l.started(run, p)
	if err != nil {
		return err
	}
	if !started {
		return fmt.Errorf("%w: session %s generation %d never started", ErrState, run, p.Generation)
	}
	if err = l.routed(ctx, run, p); err != nil {
		return err
	}
	_, err = l.call(ctx, run, "boot")
	return err
}

// started reports whether the first boot of run's generation is recorded
// as done.
func (l *Lifecycle) started(run domain.RunID, p store.WorkerPlacement) (bool, error) {
	r, ok, err := l.cfg.Placer.Reservation(string(run), p.Generation)
	if err != nil {
		return false, err
	}
	return ok && r.Worker == p.Worker && r.Boot.State == hostcall.StatusDone, nil
}

// Point stores a point of run's sandbox with no call before it: the
// optional point of a running sandbox (workerpoint.Points.Live), the
// point a pause still owes (Paused) or a stop's (Stopped).
func (l *Lifecycle) Point(ctx context.Context, run domain.RunID, take func(workerpoint.Points, context.Context, workerpoint.Session) (artifact.Point, error)) (artifact.Point, error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return artifact.Point{}, err
	}
	defer release()
	p, err := l.placed(ctx, run)
	if err != nil {
		return artifact.Point{}, err
	}
	s, err := l.session(ctx, run, p)
	if err != nil {
		return artifact.Point{}, err
	}
	return take(l.points, ctx, s)
}
