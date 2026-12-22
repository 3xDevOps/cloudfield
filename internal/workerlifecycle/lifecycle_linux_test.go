package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workercapture"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
	"github.com/3xDevOps/cloudfield/internal/workerpoint"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	"github.com/3xDevOps/cloudfield/internal/workerreplace"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const testRun = domain.RunID("run-0000000001")

var testNow = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// records is Records in memory, with the store's rules for each write.
type records struct {
	placements map[domain.RunID]store.WorkerPlacement
	causes     []string
	calls      []store.WorkerCall
	open       bool
	// made is the newest generation a worker made.
	made int64
	// handover is the newest handover recorded.
	handover *store.Handover
	// source is the confirmed release the session returns from.
	source *store.WorkerReturn
	// host is the ID of the one joined machine.
	host domain.HostID
}

func (r *records) WorkerPlacement(_ context.Context, run domain.RunID) (store.WorkerPlacement, error) {
	p, ok := r.placements[run]
	if !ok {
		return store.WorkerPlacement{}, store.ErrNotFound
	}
	return p, nil
}

func (r *records) WorkerPlacements(context.Context) (map[domain.RunID]store.WorkerPlacement, error) {
	held := map[domain.RunID]store.WorkerPlacement{}
	for run, p := range r.placements {
		if p.State != store.WorkerUnplaced {
			held[run] = p
		}
	}
	return held, nil
}

func (r *records) ReserveWorkerGeneration(_ context.Context, run domain.RunID, expect int64, _ time.Time) (int64, error) {
	p := r.placements[run]
	if p.State != store.WorkerUnplaced || p.Generation != expect {
		return 0, store.ErrConflict
	}
	r.placements[run] = store.WorkerPlacement{State: store.WorkerPlacing, Generation: expect + 1}
	return expect + 1, nil
}

func (r *records) PlaceRunOnWorker(_ context.Context, run domain.RunID, generation int64, worker string, _ time.Time) error {
	p := r.placements[run]
	if p.State != store.WorkerPlacing || p.Generation != generation {
		return store.ErrConflict
	}
	r.placements[run] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: worker, Generation: generation}
	r.made = generation
	return nil
}

func (r *records) BeginWorkerRelease(_ context.Context, run domain.RunID, generation int64, _ time.Time) error {
	p := r.placements[run]
	if p.State != store.WorkerPlaced && p.State != store.WorkerReleasing || p.Generation != generation {
		return store.ErrConflict
	}
	p.State = store.WorkerReleasing
	r.placements[run] = p
	return nil
}

func (r *records) UnplaceRun(_ context.Context, run domain.RunID, generation int64, cause string, _ time.Time) error {
	p := r.placements[run]
	if p.State == store.WorkerUnplaced || p.Generation != generation {
		return store.ErrConflict
	}
	r.placements[run] = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: generation}
	r.causes = append(r.causes, cause)
	return nil
}

func (r *records) NextWorkerCall(_ context.Context, _ domain.RunID, _ int64, op string, _ time.Time) (store.WorkerCall, error) {
	if r.open {
		last := r.calls[len(r.calls)-1]
		if last.Op != op {
			return store.WorkerCall{}, store.ErrConflict
		}
		return last, nil
	}
	c := store.WorkerCall{ID: fmt.Sprintf("call-%d", len(r.calls)), Seq: int64(len(r.calls)) + 4, Op: op}
	r.calls, r.open = append(r.calls, c), true
	return c, nil
}

func (r *records) AnswerWorkerCall(context.Context, string, string, string, time.Time) error {
	if !r.open {
		return store.ErrConflict
	}
	r.open = false
	return nil
}

func (r *records) WorkerGenerationMade(context.Context, domain.RunID) (int64, error) {
	return r.made, nil
}

func (r *records) UnplaceReleasedRun(_ context.Context, run domain.RunID, src store.WorkerReturn, _ time.Time) error {
	p := r.placements[run]
	if p.State != store.WorkerReleasing || p.Generation != src.Generation || p.Worker != src.Worker {
		return store.ErrConflict
	}
	r.placements[run] = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: src.Generation}
	r.source = &src
	return nil
}

func (r *records) WorkerReturnOf(context.Context, domain.RunID) (store.WorkerReturn, error) {
	if r.source == nil {
		return store.WorkerReturn{}, store.ErrNotFound
	}
	return *r.source, nil
}

func (r *records) LastRunHandover(context.Context, domain.RunID) (store.Handover, error) {
	if r.handover == nil {
		return store.Handover{}, store.ErrNotFound
	}
	return *r.handover, nil
}

func (r *records) WorkerCallCount(context.Context, domain.RunID, int64) (int, error) {
	return len(r.calls), nil
}

func (r *records) WorkerCallOpen(context.Context, domain.RunID, int64) (bool, error) {
	return r.open, nil
}

func (r *records) CancelWorkerRelease(_ context.Context, run domain.RunID, generation int64, _ time.Time) error {
	p := r.placements[run]
	if p.State != store.WorkerReleasing || p.Generation != generation {
		return store.ErrConflict
	}
	p.State = store.WorkerPlaced
	r.placements[run] = p
	return nil
}

func (r *records) GetHost(_ context.Context, id domain.HostID) (*domain.Host, error) {
	if id != r.host {
		return nil, store.ErrNotFound
	}
	return &domain.Host{ID: id}, nil
}

// placer answers each create and first boot with what the test set, and
// keeps the reservation the test set.
type placer struct {
	created     []workerplacement.Want
	booted      []int64
	reply       *hostpb.CallReply
	err         error
	reservation workerplacement.Reservation
	reserved    bool
	selects     int
	// settled counts the creates stored as made on a worker's record.
	settled int
}

func (p *placer) Close(string, int64) (workerplacement.Reservation, error) {
	p.reservation.Closed = true
	return p.reservation, nil
}

func (p *placer) Settle(string, int64) (workerplacement.Reservation, error) {
	p.settled++
	p.reservation.Create.State = hostcall.StatusDone
	return p.reservation, nil
}

func (p *placer) Select(context.Context, workerplacement.Want, *hostpb.HostSpec) (workerplacement.Reservation, error) {
	if errors.Is(p.err, workerplacement.ErrExpired) {
		return workerplacement.Reservation{}, p.err
	}
	p.selects++
	return p.reservation, nil
}

func (p *placer) Create(_ context.Context, want workerplacement.Want, _ *hostpb.HostSpec) (*hostpb.CallReply, error) {
	p.created = append(p.created, want)
	return p.reply, p.err
}

func (p *placer) FirstBoot(_ context.Context, _ string, generation int64) (*hostpb.CallReply, error) {
	p.booted = append(p.booted, generation)
	return p.reply, p.err
}

