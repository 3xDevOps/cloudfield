package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
)

// Finding is what Reconcile read of one session that is not simply placed
// with its started sandbox listed by its worker.
type Finding struct {
	Run domain.RunID
	// Was is the session's record before, and Now after. They differ only
	// for a create that settle moved.
	Was, Now store.WorkerPlacement
	// Note says what was read, for the session's page and the log.
	Note string
}

// Reconcile reads, once, what each worker says of the sessions this
// controller records on workers, as after a restart of the controller.
//
// It moves only a session that is placing. One with no worker selected,
// past its create's time to start, is unplaced with the generation used:
// nothing was sent for it. One with a worker selected is settled as
// settle does, on what is kept of its create or on that worker's own
// record of it, and never on a list alone. Every other difference is
// returned and left as it is: a worker that cannot be reached or does not
// answer, a sandbox its worker does not list, a release under way. A
// worker's list leaves out a sandbox it cannot match to its own record,
// so a sandbox that is not listed is not known to be gone.
//
// A session another operation holds is left for the next Reconcile.
func (l *Lifecycle) Reconcile(ctx context.Context) ([]Finding, error) {
	held, err := l.cfg.Records.WorkerPlacements(ctx)
	if err != nil {
		return nil, err
	}
	lists := newWorkerLists()
	var findings []Finding
	for _, run := range slices.Sorted(maps.Keys(held)) {
		finding, readErr := l.reconcile(ctx, run, lists)
		switch {
		case errors.Is(readErr, errBusy):
		case readErr != nil:
			return findings, readErr
		case finding.Note != "":
			findings = append(findings, finding)
		}
	}
	return findings, nil
}

var errBusy = errors.New("worker lifecycle: the session is held")

// workerLists is what each worker listed in one Reconcile. A worker is
// asked once: one that did not answer is not asked again in it.
type workerLists struct {
	vms    map[string]map[string]*hostpb.VMState
	failed map[string]error
}

func newWorkerLists() workerLists {
	return workerLists{vms: map[string]map[string]*hostpb.VMState{}, failed: map[string]error{}}
}

func (l *Lifecycle) listed(ctx context.Context, worker string, lists workerLists) (map[string]*hostpb.VMState, error) {
	if vms, ok := lists.vms[worker]; ok {
		return vms, nil
	}
	if err := lists.failed[worker]; err != nil {
		return nil, err
	}
	w, err := l.reach(ctx, worker)
	var reply *hostpb.ListReply
	if err == nil {
		reply, err = w.List(ctx)
	}
	if err != nil {
		lists.failed[worker] = err
		return nil, err
	}
	vms := map[string]*hostpb.VMState{}
	for _, vm := range reply.GetVms() {
		vms[vm.GetRunId()] = vm
	}
	lists.vms[worker] = vms
	return vms, nil
}

// reconcile is the finding of run, with an empty Note where there is
// nothing to say of it.
func (l *Lifecycle) reconcile(ctx context.Context, run domain.RunID, lists workerLists) (Finding, error) {
	ctx, release, err := l.hold(ctx, run)
	if err != nil {
		return Finding{}, errBusy
	}
	defer release()
	// The record is read again under the hold: the listed one may be
	// older than an operation that has ended since.
	p, err := l.cfg.Records.WorkerPlacement(ctx, run)
	if err != nil {
		return Finding{}, err
	}
	finding := Finding{Run: run, Was: p, Now: p}
	if p.State == store.WorkerUnplaced {
		return finding, nil
	}
	if p.State == store.WorkerPlacing {
		r, kept, readErr := l.cfg.Placer.Reservation(string(run), p.Generation)
		switch {
		case errors.Is(readErr, workerplacement.ErrSuperseded):
			if leftErr := l.leftNothing(ctx, run, p); leftErr != nil {
				finding.Note = fmt.Sprintf("its generation was reserved at an earlier epoch, and nothing shows that create left nothing: %v", leftErr)
				return finding, nil
			}
			if err = l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseNotMade, l.cfg.Now()); err != nil {
				return Finding{}, err
			}
			finding.Now = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: p.Generation}
			finding.Note = "its generation was reserved at an earlier epoch, and that create left nothing"
			return finding, nil
		case readErr != nil:
			return Finding{}, readErr
		case !kept:
			finding.Note = "no create was asked for yet"
			return finding, nil
		case r.Worker == "" && r.Expired(l.cfg.Now()):
			if err = l.cfg.Records.UnplaceRun(ctx, run, p.Generation, CauseNotMade, l.cfg.Now()); err != nil {
				return Finding{}, err
			}
			finding.Now = store.WorkerPlacement{State: store.WorkerUnplaced, Generation: p.Generation}
			finding.Note = "no worker was selected before the create's time to start had passed"
			return finding, nil
		case r.Worker == "":
			finding.Note = "no worker is selected yet"
			return finding, nil
		}
		if finding.Now, finding.Note, err = l.settle(ctx, run, p, r, lists); err != nil {
			return Finding{}, err
		}
		return finding, nil
	}
	worker := p.Worker
	vms, err := l.listed(ctx, worker, lists)
	if err != nil {
		finding.Note = fmt.Sprintf("worker %s did not answer: %v", worker, err)
		return finding, nil
	}
	vm, ok := vms[string(run)]
	switch {
	case !ok || vm.GetGeneration() != p.Generation:
		finding.Note = fmt.Sprintf("worker %s does not list the sandbox of generation %d", worker, p.Generation)
	case p.State == store.WorkerReleasing:
		finding.Note = fmt.Sprintf("worker %s still holds the sandbox of a release under way", worker)
	case !vm.GetBooted():
		finding.Note = fmt.Sprintf("worker %s holds the sandbox, which never started", worker)
	}
	return finding, nil
}
