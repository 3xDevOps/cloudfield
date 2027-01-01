package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type workerGitLink struct {
	*timedWorkerLink
	point    artifact.Point
	attempts int
	offline  bool
}

func (*workerGitLink) CaptureGitOnly() bool      { return true }
func (*workerGitLink) TimedReleaseEnabled() bool { return false }

func (l *workerGitLink) TimedReleaseTarget(context.Context, domain.RunID) (store.WorkerCaptureIntent, error) {
	if l.offline {
		return store.WorkerCaptureIntent{}, errors.New("worker unavailable")
	}
	return l.intent, nil
}

func (l *workerGitLink) CaptureWorkerGit(ctx context.Context, i store.WorkerCaptureIntent, stage func(context.Context, artifact.Point) error) error {
	if i != l.intent {
		return store.ErrConflict
	}
	l.attempts++
	if l.phase == "message" {
		prompt := domain.AgentPrompt{MessageID: "later", Text: "continue"}
		outcome, err := l.s.Inject(ctx, i.Run, l.run.MemberID, prompt, false, nil)
		if err != nil || outcome != acphost.OutcomeQueued {
			return errors.New("message was not queued")
		}
		return errors.New("interrupted")
	}
	if err := stage(ctx, l.point); err != nil {
		return err
	}
	if l.phase == "lost reply" && l.attempts == 1 {
		return errors.New("lost reply")
	}
	return nil
}

func TestWorkerGitEnd(t *testing.T) {
	for _, phase := range []string{"ordinary", "timed", "lost reply", "different point", "offline", "exit", "message", "resume", "gone", "timed restart"} {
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
			link.offline = phase == "offline"
			wakeAttempted := false
			if phase == "message" || phase == "resume" {
				f.git.GitEngine = newFakeGit(t.TempDir())
				s.parked = make(map[domain.RunID]*parked)
				s.cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) {
					wakeAttempted = e.end == nil
					return wakeAttempted, false
				}}
			}
			if phase == "gone" {
				e.gone = true
				var marker endIntent
				s.markWorkerGitLocked(e, &marker)
				if marker.WorkerGit != nil {
					t.Fatal("a missing sandbox started capture")
				}
				return
			}
			if phase == "timed restart" {
				intent := endIntent{Kind: endKindReleasing, Step: protocol.SandboxStepSave, Timed: &timedIntent{Worker: &timedWorker{Intent: f.intent, At: f.at}}}
				s.markWorkerGitLocked(e, &intent)
				if intent.WorkerGit == nil || intent.WorkerGit.timedWorker != *intent.Timed.Worker {
					t.Fatal("initial timed intent omitted its capture")
				}
				e.end = &intent
				if err = s.writeSidecar(e.sidecar()); err != nil {
					t.Fatal(err)
				}
				delete(s.runs, run)
				s.cfg.WorkerSessions = link.timedWorkerLink
				if err = (&workerRecovery{s: s, run: run}).try(ctx, nil); err != nil {
					t.Fatal(err)
				}
				e = s.runs[run]
				s.runEnd(e)
				if e.end == nil || e.end.WorkerGit == nil || link.stages != 0 || link.sends != 0 || e.end.RetryAt.IsZero() {
					t.Fatal("changed mode lost the pending capture")
				}
				return
			}
			if phase == "exit" {
				s.recordExitObserved(e, 0)
				s.finalize(e, 0)
				if e.end == nil || e.end.WorkerGit == nil || !e.end.WorkerGit.Exited || s.nextEndLocked(nil) != nil || link.attempts != 0 || e.gone {
					t.Fatal("exited guest was retried or released")
				}
				return
			}
			if phase == "timed" || phase == "message" || phase == "resume" {
				if !s.tryTimedRelease(ctx, e, f.at) {
					t.Fatalf("release did not start: %s", e.timedHold)
				}
			} else if _, err = s.startEnd(e, endIntent{Outcome: domain.RunCompleted}, nil); err != nil {
				t.Fatal(err)
			}
			s.wg.Wait()
			if phase == "resume" {
				if e.end == nil || !e.end.gitStaged() {
					t.Fatal("missing staged end")
				}
				if err = s.Resume(ctx, run, f.run.MemberID); !errors.Is(err, errReleasing) {
					t.Fatal(err)
				}
				s.wg.Wait()
			}
			if phase == "message" || phase == "resume" {
				if !wakeAttempted || e.end != nil || e.finalizing || e.gone || link.attempts != 1 || link.sends != 0 || source.destroyed {
					t.Fatalf("wake %v, end %+v, gone %v", wakeAttempted, e.end, e.gone)
				}
				// The unchanged sandbox still exists. Check the queue itself, not its missing-sandbox reason.
				if phase == "message" && !s.TakeBackHeld(run, "later") {
					t.Fatal("message lost")
				}
				return
			}
			if e.end == nil || e.end.WorkerGit == nil || link.attempts != 1 && !link.offline {
				t.Fatalf("capture attempts %d, end %+v", link.attempts, e.end)
			}
			if phase == "lost reply" || link.offline {
				if e.end.gitStaged() || e.end.RetryAt.IsZero() || !link.offline && e.end.WorkerGit.State != point.Manifest {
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
				was := link.attempts
				link.offline = false
				s.runEnd(e)
				s.wg.Wait()
				if link.attempts != was+1 {
					t.Fatal("capture did not retry")
				}
			}
			p, err := f.db.WorkerPlacement(ctx, run)
			if err != nil || p.State != store.WorkerPlaced || e.gone || link.sends != 0 || e.end == nil || e.end.WorkerStopping {
				t.Fatalf("placement %s, end %+v, error %v", p.State, e.end, err)
			}
			if parked, parkErr := f.db.HasParkedCheckouts(ctx, run); parkErr != nil || parked {
				t.Fatalf("parked %v: %v", parked, parkErr)
			}
			if proofs, proofErr := f.db.CapturedWork(ctx, run); proofErr != nil || len(proofs) != 0 {
				t.Fatalf("release receipts %d: %v", len(proofs), proofErr)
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
