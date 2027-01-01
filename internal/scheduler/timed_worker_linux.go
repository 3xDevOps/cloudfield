package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// InspectTimedWorker checks the persisted removal decision against the
// committed capture, without starting supervision or resuming the release.
func InspectTimedWorker(raw []byte, workspace domain.WorkspaceID, intent store.WorkerCaptureIntent, at time.Time) error {
	var sc sidecar
	if err := json.Unmarshal(raw, &sc); err != nil {
		return fmt.Errorf("scheduler: decode release sidecar: %w", err)
	}
	b, err := json.Marshal(sc)
	end := sc.Ending
	if err != nil || !bytes.Equal(raw, b) || sc.RunID != string(intent.Run) || sc.WorkspaceID != string(workspace) ||
		sc.ContainerID == "" || sc.TerminalMember != "" || sc.AsleepSince == nil || sc.AsleepSince.IsZero() ||
		end == nil || end.WorkerGit != nil || end.Kind != endKindReleasing || !end.WorkerStopping || end.Step != protocol.SandboxStepRemove || end.Timed == nil {
		return errors.New("scheduler: no matching worker removal decision")
	}
	t := end.Timed
	if t.Worker == nil || t.Worker.Intent != intent || !t.Worker.At.Equal(at) ||
		t.Sandbox != sandboxInstance(&supervised{containerID: runtime.ID(sc.ContainerID)}) || !t.Asleep.Equal(*sc.AsleepSince) {
		return errors.New("scheduler: the removal decision is of another worker capture")
	}
	return nil
}

type timedWorkerReleaser interface {
	TimedReleaseEnabled() bool
	TimedReleaseTarget(context.Context, domain.RunID) (store.WorkerCaptureIntent, error)
	ReleaseTimed(context.Context, store.WorkerCaptureIntent, time.Time, func(context.Context, artifact.Capture) error, func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error)) (store.WorkerReturn, error)
}

func (s *Scheduler) timedWorkers() timedWorkerReleaser {
	w, ok := s.cfg.WorkerSessions.(timedWorkerReleaser)
	_, git := s.capture.(workerCaptureGit)
	db, _ := s.cfg.StatePoints.(*store.DB)
	if !ok || !w.TimedReleaseEnabled() || !git || db == nil || s.cfg.StateObjects == nil || s.cfg.Machines != nil {
		return nil
	}
	return w
}

func (s *Scheduler) timedCaptureTarget() workerTarget {
	if w := s.workerGitCapturer(); w != nil {
		return w.TimedReleaseTarget
	}
	return s.timedTarget()
}

func (s *Scheduler) timedTarget() workerTarget {
	if w := s.timedWorkers(); w != nil {
		return w.TimedReleaseTarget
	}
	return nil
}