func (p *placer) Reservation(string, int64) (workerplacement.Reservation, bool, error) {
	return p.reservation, p.reserved, nil
}

// worker answers each call with what the test set, repeating the call's
// ID, and lists the VMs the test set.
type worker struct {
	calls  []*hostpb.CallRequest
	status string
	text   string
	err    error
	vms    []*hostpb.VMState
	// held answers every call as a held team until a thaw.
	held    bool
	thaws   int
	thawErr error
}

var errHeld = errors.New("the team is held")

func (w *worker) Call(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	w.calls = append(w.calls, req)
	if w.held {
		return nil, errHeld
	}
	if w.err != nil {
		return nil, w.err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: w.status, Error: w.text}, nil
}

func (w *worker) Thaw(context.Context) error {
	w.thaws++
	w.held = false
	return w.thawErr
}

func (w *worker) List(context.Context) (*hostpb.ListReply, error) {
	if w.err != nil {
		return nil, w.err
	}
	return &hostpb.ListReply{Vms: w.vms}, nil
}

func (w *worker) Export(context.Context, fleetsession.ExportRequest, func(fleetsession.Export) error) error {
	return errors.New("no export in this test")
}

func (w *worker) Release(context.Context, workerrelease.Operation) (workerrelease.Confirmation, error) {
	return workerrelease.Confirmation{}, errors.New("no release in this test")
}

type noPoints struct{}

func (noPoints) SaveState(context.Context, workerrecovery.Session, workerrecovery.State) (artifact.Point, error) {
	return artifact.Point{}, errors.New("no point in this test")
}
func (noPoints) CheckState(context.Context, artifact.Point) error { return nil }
func (noPoints) StatePoints(context.Context, domain.RunID) ([]artifact.Point, error) {
	return nil, nil
}

type fixture struct {
	records *records
	placer  *placer
	workers map[string]*worker
	lost    func(context.Context, workerrecovery.Session) (time.Time, error)
	asked   int
	// staged is each reservation a stage was asked for, and stageErr its
	// answer.
	staged   []workerplacement.Reservation
	stageErr error
	// unstaged and unstageErr are the same of a discard.
	unstaged   []workerplacement.Reservation
	unstageErr error
	// madeErr is what the worker's record says of a create: nil where it
	// is of exactly that create.
	madeErr error
	// saved is each source a saved stage was asked for.
	saved []store.WorkerReturn
	// routes is each route taken or ended, and routeErr a route's answer.
	routes   []string
	routeErr error
	carryErr error
	// target is the replacement the controller gives.
	target workerrecovery.Target
	life   *Lifecycle
}

// newFixture is a Lifecycle over fakes, with testRun unplaced at
// generation 0 and worker-a reachable.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		records: &records{placements: map[domain.RunID]store.WorkerPlacement{testRun: {State: store.WorkerUnplaced}}},
		placer:  &placer{reply: &hostpb.CallReply{Status: hostcall.StatusDone}},
		workers: map[string]*worker{"worker-a": {status: hostcall.StatusDone}},
	}
	f.madeErr = errors.New("the worker keeps no record of that create")
	f.lost = func(context.Context, workerrecovery.Session) (time.Time, error) {
		return time.Time{}, errors.New("no fence is confirmed")
	}
	life, err := New(Config{
		On:      true,
		Scope:   workerplacement.Scope{Operator: "op", Team: "tlocal", Controller: "c", Epoch: 1},
		Records: f.records, Placer: f.placer,
		Reach: func(_ context.Context, name string) (Worker, bool, error) {
			w, ok := f.workers[name]
			if !ok {
				return nil, false, errors.New("no link")
			}
			return w, false, nil
		},
		Stage: func(_ context.Context, _ domain.RunID, r workerplacement.Reservation) error {
			f.staged = append(f.staged, r)
			return f.stageErr
		},
		StageSaved: func(_ context.Context, _ domain.RunID, r workerplacement.Reservation, src store.WorkerReturn) error {
			f.staged, f.saved = append(f.staged, r), append(f.saved, src)
			return f.stageErr
		},
		Unstage: func(_ context.Context, _ domain.RunID, r workerplacement.Reservation) error {
			f.unstaged = append(f.unstaged, r)
			return f.unstageErr
		},
		Made:     func(context.Context, domain.RunID, workerplacement.Reservation) error { return f.madeErr },
		Recovery: noPoints{}, Points: noPoints{}, State: workerpoint.Mapping{Dir: "state", Target: "/state"},
		Admitted: func(context.Context, domain.RunID, int64) (workercapture.Admitted, error) {
			return workercapture.Admitted{}, errors.New("no admission is kept")
		},
		DB: new(store.DB), Objects: new(artifact.Folder), Kept: new(workerrelease.Deliveries),
		Lost: func(ctx context.Context, src workerrecovery.Session) (time.Time, error) { return f.lost(ctx, src) },
		Replacement: func(_ context.Context, _ workerrecovery.Session, lostAt time.Time) (workerrecovery.Target, workerreplace.Replacement, error) {
			f.asked++
			if !lostAt.Equal(testNow) {
				t.Errorf("the replacement was asked for under a loss at %v; want %v", lostAt, testNow)
			}
			if f.target.Worker != "" {
				return f.target, workerreplace.Replacement{}, nil
			}
			return workerrecovery.Target{}, workerreplace.Replacement{}, errors.New("no replacement in this test")
		},
		Routed: func(_ context.Context, run domain.RunID, worker string, generation int64) error {
			f.routes = append(f.routes, fmt.Sprintf("route %s %s %d", run, worker, generation))
			return f.routeErr
		},
		HandedOver: func(_ context.Context, run domain.RunID, from, to int64) error {
			f.routes = append(f.routes, fmt.Sprintf("handed over %s %d to %d", run, from, to))
			return f.carryErr
		},
		Ended: func(_ context.Context, run domain.RunID, generation int64) error {
			f.routes = append(f.routes, fmt.Sprintf("end %s %d", run, generation))
			return nil
		},
		Released: func(_ context.Context, run domain.RunID, generation int64) error {
			f.routes = append(f.routes, fmt.Sprintf("released %s %d", run, generation))
			return nil
		},
		Held: func(err error) bool { return errors.Is(err, errHeld) },
		Now:  func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.life = life
	return f
}

// selected is the reservation of a create that selected worker-a.
func selected(generation int64) workerplacement.Reservation {
	return workerplacement.Reservation{
		Worker:  "worker-a",
		Request: workerplacement.Request{Session: string(testRun), Generation: generation, CreateID: "create-1", CreateBy: signed.At(testNow.Add(time.Minute))},
	}
}

func (f *fixture) want(t *testing.T, want store.WorkerPlacement) {
	t.Helper()
	if got := f.records.placements[testRun]; got != want {
		t.Fatalf("the session's record is %+v; want %+v", got, want)
	}
}

func TestNothingIsMadeWhileOff(t *testing.T) {
	t.Parallel()
	if l, err := New(Config{}); !errors.Is(err, ErrOff) || l != nil {
		t.Fatalf("New of an unset Config = %v, %v; want ErrOff", l, err)
	}
}

// A create reserves the next generation before the placer is asked, and
// the session is placed on the selected worker once that worker answered
// that it made the sandbox. Asked again, nothing more is reserved or sent.
func TestACreateReservesThenPlacesOnTheSelectedWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	end := testNow.Add(time.Hour)
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	for range 2 {
		got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
		if err != nil || got != placed {
			t.Fatalf("Create = %+v, %v; want %+v", got, err, placed)
		}
	}
	f.want(t, placed)
	if len(f.placer.created) != 1 || f.placer.created[0] != (workerplacement.Want{Session: string(testRun), Generation: 1, Class: "std", EndBy: end}) {
		t.Fatalf("the placer was asked for %+v; want generation 1 once", f.placer.created)
	}
	if err := f.life.FirstBoot(t.Context(), testRun); err != nil || len(f.placer.booted) != 1 || f.placer.booted[0] != 1 {
		t.Fatalf("FirstBoot: %v, booted %v; want generation 1", err, f.placer.booted)
	}
}

