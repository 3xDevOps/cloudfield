package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

func (s *workerSessions) TimedReleaseEnabled() bool {
	return s.timedRelease && !s.captureGitOnly && !s.joined && s.confirmRelease != nil
}

func (s *workerSessions) CaptureGitOnly() bool {
	return s.captureGitOnly && !s.joined && !s.timedRelease
}

func (s *workerSessions) CaptureWorkerGit(ctx context.Context, i store.WorkerCaptureIntent, stage func(context.Context, artifact.Point) error) error {
	if !s.CaptureGitOnly() || i.Team != s.placing.Team || i.Controller != s.placing.Controller ||
		i.Epoch != s.placing.Epoch || i.ID != timedReleaseID(i.Run, i.Generation, i.Wake) {
		return store.ErrConflict
	}
	return s.lifecycle.CapturePaused(ctx, i, stage)
}

func timedReleaseID(run domain.RunID, generation int64, wake uint64) string {
	return fmt.Sprintf("stopped-%s-%d-%d", run, generation, wake)
}

// TimedReleaseTarget binds a new intent to the placement and create the
// controller kept and the wake the worker lists on its admitted link.
func (s *workerSessions) TimedReleaseTarget(ctx context.Context, run domain.RunID) (store.WorkerCaptureIntent, error) {
	var none store.WorkerCaptureIntent
	if !s.TimedReleaseEnabled() && !s.CaptureGitOnly() {
		return none, errors.New("server: timed release on workers is disabled")
	}
	p, err := s.db.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	if p.State != store.WorkerPlaced || p.Worker == "" || p.Generation < 1 {
		return none, fmt.Errorf("server: session %s has no placed worker sandbox", run)
	}
	listing, cancel := context.WithTimeout(ctx, listLimit)
	defer cancel()
	r, err := s.made(string(run), p.Generation)
	st, selected := r.Statement()
	earlier := errors.Is(err, workerplacement.ErrSuperseded)
	switch {
	case earlier:
		old, readErr := s.earlierAdmitted(listing, run, p.Generation)
		if readErr != nil {
			return none, readErr
		}
		st = old.Statement
	case err != nil:
		return none, err
	case !selected || r.Operator != s.placing.Operator || st.Epoch != s.placing.Epoch:
		return none, workerplacement.ErrNoSelection
	}
	if st.Session != string(run) || st.Generation != p.Generation || st.Worker != p.Worker || st.CreateID == "" ||
		st.Cell != s.placing.Cell || st.Team != s.placing.Team || st.Controller != s.placing.Controller {
		return none, fmt.Errorf("server: the stored create does not match the placement of session %s", run)
	}
	conn, _, err := s.reach(ctx, p.Worker)
	if err != nil {
		return none, err
	}
	list, err := conn.List(listing)
	if err != nil {
		return none, fmt.Errorf("server: list sandboxes on worker %s: %w", p.Worker, err)
	}
	var wake uint64
	for _, vm := range list.GetVms() {
		if vm.GetRunId() != string(run) {
			continue
		}
		if wake != 0 || vm.GetGeneration() != p.Generation || vm.GetWake() == 0 || (earlier && !vm.GetPaused()) ||
			list.GetGroupFrozen() || vm.GetFrozen() || len(vm.GetHolds()) != 0 || vm.GetPartial() ||
			!vm.GetBooted() || !vm.GetUnitActive() || vm.GetExited() || vm.GetSaved() {
			return none, fmt.Errorf("server: worker %s cannot confirm one active sandbox for session %s generation %d", p.Worker, run, p.Generation)
		}
		wake = vm.GetWake()
	}
	if wake == 0 {
		return none, fmt.Errorf("server: worker %s lists no sandbox for session %s", p.Worker, run)
	}
	current, err := s.db.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	if current != p {
		return none, store.ErrConflict
	}
	return store.WorkerCaptureIntent{
		ID: timedReleaseID(run, p.Generation, wake), Run: run, Generation: p.Generation, Wake: wake,
		Worker: p.Worker, Team: st.Team, Controller: st.Controller, Epoch: s.placing.Epoch, CreateID: st.CreateID,
	}, nil
}

// ReleaseTimed also accepts a retry after the worker removed the sandbox.
// The lifecycle checks the stored operation before asking for the guest.
func (s *workerSessions) ReleaseTimed(ctx context.Context, i store.WorkerCaptureIntent, at time.Time,
	stage func(context.Context, artifact.Capture) error,
	approve func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error)) (store.WorkerReturn, error) {
	if !s.TimedReleaseEnabled() || i.Team != s.placing.Team || i.Controller != s.placing.Controller ||
		i.Epoch != s.placing.Epoch || i.ID != timedReleaseID(i.Run, i.Generation, i.Wake) {
		return store.WorkerReturn{}, fmt.Errorf("server: no matching timed release of session %s on this controller", i.Run)
	}
	return s.lifecycle.ReleaseStopped(ctx, i.Run, workerlifecycle.StoppedRelease{
		Worker: i.Worker, Generation: i.Generation, Epoch: i.Epoch, CreateID: i.CreateID,
		Wake: i.Wake, At: at, Stage: stage, Approve: approve,
	})
}