func (s *Scheduler) checkTimedWorker(ctx context.Context, e *supervised, t *timedIntent, commit bool) error {
	if err := s.returnStill(ctx, e.runID); err != nil {
		return err
	}
	r, err := s.readTimed(ctx, e)
	if err != nil {
		return err
	}
	working := s.agentAtWork(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := t.Worker.Intent
	if s.runs[e.runID] != e || !e.releasingLocked() || e.end.Timed != t || e.end.StartAfter || s.heldLocked(e.runID) != nil ||
		working || !r.remote || !r.single || r.machine != i.Worker || r.generation != i.Generation || sandboxInstance(e) != t.Sandbox ||
		!e.asleepSince.Equal(t.Asleep) || latest(e.lastUsed, e.timed.Work).After(t.Base) {
		return errors.New("scheduler: the sleeping session changed during capture")
	}
	facts := s.timedFactsLocked(e, r)
	facts.change, facts.remote = "", false
	now := s.cfg.Now()
	due, hold := judgeTimed(facts, now)
	if hold != "" || r.rule != t.Rule || due.IsZero() || now.Before(due) || !due.Equal(t.Due) {
		return fmt.Errorf("scheduler: the worker release is no longer due: %s", hold)
	}
	if !commit {
		return nil
	}
	return s.persistEndLocked(e, func(end *endIntent) { end.WorkerStopping = true })
}

// After the worker begins its stop there may be no guest to return to.
// A new instruction is for the next sandbox. Its arrival cannot undo a
// stop or substitute for the proof required to remove the original.
func (s *Scheduler) stoppedWorker(e *supervised, t *timedIntent, commit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[e.runID] != e || !e.releasingLocked() || e.end.Timed != t || !e.end.WorkerStopping ||
		sandboxInstance(e) != t.Sandbox || !e.asleepSince.Equal(t.Asleep) {
		return errors.New("scheduler: the worker stop does not match its recorded release")
	}
	if e.end.Step == protocol.SandboxStepRemove {
		return nil
	}
	if s.heldLocked(e.runID) != nil || e.diskHeld {
		return errors.New("scheduler: a hold prevents removal of the stopped sandbox")
	}
	if !commit {
		return nil
	}
	return s.persistEndLocked(e, func(end *endIntent) { end.Step = protocol.SandboxStepRemove })
}

func (s *Scheduler) runTimedWorker(ctx context.Context, e *supervised, intent *endIntent, result releaseResult) (bool, bool) {
	t := intent.Timed
	w := s.timedWorkers()
	i := t.Worker.Intent
	if w == nil || i.Run != e.runID {
		s.retryEnd(e, errors.New("scheduler: the recorded worker release is unavailable"))
		return false, false
	}
	c := workerCapture{s: s, intent: i, at: t.Worker.At, eligible: func(ctx context.Context) error { return s.checkTimedWorker(ctx, e, t, false) }}
	stage := func(ctx context.Context, frozen artifact.Capture) error {
		// A halted guest keeps its ACP attachment. Serialize the seal with
		// its watch, then let go before power-off can append a disconnect.
		nativeACP := s.cfg.NativeDir != "" && s.acp != nil && s.acp.current(i.Run) != nil
		if nativeACP {
			defer s.acp.lockOp(i.Run)()
		}
		if err := c.Stage(ctx, frozen); err != nil {
			return err
		}
		if err := s.checkTimedWorker(ctx, e, t, true); err != nil {
			return err
		}
		if nativeACP {
			if agent := s.acp.letGo(i.Run); agent != nil {
				agent.release()
			} else {
				s.acp.abandon(i.Run)
			}
		}
		return nil
	}
	stopped := c
	stopped.eligible = func(context.Context) error { return s.stoppedWorker(e, t, false) }
	db := s.cfg.StatePoints.(*store.DB)
	approve := func(ctx context.Context, op workerrelease.Operation, point artifact.Point, park artifact.Park) (artifact.Digest, error) {
		digest, err := stopped.Approve(ctx, op, point, park)
		if err == nil {
			err = s.stoppedWorker(e, t, true)
		}
		if err != nil {
			return artifact.Digest{}, err
		}
		// A parent fetches the release's private commit even if the
		// workspace refuses the pack. The worker's park remains intact.
		r, err := stopped.current(ctx, db, point.Capture, store.WorkerReleasing)
		if err != nil {
			return artifact.Digest{}, err
		}
		_, candidates, decided, err := db.WorkerCapture(ctx, i)
		if err != nil {
			return artifact.Digest{}, err
		}
		if decided != digest {
			return artifact.Digest{}, store.ErrConflict
		}
		err = s.commitCapturedGit(ctx, e, intent, r, candidates)
		if err != nil && !errors.Is(err, gitengine.ErrCapturePublishBound) && !gitengine.Refused(err) {
			return artifact.Digest{}, err
		}
		return digest, nil
	}
	src, err := w.ReleaseTimed(ctx, i, c.at, stage, approve)
	if err == nil {
		err = confirmTimedWorker(ctx, db, i, src)
		if err == nil {
			result.saved, result.removed = true, true
			return s.releaseDone(ctx, e, nil, result)
		}
	} else {
		return false, s.returnWorkerGuest(ctx, db, e, t, i, err)
	}
	s.retryEnd(e, err)
	return false, false
}

func (s *Scheduler) returnWorkerGuest(ctx context.Context, db *store.DB, e *supervised, t *timedIntent, i store.WorkerCaptureIntent, err error) bool {
	if p, readErr := db.WorkerPlacement(ctx, i.Run); readErr == nil && p.State == store.WorkerPlaced && p.Generation == i.Generation && p.Worker == i.Worker {
		// A manual release can have paused a previously awake guest.
		// An unanswered pause still owes a wake, but keeps its awake slot.
		halted := t == nil && s.runHalted(ctx, i.Run)
		s.mu.Lock()
		if s.runs[i.Run] == e && e.releasingLocked() && e.end.Timed == t && e.end.Step != protocol.SandboxStepRemove &&
			(t != nil || e.end.StartAfter) {
			start := e.end.StartAfter
			sc := e.sidecar()
			sc.Ending = nil
			mark := t == nil && e.asleepSince.IsZero()
			if mark {
				at := s.cfg.Now().UTC()
				sc.AsleepSince, sc.Paused = &at, true
			}
			if t != nil {
				sc.Timed.Retry = s.cfg.Now().Add(timedRetry)
			}
			if writeErr := s.writeSidecar(sc); writeErr == nil {
				if start && e.end.WorkerGit != nil {
					e.drainAfterCapture = true
				}
				e.end, e.finalizing = nil, false
				if mark {
					e.asleepSince, e.paused = *sc.AsleepSince, true
					e.asleepRunning, e.asleepHalted = true, halted
					// Recovery adopts the end without an attached agent.
					e.asleepHeld, e.captureAttached, e.asleepOnWorker = e.waitStarted, e.waitStarted, !e.waitStarted
				}
				if t != nil {
					e.timed.Retry = sc.Timed.Retry
				}
				s.mu.Unlock()
				if t != nil {
					s.timedHeld(e, "F5: "+err.Error(), timedRetry, t)
				}
				s.publishSleep(e)
				return start
			} else {
				err = errors.Join(err, writeErr)
			}
		}
		s.mu.Unlock()
	}
	s.retryEnd(e, err)
	return false
}

func confirmTimedWorker(ctx context.Context, db *store.DB, i store.WorkerCaptureIntent, src store.WorkerReturn) error {
	_, _, digest, err := db.WorkerCapture(ctx, i)
	if err != nil {
		return err
	}
	recorded, err := db.WorkerReturnOf(ctx, i.Run)
	if err != nil {
		return err
	}
	if src != recorded || src.Generation != i.Generation || src.Worker != i.Worker || src.Operation != i.ID || src.Wake != i.Wake || digest == (artifact.Digest{}) || src.Digest != digest {
		return errors.New("scheduler: the worker did not confirm this release")
	}
	return db.ReleaseCapture(ctx, i.Run, i.Generation, i.Wake, []domain.RunID{i.Run})
}