// A create that fails, is interrupted or is not answered leaves the
// session placing at the same generation: the next attempt asks for that
// generation again, and nothing is unplaced.
func TestAnUnansweredCreateKeepsItsGeneration(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*placer){
		"no answer":   func(p *placer) { p.reply, p.err = nil, errors.New("the link ended") },
		"failed":      func(p *placer) { p.reply = &hostpb.CallReply{Status: hostcall.StatusFailed} },
		"interrupted": func(p *placer) { p.reply = &hostpb.CallReply{Status: hostcall.StatusInterrupted} },
		"running":     func(p *placer) { p.reply = &hostpb.CallReply{Status: hostcall.StatusRunning} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.placer.reservation, f.placer.reserved = selected(1), true
			set(f.placer)
			for range 2 {
				if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour)); !errors.Is(err, ErrUnsettled) {
					t.Fatalf("Create: %v; want ErrUnsettled", err)
				}
			}
			f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
			if len(f.placer.created) != 2 || f.placer.created[1].Generation != 1 || len(f.records.causes) != 0 {
				t.Fatalf("creates %+v, unplaced for %v; want generation 1 twice and no unplace", f.placer.created, f.records.causes)
			}
		})
	}
}

// A create the worker refused made no sandbox, and so did one whose time
// to start passed before a worker was selected: the session is unplaced
// with the generation used, and the next create takes the one after.
// Past its time with a worker selected the session stays placing until
// that worker confirmed that it holds nothing staged for the create.
func TestACreateThatMadeNothingUsesItsGeneration(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.placer.reservation, f.placer.reserved = selected(1), true
		f.placer.reply = &hostpb.CallReply{Status: hostcall.StatusRefused, Error: "no room"}
		if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrRefused) {
			t.Fatalf("Create: %v; want ErrRefused", err)
		}
		f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
		f.placer.reply = &hostpb.CallReply{Status: hostcall.StatusDone}
		f.placer.reservation = selected(2)
		if got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); err != nil || got.Generation != 2 {
			t.Fatalf("the next Create = %+v, %v; want generation 2", got, err)
		}
	})
	t.Run("expired with no worker selected", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.placer.reply, f.placer.err = nil, workerplacement.ErrExpired
		if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, workerplacement.ErrExpired) {
			t.Fatalf("Create: %v; want ErrExpired", err)
		}
		f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
		if len(f.records.causes) != 1 || f.records.causes[0] != CauseNotMade {
			t.Fatalf("unplaced for %v; want %q", f.records.causes, CauseNotMade)
		}
	})
	t.Run("expired with a worker selected, its discard not confirmed", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.placer.reservation, f.placer.reserved = selected(1), true
		f.placer.reservation.Closed = true
		f.placer.reply, f.placer.err = nil, workerplacement.ErrExpired
		f.unstageErr = errors.New("no answer")
		if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrUnsettled) {
			t.Fatalf("Create: %v; want ErrUnsettled", err)
		}
		f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
		if len(f.unstaged) != 1 || !f.unstaged[0].Closed {
			t.Fatalf("discards %+v; want one, of the closed reservation", f.unstaged)
		}
	})
}

// A call on a sandbox is numbered after its create's three, is sent again
// as the same call while its answer is not known, and takes the next
// number once it is answered. A worker that cannot be reached is asked
// nothing and no call is recorded.
func TestCallsOnASandboxAreNumberedAndRepeated(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	w := f.workers["worker-a"]
	w.err = errors.New("the link ended")
	for range 2 {
		if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
			t.Fatalf("Resume with no answer: %v; want ErrUnsettled", err)
		}
	}
	w.err = nil
	if err := f.life.Resume(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	if len(w.calls) != 3 || w.calls[0].GetSeq() != 4 || w.calls[2].GetSeq() != 4 || w.calls[0].GetOpId() != w.calls[2].GetOpId() || w.calls[2].GetOp() != "resume" || w.calls[2].GetGeneration() != 1 {
		t.Fatalf("calls sent: %v; want one resume numbered 4, three times", w.calls)
	}
	w.status, w.text = hostcall.StatusRefused, "not paused"
	if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrRefused) {
		t.Fatalf("a refused Resume: %v; want ErrRefused", err)
	}
	if last := w.calls[len(w.calls)-1]; last.GetSeq() != 5 || last.GetOpId() == w.calls[0].GetOpId() {
		t.Fatalf("the call after an answered one is %v; want a new call numbered 5", last)
	}

	delete(f.workers, "worker-a")
	recorded := len(f.records.calls)
	if err := f.life.Resume(t.Context(), testRun); err == nil || len(f.records.calls) != recorded {
		t.Fatalf("Resume with no link: %v, %d calls recorded; want an error and %d", err, len(f.records.calls), recorded)
	}
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}
	if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrState) {
		t.Fatalf("Resume of an unplaced session: %v; want ErrState", err)
	}
}

