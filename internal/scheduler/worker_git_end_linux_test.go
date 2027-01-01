package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type workerGitLink struct {
	*timedWorkerLink
	point    artifact.Point
	attempts int
}

func (*workerGitLink) CaptureGitOnly() bool      { return true }
func (*workerGitLink) TimedReleaseEnabled() bool { return false }

func (l *workerGitLink) CaptureWorkerGit(ctx context.Context, i store.WorkerCaptureIntent, stage func(context.Context, artifact.Point) error) error {
	if i != l.intent {
		return store.ErrConflict
	}
	l.attempts++
	if err := stage(ctx, l.point); err != nil {
		return err
	}
	if l.phase == "lost reply" && l.attempts == 1 {
		return errors.New("lost reply")
	}
	return nil
}

func TestWorkerGitEnd(t *testing.T) {
	for _, phase := range []string{"ordinary", "timed", "lost reply", "different point"} {
		t.Run(phase, func(t *testing.T) {
			ctx, f := t.Context(), newWorkerCapture(t)
			s, run := f.s, f.run.ID
			if err := f.db.SetRunMode(ctx, run, domain.LaunchACP, true); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.UpdateRunStatus(ctx, run, domain.RunRunning, "", domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			at := f.at.Add(-2 * time.Hour)
			git, _ := workerSubsession(t, f, at)
			point, err := f.db.CaptureState(ctx, f.objects, f.frozen, []string{"home"}, strings.NewReader("state"))
			if err != nil {
				t.Fatal(err)
			}
			link := &workerGitLink{timedWorkerLink: &timedWorkerLink{workerCaptureFixture: f, phase: phase}, point: point}
			if phase == "different point" {
				link.point.Manifest[0] ^= 1
			}
			source, proof := &workerSource{}, &proofs{}
			f.vm.Runtime = source
			s.cfg.Store, s.cfg.WorkerSessions = f.db, link
			s.cfg.WorkProof, s.cfg.ReturnProof = proof, proof
			s.cfg.FinishedReleaseAfter, s.cfg.HelperReleaseAfter, s.cfg.sleepAnyAgent = time.Hour, 15*time.Minute, true
			s.acp, s.superCtx, s.capture = newACPDriver(s), ctx, git
			row, err := f.db.GetRun(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			e := s.entryFromSidecar(row, sidecar{ContainerID: "vm", AsleepSince: &at, AgentSessionID: "conversation-1", Timed: timedClock{Finished: at}})
			s.runs[run] = e
			if phase == "timed" {
				if !s.tryTimedRelease(ctx, e, f.at) {
					t.Fatalf("release did not start: %s", e.timedHold)
				}
			} else if _, err = s.startEnd(e, endIntent{Outcome: domain.RunCompleted}, nil); err != nil {
				t.Fatal(err)
			}
			s.wg.Wait()
			if e.end == nil || e.end.WorkerGit == nil || link.attempts != 1 {
				t.Fatalf("capture attempts %d, end %+v", link.attempts, e.end)
			}
			if phase == "lost reply" {
				if e.end.gitStaged() || e.end.RetryAt.IsZero() || e.end.WorkerGit.State != point.Manifest {
					t.Fatalf("lost reply: %+v", e.end)
				}
				f.reopen(t)
				s.cfg.Store, s.cfg.StatePoints = f.db, f.db
				delete(s.runs, run)
				if err = (&workerRecovery{s: s, run: run}).try(ctx, nil); err != nil {
					t.Fatal(err)
				}
				e = s.runs[run]
				if e == nil || e.end == nil || e.end.WorkerGit == nil {
					t.Fatal("lost capture after restart")
				}
				s.runEnd(e)
				s.wg.Wait()
				if link.attempts != 2 {
					t.Fatal("capture did not retry")
				}
			}
			p, err := f.db.WorkerPlacement(ctx, run)
			if err != nil || p.State != store.WorkerPlaced || e.gone || link.sends != 0 || e.end == nil || e.end.WorkerStopping {
				t.Fatalf("placement %s, end %+v, error %v", p.State, e.end, err)
			}
			if parked, err := f.db.HasParkedCheckouts(ctx, run); err != nil || parked {
				t.Fatalf("parked %v: %v", parked, err)
			}
			if proofs, err := f.db.CapturedWork(ctx, run); err != nil || len(proofs) != 0 {
				t.Fatalf("release receipts %d: %v", len(proofs), err)
			}
			_, candidates, decision, err := f.db.WorkerCapture(ctx, f.intent)
			if phase == "different point" {
				if !errors.Is(err, store.ErrNotFound) || e.end.gitStaged() || e.end.RetryAt.IsZero() {
					t.Fatalf("point change: end %+v, error %v", e.end, err)
				}
				return
			}
			if err != nil || decision != (artifact.Digest{}) || len(candidates) != 2 || !e.end.gitStaged() || e.end.WorkerGit.State != point.Manifest || s.nextEndLocked(nil) != nil {
				t.Fatalf("candidates %d, end %+v, error %v", len(candidates), e.end, err)
			}
			if err = git.VerifyCaptured(ctx, row, candidates); err != nil {
				t.Fatal(err)
			}
		})
	}
}