// A replacement begins only on proof that the worker is lost. A worker
// that does not answer, and a proof with no time, start nothing.
func TestNoReplacementWithoutProofOfLoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.records.placements[testRun] = placed
	delete(f.workers, "worker-a")
	for _, lost := range []func(context.Context, workerrecovery.Session) (time.Time, error){
		func(context.Context, workerrecovery.Session) (time.Time, error) {
			return time.Time{}, errors.New("no fence is confirmed")
		},
		func(context.Context, workerrecovery.Session) (time.Time, error) { return time.Time{}, nil },
	} {
		f.lost = lost
		if _, err := f.life.Replace(t.Context(), testRun); !errors.Is(err, ErrNotLost) {
			t.Fatalf("Replace: %v; want ErrNotLost", err)
		}
	}
	if f.asked != 0 {
		t.Fatalf("a replacement was asked for %d times with no proof of loss", f.asked)
	}
	f.want(t, placed)
	f.lost = func(_ context.Context, src workerrecovery.Session) (time.Time, error) {
		if src != (workerrecovery.Session{Team: "tlocal", Worker: "worker-a", Run: testRun, Generation: 1}) {
			t.Errorf("the loss was asked of %+v", src)
		}
		return testNow, nil
	}
	if _, err := f.life.Replace(t.Context(), testRun); err == nil || errors.Is(err, ErrNotLost) || f.asked != 1 {
		t.Fatalf("Replace with proof: %v, asked %d; want the replacement asked for once", err, f.asked)
	}
	f.want(t, placed)

	src := workerrecovery.Session{Team: "tlocal", Worker: "worker-a", Run: testRun, Generation: 1}
	f.target = workerrecovery.Target{Source: src, Worker: "host-aaaaaaaaaa", Generation: 2}
	f.records.host = "host-aaaaaaaaaa"
	if _, err := f.life.Replace(t.Context(), testRun); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Replace onto a joined machine's ID: %v; want ErrConflict", err)
	}
	f.want(t, placed)
}

// A release that was begun is taken back only on the worker's own answer
// that the sandbox is up, with no call on it unanswered.
func TestAReleaseIsCancelledOnlyWhileTheSandboxIsUp(t *testing.T) {
	t.Parallel()
	releasing := store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	up := &hostpb.VMState{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true}
	for name, c := range map[string]struct {
		vm     *hostpb.VMState
		silent bool
		open   bool
		want   store.WorkerPlacement
	}{
		"up":                    {vm: up, want: placed},
		"exited":                {vm: &hostpb.VMState{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true, Exited: true}, want: releasing},
		"powered off":           {vm: &hostpb.VMState{RunId: string(testRun), Generation: 1, Booted: true}, want: releasing},
		"another generation":    {vm: &hostpb.VMState{RunId: string(testRun), Generation: 2, Booted: true, UnitActive: true}, want: releasing},
		"not listed":            {want: releasing},
		"silent":                {vm: up, silent: true, want: releasing},
		"a call with no answer": {vm: up, open: true, want: releasing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = releasing
			if c.open {
				f.records.calls, f.records.open = []store.WorkerCall{{ID: "call-0", Seq: 4, Op: "stop"}}, true
			}
			w := f.workers["worker-a"]
			if c.vm != nil {
				w.vms = []*hostpb.VMState{c.vm}
			}
			if c.silent {
				w.err = errors.New("no answer")
			}
			err := f.life.CancelRelease(t.Context(), testRun)
			if (err == nil) != (c.want == placed) || err != nil && !errors.Is(err, ErrUnsettled) {
				t.Fatalf("CancelRelease: %v; want the session %s", err, c.want.State)
			}
			f.want(t, c.want)
		})
	}
}

// A release that cannot read the create kept for the sandbox asks the
// worker nothing and leaves the session placed.
func TestAReleaseWithoutTheKeptCreateChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.records.placements[testRun] = placed
	f.placer.reservation, f.placer.reserved = selected(1), true
	if _, err := f.life.Release(t.Context(), testRun, Work{ID: "release-1", At: testNow, Wake: 1}); err == nil {
		t.Fatal("a release went on with no create kept")
	}
	f.want(t, placed)
}

// Reconcile settles a create that is stored as made, one its worker's own
// record is of, and one that was never sent, and leaves every other
// session as it is: silence, and a sandbox that is not listed, unplace
// nothing.
func TestReconcileSettlesOnlyWhatAWorkerOrTheRecordProves(t *testing.T) {
	t.Parallel()
	listedVM := []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true}}
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	unsent := workerplacement.Reservation{Request: workerplacement.Request{CreateBy: signed.At(testNow.Add(-time.Second))}}
	pending := workerplacement.Reservation{Request: workerplacement.Request{CreateBy: signed.At(testNow.Add(time.Minute))}}
	sent, answered := selected(1), selected(1)
	sent.Create.State, answered.Create.State = workerplacement.Sent, hostcall.StatusDone
	for name, c := range map[string]struct {
		was         store.WorkerPlacement
		reservation *workerplacement.Reservation
		vms         []*hostpb.VMState
		silent      bool
		proven      bool
		now         store.WorkerPlacement
		findings    int
	}{
		"placing, sent, its worker's record is of it": {was: placing, reservation: &sent, vms: listedVM, proven: true, now: placed, findings: 1},
		"placing, sent, not listed":                   {was: placing, reservation: &sent, proven: true, now: placing, findings: 1},
		"placing, sent, its worker silent":            {was: placing, reservation: &sent, silent: true, proven: true, now: placing, findings: 1},
		"placing, answered as made":                   {was: placing, reservation: &answered, now: placed, findings: 1},
		"placing, selected, not sent, in its time":    {was: placing, reservation: ptr(selected(1)), vms: listedVM, proven: true, now: placing, findings: 1},
		"placing, never sent, past its time":          {was: placing, reservation: &unsent, now: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}, findings: 1},
		"placing, never sent, in its time":            {was: placing, reservation: &pending, now: placing, findings: 1},
		"placing, no create asked for":                {was: placing, now: placing, findings: 1},
		"placed and listed":                           {was: placed, vms: listedVM, now: placed},
		"placed, not listed":                          {was: placed, now: placed, findings: 1},
		"placed, its worker silent":                   {was: placed, silent: true, now: placed, findings: 1},
		"placed, listed at another generation": {was: placed, vms: []*hostpb.VMState{{RunId: string(testRun), Generation: 2, Booted: true}},
			now: placed, findings: 1},
		"releasing, still listed": {was: store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}, vms: listedVM,
			now: store.WorkerPlacement{State: store.WorkerReleasing, Worker: "worker-a", Generation: 1}, findings: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = c.was
			if c.reservation != nil {
				f.placer.reservation, f.placer.reserved = *c.reservation, true
			}
			w := f.workers["worker-a"]
			w.vms = c.vms
			if c.silent {
				w.err = errors.New("no answer")
			}
			if c.proven {
				f.madeErr = nil
			}
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != c.findings {
				t.Fatalf("Reconcile = %+v, %v; want %d findings", findings, err, c.findings)
			}
			f.want(t, c.now)
			if len(findings) == 1 && (findings[0].Was != c.was || findings[0].Now != c.now || findings[0].Run != testRun) {
				t.Fatalf("the finding is %+v; want %+v then %+v", findings[0], c.was, c.now)
			}
		})
	}
}

// A worker's list alone places nothing: a create that left and has no
// answer stored stays placing while nothing of the worker's own record
// says that exactly that create made the sandbox, whole.
func TestReconcilePlacesNothingOnAListAlone(t *testing.T) {
	t.Parallel()
	for name, vm := range map[string]*hostpb.VMState{
		"listed":           {RunId: string(testRun), Generation: 1},
		"listed, not made": {RunId: string(testRun), Generation: 1, Partial: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Create.State = workerplacement.Sent
			f.workers["worker-a"].vms = []*hostpb.VMState{vm}
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != 1 || findings[0].Now != placing {
				t.Fatalf("Reconcile = %+v, %v; want the session left placing", findings, err)
			}
			f.want(t, placing)
		})
	}
}

// A create that never left before its time to start had passed made
// nothing: once its worker confirmed that it holds nothing staged for it,
// the session is unplaced with the generation used, and the next create
// takes the one after.
func TestAnUnsentCreatePastItsTimeIsDiscardedAndAskedAnew(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-time.Second))
	f.placer.reply, f.placer.err = nil, workerplacement.ErrExpired
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, workerplacement.ErrExpired) {
		t.Fatalf("Create: %v; want ErrExpired", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if len(f.unstaged) != 1 || len(f.records.causes) != 1 || f.records.causes[0] != CauseNotMade {
		t.Fatalf("discards %d, unplaced for %v; want one discard and %q", len(f.unstaged), f.records.causes, CauseNotMade)
	}
	f.placer.reply, f.placer.err = &hostpb.CallReply{Status: hostcall.StatusDone}, nil
	f.placer.reservation = selected(2)
	if got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); err != nil || got.Generation != 2 {
		t.Fatalf("the next Create = %+v, %v; want generation 2", got, err)
	}
}

// A create that left and is asked for again past its time to start is
// sent to nobody. The session is placed on the worker's own record of
// exactly that create, which is stored as the create's answer so that its
// first boot goes out, and never under a reservation that was closed.
func TestALateCreateIsPlacedOnItsWorkersRecord(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	for name, c := range map[string]struct {
		closed  bool
		now     store.WorkerPlacement
		settled int
	}{
		"open":   {now: placed, settled: 1},
		"closed": {closed: true, now: placing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-time.Second))
			f.placer.reservation.Create.State, f.placer.reservation.Closed = workerplacement.Sent, c.closed
			f.workers["worker-a"].vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1}}
			f.madeErr = nil
			got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour))
			if got != c.now || (err == nil) != (c.now == placed) || (err != nil && !errors.Is(err, ErrUnsettled)) {
				t.Fatalf("Create = %+v, %v; want %+v", got, err, c.now)
			}
			f.want(t, c.now)
			if len(f.placer.created) != 0 || f.placer.settled != c.settled || len(f.unstaged) != 0 {
				t.Fatalf("creates %d, settled %d, discards %d; want no create, %d settled and no discard", len(f.placer.created), f.placer.settled, len(f.unstaged), c.settled)
			}
			if c.now != placed {
				return
			}
			if err = f.life.FirstBoot(t.Context(), testRun); err != nil || len(f.placer.booted) != 1 {
				t.Fatalf("FirstBoot: %v, booted %v; want generation 1", err, f.placer.booted)
			}
		})
	}
}

// A create that left and that its worker's record does not bear out is
// discarded only once no worker within the clock tolerance still admits
// its statement, and only on that worker's confirmation.
func TestALateCreateIsDiscardedOnlyPastEveryWorkersClock(t *testing.T) {
	t.Parallel()
	placing := store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	for name, c := range map[string]struct {
		past       time.Duration
		unstageErr error
		now        store.WorkerPlacement
		discards   int
	}{
		"within the tolerance":  {past: 2 * signed.ClockTolerance, now: placing},
		"past it":               {past: 2*signed.ClockTolerance + time.Second, now: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}, discards: 1},
		"past it, not answered": {past: time.Hour, unstageErr: errors.New("the session's disks are held"), now: placing, discards: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.records.placements[testRun] = placing
			f.placer.reservation, f.placer.reserved = selected(1), true
			f.placer.reservation.Request.CreateBy = signed.At(testNow.Add(-c.past))
			f.placer.reservation.Create.State = workerplacement.Sent
			f.unstageErr = c.unstageErr
			findings, err := f.life.Reconcile(t.Context())
			if err != nil || len(findings) != 1 || findings[0].Now != c.now {
				t.Fatalf("Reconcile = %+v, %v; want %+v", findings, err, c.now)
			}
			f.want(t, c.now)
			if len(f.unstaged) != c.discards || f.placer.settled != 0 || f.placer.reservation.Closed {
				t.Fatalf("discards %d, settled %d, closed %v; want %d discards and the reservation as it was", len(f.unstaged), f.placer.settled, f.placer.reservation.Closed, c.discards)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// The VM runtime reaches a session on workers through Hosts: a session
// that is not on workers has no machine there, a create places the
// session on the selected worker at the generation the runtime was told,
// and a destroy is refused.
func TestHostsRunsASessionThroughTheLifecycle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	var dialed string
	h := Hosts{
		Life: f.life, Class: "std", EndBy: func(now time.Time) time.Time { return now.Add(time.Hour) },
		Dial: func(_ context.Context, worker string, run domain.RunID, generation int64, port uint32) (net.Conn, error) {
			dialed = fmt.Sprintf("%s %s %d %d", worker, run, generation, port)
			return nil, errors.New("no stream in this test")
		},
	}
	ctx := t.Context()
	if host, _, err := h.Machine(ctx, "run-0000000002"); err != nil || host != "" {
		t.Fatalf("Machine of a session of this server = %q, %v; want none", host, err)
	}
	host, generation, err := h.Machine(ctx, string(testRun))
	if err != nil || host != noWorker || generation != 1 {
		t.Fatalf("Machine before the create = %q, %d, %v; want %q, 1", host, generation, err, noWorker)
	}
	if list, listErr := h.List(ctx, host); listErr != nil || len(list.GetVms()) != 0 {
		t.Fatalf("List of no worker = %v, %v; want nothing", list, listErr)
	}
	if _, err = h.DialGuest(ctx, string(testRun), 7); !errors.Is(err, ErrState) {
		t.Fatalf("DialGuest before a worker holds the sandbox: %v; want ErrState", err)
	}
	for _, op := range []string{"admit", "create", "boot", "pause"} {
		reply, callErr := h.Call(ctx, host, &hostpb.CallRequest{OpId: "op-" + op, RunId: string(testRun), Generation: 1, Op: op, Spec: &hostpb.HostSpec{}})
		// The pause is carried out; the point it owes cannot be stored here.
		if op == "pause" {
			if callErr == nil {
				t.Fatal("a pause whose point was not stored answered done")
			}
			continue
		}
		if callErr != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetOpId() != "op-"+op {
			t.Fatalf("%s = %v, %v; want done", op, reply, callErr)
		}
	}
	if host, generation, err = h.Machine(ctx, string(testRun)); err != nil || host != "worker-a" || generation != 1 {
		t.Fatalf("Machine after the create = %q, %d, %v; want worker-a, 1", host, generation, err)
	}
	runs, err := h.Runs(ctx)
	if err != nil || len(runs) != 1 || runs[0] != (vm.HostRun{Run: string(testRun), Host: "worker-a", Generation: 1}) {
		t.Fatalf("Runs = %+v, %v; want the one placed session", runs, err)
	}
	reply, err := h.Call(ctx, host, &hostpb.CallRequest{OpId: "op-destroy", RunId: string(testRun), Generation: 1, Op: "destroy"})
	if err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("destroy = %v, %v; want refused", reply, err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1})
	if _, err = h.DialGuest(ctx, string(testRun), 7); err == nil || dialed != "worker-a run-0000000001 1 7" {
		t.Fatalf("DialGuest dialed %q, %v; want worker-a, the run, generation 1, port 7", dialed, err)
	}
	if len(f.workers["worker-a"].calls) != 1 || f.workers["worker-a"].calls[0].GetSeq() != 4 {
		t.Fatalf("calls on the worker: %v; want the pause numbered 4", f.workers["worker-a"].calls)
	}
}

// A sandbox that started once and stopped is started again by a numbered
// call on its worker, with no placer asked; one that never started is the
// first boot's.
func TestABootAfterAStopIsACallOnTheWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.placer.reservation, f.placer.reserved = selected(1), true
	if err := f.life.Boot(t.Context(), testRun); !errors.Is(err, ErrState) {
		t.Fatalf("Boot of a sandbox that never started: %v; want ErrState", err)
	}
	f.placer.reservation.Boot.State = hostcall.StatusDone
	h := Hosts{Life: f.life}
	reply, err := h.Call(t.Context(), "worker-a", &hostpb.CallRequest{OpId: "op", RunId: string(testRun), Generation: 1, Op: "boot"})
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("boot = %v, %v; want done", reply, err)
	}
	calls := f.workers["worker-a"].calls
	if len(calls) != 1 || calls[0].GetOp() != "boot" || calls[0].GetSeq() != 4 || len(f.placer.booted) != 0 {
		t.Fatalf("calls on the worker %v, first boots %v; want one boot numbered 4 and no first boot", calls, f.placer.booted)
	}
}

// A call a held team did not take is sent again, the same call, once the
// worker thawed the team. A thaw that fails leaves the call unanswered.
func TestACallToAHeldTeamIsSentAgainAfterAThaw(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	w := f.workers["worker-a"]
	w.held, w.thawErr = true, errors.New("the link ended")
	if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrUnsettled) || !f.records.open {
		t.Fatalf("Resume with a thaw that failed: %v, call open %v; want ErrUnsettled and the call unanswered", err, f.records.open)
	}
	w.held, w.thawErr = true, nil
	if err := f.life.Resume(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	if w.thaws != 2 || len(w.calls) != 3 || w.calls[0].GetOpId() != w.calls[2].GetOpId() || w.calls[2].GetSeq() != 4 || len(f.records.calls) != 1 {
		t.Fatalf("thaws %d, calls %v, recorded %d; want two thaws and one call numbered 4 sent three times", w.thaws, w.calls, len(f.records.calls))
	}
}

// The session's checkout is staged on the selected worker before its
// create is sent. A stage that fails sends no create and keeps the
// generation; the next attempt stages under the same reservation.
func TestACreateIsSentOnlyAfterItsCheckoutIsStaged(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.stageErr = errors.New("the worker kept nothing")
	end := testNow.Add(time.Hour)
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Create with a stage that failed: %v; want ErrUnsettled", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
	if len(f.placer.created) != 0 {
		t.Fatalf("a create was sent before its checkout was staged: %+v", f.placer.created)
	}
	f.stageErr = nil
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); err != nil {
		t.Fatal(err)
	}
	if len(f.staged) != 2 || f.staged[0] != f.staged[1] || f.staged[0].Worker != "worker-a" || len(f.placer.created) != 1 || f.placer.created[0].Generation != 1 {
		t.Fatalf("staged %+v, created %+v; want the same reservation staged twice and one create of generation 1", f.staged, f.placer.created)
	}
}

// What was staged for a create its worker refused is discarded before
// the session is unplaced, and a discard that is not confirmed keeps the
// session placing. A create never sent to a worker discards nothing.
func TestOnlyARefusedCreateDiscardsWhatWasStaged(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reply = &hostpb.CallReply{Status: hostcall.StatusRefused, Error: "no room"}
	f.unstageErr = errors.New("no answer")
	for range 2 {
		if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrUnsettled) {
			t.Fatalf("Create with a discard that was not confirmed: %v; want ErrUnsettled", err)
		}
		f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
	}
	f.unstageErr = nil
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrRefused) {
		t.Fatalf("Create: %v; want ErrRefused", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if len(f.unstaged) != 3 || f.unstaged[2] != selected(1) {
		t.Fatalf("discards %+v; want the refused create's reservation each time", f.unstaged)
	}

	for name, set := range map[string]func(*placer){
		"failed":  func(p *placer) { p.reply = &hostpb.CallReply{Status: hostcall.StatusFailed} },
		"expired": func(p *placer) { p.reply, p.err = nil, workerplacement.ErrExpired },
	} {
		g := newFixture(t)
		g.placer.reservation, g.placer.reserved = selected(1), name == "failed"
		set(g.placer)
		_, _ = g.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
		if len(g.unstaged) != 0 {
			t.Fatalf("%s: %d discards; want none", name, len(g.unstaged))
		}
	}
}

// A session a worker once made a sandbox of is not created anew when it
// is unplaced: nothing is reserved, selected or staged for it.
func TestASessionThatHadASandboxIsNotMadeAnew(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}
	f.records.made = 1
	f.placer.reservation, f.placer.reserved = selected(2), true
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour)); !errors.Is(err, ErrState) {
		t.Fatalf("Create of a session that had a sandbox: %v; want ErrState", err)
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1})
	if f.placer.selects != 0 || len(f.staged) != 0 || len(f.placer.created) != 0 {
		t.Fatalf("selects %d, stages %d, creates %d; want none", f.placer.selects, len(f.staged), len(f.placer.created))
	}
}

// A released session returns from exactly the release its record keeps:
// the next generation is reserved, the saved disks staged under that
// source, and the create sent. Without that record, for a session that
// never had a sandbox, and where a worker made a later generation,
// nothing is reserved.
func TestAReleasedSessionReturnsFromItsConfirmedRelease(t *testing.T) {
	t.Parallel()
	end := testNow.Add(time.Hour)
	src := store.WorkerReturn{Generation: 1, Worker: "worker-a", Operation: "release-1", Digest: [32]byte{7}, Wake: 3}
	unplaced := store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}
	for name, c := range map[string]struct {
		made   int64
		source *store.WorkerReturn
	}{
		"never had a sandbox":         {made: 0, source: &src},
		"no confirmed release":        {made: 1},
		"a later generation was made": {made: 2, source: &src},
	} {
		f := newFixture(t)
		f.records.placements[testRun], f.records.made, f.records.source = unplaced, c.made, c.source
		if _, err := f.life.Return(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrState) {
			t.Fatalf("%s: Return: %v; want ErrState", name, err)
		}
		f.want(t, unplaced)
		if f.placer.selects != 0 || len(f.staged) != 0 {
			t.Fatalf("%s: selects %d, stages %d; want none", name, f.placer.selects, len(f.staged))
		}
	}

	f := newFixture(t)
	f.records.placements[testRun], f.records.made, f.records.source = unplaced, 1, &src
	f.placer.reservation, f.placer.reserved = selected(2), true
	f.stageErr = errors.New("a stored block did not read back")
	if _, err := f.life.Return(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); !errors.Is(err, ErrUnsettled) || len(f.placer.created) != 0 {
		t.Fatalf("Return with a stage that failed: %v, creates %d; want ErrUnsettled and no create", err, len(f.placer.created))
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 2})
	f.stageErr = nil
	got, err := f.life.Return(t.Context(), testRun, &hostpb.HostSpec{}, "std", end)
	if err != nil || got != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 2}) {
		t.Fatalf("Return = %+v, %v; want placed on worker-a at generation 2", got, err)
	}
	if len(f.saved) != 2 || f.saved[0] != src || f.saved[1] != src || len(f.placer.created) != 1 || f.placer.created[0].Generation != 2 {
		t.Fatalf("saved stages %+v, creates %+v; want the recorded release twice and one create of generation 2", f.saved, f.placer.created)
	}
	if _, err = f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", end); err != nil {
		t.Fatalf("Create of the placed session: %v", err)
	}
}

// A create that may have left is sent again as it was, with no new
// selection and no second stage: its worker may already hold the sandbox.
func TestACreateThatMayHaveLeftIsNotStagedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1}
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Create.State = workerplacement.Sent
	f.stageErr = errors.New("a sandbox of that create exists")
	got, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour))
	if err != nil || got != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}) {
		t.Fatalf("Create = %+v, %v; want placed on worker-a", got, err)
	}
	if f.placer.selects != 0 || len(f.staged) != 0 || len(f.unstaged) != 0 || len(f.placer.created) != 1 {
		t.Fatalf("selects %d, stages %d, discards %d, creates %d; want only the one create again", f.placer.selects, len(f.staged), len(f.unstaged), len(f.placer.created))
	}
}

// A sandbox's streams are taken just before its first boot and before
// each later boot, not at its create: a failure sends no boot and leaves
// the session placed. A stop stops them for its own generation.
func TestStreamsAreTakenBeforeEachBootAndStoppedAfterAStop(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	placed := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	if _, err := f.life.Create(t.Context(), testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour)); err != nil || len(f.routes) != 0 {
		t.Fatalf("Create: %v, routes %q; want none taken at the create", err, f.routes)
	}
	f.routeErr = errors.New("nothing is served for that generation")
	if err := f.life.FirstBoot(t.Context(), testRun); !errors.Is(err, ErrUnsettled) || len(f.placer.booted) != 0 {
		t.Fatalf("FirstBoot with no route: %v, boots %v; want ErrUnsettled and no boot sent", err, f.placer.booted)
	}
	f.want(t, placed)
	f.routeErr = nil
	if err := f.life.FirstBoot(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	// The stop is done; the point it owes cannot be stored here.
	_, _ = f.life.Stop(t.Context(), testRun)
	f.placer.reservation.Boot.State = hostcall.StatusDone
	if err := f.life.Boot(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	want := []string{"route run-0000000001 worker-a 1", "route run-0000000001 worker-a 1", "end run-0000000001 1", "route run-0000000001 worker-a 1"}
	if fmt.Sprint(f.routes) != fmt.Sprint(want) {
		t.Fatalf("routes %q; want %q", f.routes, want)
	}
	calls := f.workers["worker-a"].calls
	if len(calls) != 2 || calls[0].GetOp() != "stop" || calls[1].GetOp() != "boot" || len(f.placer.booted) != 1 {
		t.Fatalf("calls on the worker %v, first boots %v; want one first boot, a stop, then a boot", calls, f.placer.booted)
	}
}

// Through Hosts a create of a session that had a sandbox is a return from
// its recorded release, never a fresh one: with no record, or a record of
// another generation, nothing is reserved, selected or staged. It holds
// across a restart, which keeps only the store's records, and a retry
// after a stage that failed stages from the same release again.
func TestHostsMakesAReleasedSessionFromItsRelease(t *testing.T) {
	t.Parallel()
	src := store.WorkerReturn{Generation: 1, Worker: "worker-a", Operation: "release-1", Digest: [32]byte{7}, Wake: 3}
	unplaced := store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 1}
	hosts := func(f *fixture) Hosts {
		return Hosts{Life: f.life, Class: "std", EndBy: func(now time.Time) time.Time { return now.Add(time.Hour) }}
	}
	create := &hostpb.CallRequest{OpId: "op", RunId: string(testRun), Generation: 2, Op: "create", Spec: &hostpb.HostSpec{}}
	for name, source := range map[string]*store.WorkerReturn{
		"no record":                      nil,
		"a record of another generation": {Generation: 3, Worker: "worker-a", Operation: "release-3", Digest: [32]byte{9}, Wake: 1},
	} {
		f := newFixture(t)
		f.records.placements[testRun], f.records.made, f.records.source = unplaced, 1, source
		f.placer.reservation, f.placer.reserved = selected(2), true
		if _, err := hosts(f).Call(t.Context(), noWorker, create); !errors.Is(err, ErrState) {
			t.Fatalf("%s: create: %v; want ErrState", name, err)
		}
		f.want(t, unplaced)
		if f.placer.selects != 0 || len(f.staged) != 0 || len(f.placer.created) != 0 {
			t.Fatalf("%s: selects %d, stages %d, creates %d; want none", name, f.placer.selects, len(f.staged), len(f.placer.created))
		}
	}

	f := newFixture(t)
	f.records.placements[testRun], f.records.made, f.records.source = unplaced, 1, &src
	f.placer.reservation, f.placer.reserved = selected(2), true
	if host, generation, err := hosts(f).Machine(t.Context(), string(testRun)); err != nil || host != noWorker || generation != 2 {
		t.Fatalf("Machine of the released session = %q, %d, %v; want %q, 2", host, generation, err, noWorker)
	}
	f.stageErr = errors.New("a stored block did not read back")
	if _, err := hosts(f).Call(t.Context(), noWorker, create); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("create with a stage that failed: %v; want ErrUnsettled", err)
	}
	// A restarted controller has the same records and a new Lifecycle.
	again := newFixture(t)
	again.records, again.placer = f.records, f.placer
	restarted, err := New(func() Config { c := again.life.cfg; c.Records, c.Placer = f.records, f.placer; return c }())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := Hosts{Life: restarted, Class: "std", EndBy: func(now time.Time) time.Time { return now.Add(time.Hour) }}.Call(t.Context(), noWorker, create)
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create after a restart = %v, %v; want done", reply, err)
	}
	if got := f.records.placements[testRun]; got != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 2}) {
		t.Fatalf("the session's record is %+v; want placed on worker-a at generation 2", got)
	}
	if len(f.saved) != 1 || f.saved[0] != src || len(again.saved) != 1 || again.saved[0] != src || len(f.placer.created) != 1 {
		t.Fatalf("saved stages %+v then %+v, creates %d; want the recorded release each time and one create", f.saved, again.saved, len(f.placer.created))
	}
}

// A create the runtime sends for a generation the session's record is not
// at does nothing: the comparison comes before any reserve, selection,
// stage or create, whichever way the row moved.
func TestHostsDoesNothingForAStaleGeneration(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		was        store.WorkerPlacement
		generation int64
	}{
		"the record moved on":        {was: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 2}, generation: 2},
		"the record is behind":       {was: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 0}, generation: 2},
		"placing another generation": {was: store.WorkerPlacement{State: store.WorkerPlacing, Generation: 3}, generation: 2},
		"placed at a later one":      {was: store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 3}, generation: 2},
		"no generation":              {was: store.WorkerPlacement{State: store.WorkerUnplaced, Generation: 0}, generation: 0},
	} {
		f := newFixture(t)
		f.records.placements[testRun] = c.was
		f.placer.reservation, f.placer.reserved = selected(c.generation), true
		h := Hosts{Life: f.life, Class: "std", EndBy: func(now time.Time) time.Time { return now.Add(time.Hour) }}
		req := &hostpb.CallRequest{OpId: "op", RunId: string(testRun), Generation: c.generation, Op: "create", Spec: &hostpb.HostSpec{}}
		if _, err := h.Call(t.Context(), noWorker, req); !errors.Is(err, ErrState) {
			t.Fatalf("%s: create: %v; want ErrState", name, err)
		}
		f.want(t, c.was)
		if f.placer.selects != 0 || len(f.staged) != 0 || len(f.placer.created) != 0 || len(f.routes) != 0 {
			t.Fatalf("%s: selects %d, stages %d, creates %d, routes %d; want none", name, f.placer.selects, len(f.staged), len(f.placer.created), len(f.routes))
		}
	}
}

// Route takes the streams of a placed sandbox and nothing else, as a
// retry does after a handover whose destination could not be routed.
func TestRouteTakesOnlyTheStreamsOfAPlacedSandbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.life.Route(t.Context(), testRun); !errors.Is(err, ErrState) {
		t.Fatalf("Route of an unplaced session: %v; want ErrState", err)
	}
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-b", Generation: 2}
	f.routeErr = errors.New("no route")
	if err := f.life.Route(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Route that failed: %v; want ErrUnsettled", err)
	}
	f.routeErr = nil
	if err := f.life.Route(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.routes) != "[route run-0000000001 worker-b 2 route run-0000000001 worker-b 2]" || f.asked != 0 || f.placer.selects != 0 {
		t.Fatalf("routes %q, replacements %d, selects %d; want the destination routed twice and nothing else", f.routes, f.asked, f.placer.selects)
	}
}

// After a handover was kept and its destination's streams could not be
// taken, also across a restart, Route serves them from the store's record
// of the handover: no second replacement is asked for and what the left
// generation kept is not ended by anything else.
func TestRouteAfterAKeptHandoverReadsItsRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-b", Generation: 2}
	f.records.handover = &store.Handover{Run: testRun, FromMachine: "worker-a", FromGeneration: 1, ToMachine: "worker-b", ToGeneration: 2}
	f.carryErr = errors.New("the kept record could not be moved")
	if err := f.life.Route(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Route whose carry failed: %v; want ErrUnsettled", err)
	}
	f.carryErr, f.routeErr = nil, errors.New("the home unit did not start")
	if err := f.life.Route(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Route that failed: %v; want ErrUnsettled", err)
	}
	f.routeErr = nil
	if err := f.life.Route(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"handed over run-0000000001 1 to 2",
		"handed over run-0000000001 1 to 2", "route run-0000000001 worker-b 2",
		"handed over run-0000000001 1 to 2", "route run-0000000001 worker-b 2",
	}
	if fmt.Sprint(f.routes) != fmt.Sprint(want) || f.asked != 0 {
		t.Fatalf("routes %q, replacements asked %d; want %q and no replacement", f.routes, f.asked, want)
	}

	// A handover of an earlier placement is not this sandbox's.
	f.routes = nil
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-c", Generation: 3}
	if err := f.life.Route(t.Context(), testRun); err != nil || fmt.Sprint(f.routes) != "[route run-0000000001 worker-c 3]" {
		t.Fatalf("Route of a later placement: %v, routes %q; want a plain route", err, f.routes)
	}
}

// The streams of a stopped sandbox are stopped again on request, and only
// where its worker lists it as stopped.
func TestEndStreamsOnlyForAStoppedSandbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	w := f.workers["worker-a"]
	w.vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true}}
	if err := f.life.EndStreams(t.Context(), testRun); !errors.Is(err, ErrState) || len(f.routes) != 0 {
		t.Fatalf("EndStreams of a sandbox that is up: %v, routes %q; want ErrState and nothing ended", err, f.routes)
	}
	w.vms = []*hostpb.VMState{{RunId: string(testRun), Generation: 1, Booted: true, UnitActive: true, Exited: true}}
	for range 2 {
		if err := f.life.EndStreams(t.Context(), testRun); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(f.routes) != "[end run-0000000001 1 end run-0000000001 1]" {
		t.Fatalf("routes %q; want the stopped generation ended twice", f.routes)
	}
}
