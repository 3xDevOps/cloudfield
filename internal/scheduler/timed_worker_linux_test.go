package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

func TestTimedReleaseKeepsWorkerPlacement(t *testing.T) {
	for _, phase := range []string{"before deadline", "during proof", "before park"} {
		t.Run(phase, func(t *testing.T) {
			p := &proofs{}
			e := timedEnv(t, p)
			ctx := t.Context()
			db, openErr := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
			if openErr != nil {
				t.Fatal(openErr)
			}
			t.Cleanup(func() { _ = db.Close() })
			run := e.finishedAsleep(t, 2*time.Hour)
			cid := e.cid(t, run)
			place := func() {
				now := time.Now().UTC()
				if err := db.AssignRunToWorkers(ctx, run, now); err != nil {
					t.Error(err)
					return
				}
				generation, err := db.ReserveWorkerGeneration(ctx, run, 0, now)
				if err != nil {
					t.Error(err)
					return
				}
				if err = db.PlaceRunOnWorker(ctx, run, generation, "worker-a", now); err != nil {
					t.Error(err)
				}
			}
			want := 0
			if phase == "before park" {
				p.err = &needsPark{error: errors.New("checkout needs an image")}
				e.sched.images, e.sched.parks = noImages{}, &selectionParks{}
			}
			if phase != "before deadline" {
				p.during = place
				want = 1
			} else {
				place()
			}
			waitFor(t, "worker hold", func() bool {
				e.sched.releaseIdle(ctx)
				return e.timedHold(run) == timedRemoteHold
			})
			entry := e.entryOf(run)
			e.sched.mu.Lock()
			kept := entry.end == nil && entry.containerID == cid && !entry.gone && !entry.asleepSince.IsZero() && entry.timed.Due.Equal(entry.timed.Finished.Add(time.Hour))
			e.sched.mu.Unlock()
			placement, err := db.WorkerPlacement(ctx, run)
			if !kept || p.asked() != want || e.rt.byName(string(run)) == nil || err != nil || placement.Worker != "worker-a" || placement.Generation != 1 {
				t.Fatalf("kept %v, proofs %d, placement %+v, error %v", kept, p.asked(), placement, err)
			}
			sc, err := e.sched.readSidecar(run)
			if err != nil || sc.Ending != nil || want == 1 && sc.Timed.Retry.IsZero() {
				t.Fatalf("release intent or retry incorrect: %v", err)
			}
		})
	}
}

type timedWorkerLink struct {
	profileWorker
	*workerCaptureFixture
	journal       *workerrelease.Deliveries
	phase         string
	powerOff      func()
	stages, sends int
}

func (w *timedWorkerLink) TimedReleaseEnabled() bool { return true }

func (w *timedWorkerLink) TimedReleaseTarget(context.Context, domain.RunID) (store.WorkerCaptureIntent, error) {
	return w.intent, nil
}

func (w *timedWorkerLink) ReleaseTimed(ctx context.Context, i store.WorkerCaptureIntent, at time.Time,
	stage func(context.Context, artifact.Capture) error,
	approve func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error)) (store.WorkerReturn, error) {
	var none store.WorkerReturn
	if i != w.intent || !at.Equal(w.at) {
		return none, errors.New("release intent changed")
	}
	send := func(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		point, park, err := workercapture.Stored(ctx, w.db, op)
		if err != nil {
			return workerrelease.Confirmation{}, err
		}
		switch w.phase {
		case "lost reply":
			if w.sends == 0 {
				if killErr := w.s.Kill(ctx, i.Run, w.run.MemberID); !errors.Is(killErr, errReleasing) {
					return workerrelease.Confirmation{}, errors.New("kill did not refuse the running release")
				}
			}
		case "new work after stop":
			w.s.NoteWork(i.Run)
		case "missing archive":
			w.archive.kept = nil
		case "message during export":
			prompt := domain.AgentPrompt{MessageID: "later", Text: "continue"}
			outcome, messageErr := w.s.Inject(ctx, i.Run, w.run.MemberID, prompt, false, nil)
			if messageErr != nil || outcome != acphost.OutcomeQueued {
				return workerrelease.Confirmation{}, errors.New("message during export was not queued")
			}
		}
		digest, err := approve(ctx, op, point, park)
		if err != nil {
			return workerrelease.Confirmation{}, err
		}
		sc, err := w.s.readSidecar(i.Run)
		if err != nil || sc.Ending == nil || sc.Ending.Step != protocol.SandboxStepRemove {
			return workerrelease.Confirmation{}, errors.New("removal is not recorded")
		}
		if w.phase == "message during export" && !sc.Ending.StartAfter {
			return workerrelease.Confirmation{}, errors.New("missing request for a new sandbox")
		}
		w.sends++
		if w.phase == "lost reply" && w.sends == 1 {
			return workerrelease.Confirmation{}, errors.New("lost reply")
		}
		return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, nil
	}
	p, err := w.db.WorkerPlacement(ctx, i.Run)
	if err != nil {
		return none, err
	}
	var confirmed workerrelease.Confirmation
	if p.State == store.WorkerPlaced {
		w.stages++
		if w.phase == "new use" {
			w.s.NoteUse(i.Run)
		}
		if err = stage(ctx, w.frozen); err != nil {
			return none, err
		}
		if w.powerOff != nil {
			w.powerOff()
		}
		op, inv, exportErr := w.export(ctx)
		if exportErr != nil {
			return none, exportErr
		}
		confirmed, err = w.journal.Deliver(ctx, op, inv, send)
	} else {
		_, confirmed, err = w.journal.Resume(ctx, i.ID, send)
	}
	if err != nil {
		return none, err
	}
	src := store.WorkerReturn{Worker: i.Worker, Generation: i.Generation, Wake: i.Wake, Operation: confirmed.ID, Digest: confirmed.OperationDigest}
	return src, w.db.UnplaceReleasedRun(ctx, i.Run, src, at)
}

type busyWorkerArchive struct {
	*workerArchive
	s *Scheduler
}

func (a busyWorkerArchive) CaptureWork(ctx context.Context, r *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
	receipts, err := a.workerArchive.CaptureWork(ctx, r, c)
	a.s.NoteWork(r.ID)
	return receipts, err
}

type workerSource struct {
	runtime.Runtime
	destroyed bool
}

func (r *workerSource) Destroy(context.Context, runtime.ID) error {
	r.destroyed = true
	return errors.New("worker sandbox reached generic destroy")
}

func workerSubsession(t *testing.T, f *workerCaptureFixture, finished time.Time) (*gitengine.Engine, domain.RunID) {
	t.Helper()
	ctx, ws, member := t.Context(), f.run.WorkspaceID, f.run.MemberID
	parent := &domain.Run{WorkspaceID: ws, MemberID: member, Task: "parent", Harness: "fake", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := f.db.CreateRun(ctx, parent); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.db.ReserveChild(ctx, &domain.ChildReservation{
		RunID: f.run.ID, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: ws,
		OwnerID: member, AccountID: member, Harness: "fake", Mode: domain.LaunchACP,
		Purpose: "help", Task: f.run.Task, IdempotencyKey: "child", RequestHash: "child",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.AppendCoordReport(ctx, &store.CoordReport{
		CreatedAt: finished, WorkspaceID: ws, RunID: f.run.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done",
	}); err != nil {
		t.Fatal(err)
	}
	git, err := gitengine.New(gitengine.Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir(), CarryGitWork: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = git.Close() })
	repo, err := git.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	base := runGit(t, repo, "commit-tree", runGit(t, repo, "mktree"), "-m", "base")
	runGit(t, repo, "update-ref", "refs/heads/main", base)
	dir, branch, err := git.CreateRunCheckout(ctx, ws, f.run.ID, "main", f.run.Task, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.SetRunCheckout(ctx, f.run.ID, dir, branch); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "work.txt"), []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	return git, parent.ID
}

func TestTimedWorkerReleaseUsesOnlyTheConfirmedCapture(t *testing.T) {
	for _, phase := range []string{
		"confirmed", "attached keeper", "lost reply", "new use", "new work before stop", "stage failed",
		"new work after stop", "message during export", "missing archive", "publish failed", "workspace bound",
	} {
		t.Run(phase, func(t *testing.T) {
			ctx, f := t.Context(), newWorkerCapture(t)
			run := f.run.ID
			if err := f.db.SetRunMode(ctx, run, domain.LaunchACP, true); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.UpdateRunStatus(ctx, run, domain.RunRunning, "", domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			at := f.at.Add(-2 * time.Hour)
			var git *gitengine.Engine
			var parent domain.RunID
			if phase == "lost reply" {
				git, parent = workerSubsession(t, f, at)
			}
			journal := t.TempDir()
			link := &timedWorkerLink{workerCaptureFixture: f, phase: phase}
			source, proof := &workerSource{}, &proofs{}
			f.vm.Runtime = source
			f.git.failCapture = phase == "stage failed"
			f.git.failPublic = phase == "publish failed"
			if phase == "workspace bound" {
				f.git.refusal = gitengine.ErrCapturePublishBound
			}
			start := func() {
				var err error
				if link.journal, err = workerrelease.OpenDeliveries(journal, workerrelease.LocalDisk); err != nil {
					t.Fatal(err)
				}
				s := f.s
				s.cfg.Store, s.cfg.WorkerSessions = f.db, link
				s.cfg.WorkProof, s.cfg.ReturnProof = proof, proof
				s.cfg.FinishedReleaseAfter, s.cfg.sleepAnyAgent = time.Hour, true
				s.cfg.RemoveAll = func(_ context.Context, path string) error { return os.RemoveAll(path) }
				s.acp, s.superCtx, s.capture = newACPDriver(s), ctx, f.archive
				if git != nil {
					s.capture, s.cfg.HelperReleaseAfter = git, 15*time.Minute
				}
			}
			if phase == "confirmed" {
				older, first := f.workerCapture, f.frozen
				older.at = f.at.Add(-time.Minute)
				first.At = older.at
				if err := older.Stage(ctx, first); err != nil {
					t.Fatal(err)
				}
			}
			start()
			conversation := "conversation-1"
			if phase == "attached keeper" {
				f.nativeSession(t, domain.LaunchACP, &link.profileWorker)
				conversation = workerNativeID
			}
			row, err := f.db.GetRun(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			entry := f.s.entryFromSidecar(row, sidecar{ContainerID: "vm", AsleepSince: &at, AgentSessionID: conversation, Timed: timedClock{Finished: at}})
			f.s.runs[run] = entry
			wakeAttempted := false
			switch phase {
			case "attached keeper":
				rt := newACPRuntime(t)
				rt.containers[entry.containerID] = &fakeContainer{}
				source.Runtime = rt
				path := f.s.cfg.PTY.ItemLogPath(run)
				d := f.s.acp
				exec, keeper, bridge, keepErr := d.startKept(ctx, entry, rt, entry.containerID, "mock", []string{"acp-mock"}, nil)
				if keepErr != nil {
					t.Fatal(keepErr)
				}
				defer rt.dropAdapters(t)
				agent := &acpRun{exec: exec, keeper: keeper, bridge: bridge}
				agent.session, err = acphost.Start(ctx, keeper.Reader(), keeper.Writer(), acphost.Config{
					LogPath: path, Cwd: "/workspace",
					Lost: func() bool { return !d.stopping(agent) && f.s.lostWorker(run, agent) },
				})
				if err != nil {
					t.Fatal(err)
				}
				d.setRun(run, agent)
				rt.deafen()
				link.powerOff = func() {
					before, readErr := os.ReadFile(path)
					if readErr != nil || len(before) == 0 {
						t.Errorf("read the staged history: %v", readErr)
					}
					_, _ = bridge.Stop(ctx, 0)
					d.watch(entry, agent)
					after, readErr := os.ReadFile(path)
					if readErr != nil || !bytes.Equal(before, after) || d.current(run) != nil {
						t.Errorf("power-off changed the sealed history or left a disconnected agent: %v", readErr)
					}
				}
			case "new work before stop":
				f.s.capture = busyWorkerArchive{f.archive, f.s}
			case "message during export":
				f.git.GitEngine = newFakeGit(t.TempDir())
				f.s.parked = make(map[domain.RunID]*parked)
				// Observe the queued wake at the compute check, before it can boot a sandbox.
				f.s.cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) {
					wakeAttempted = entry.gone
					return wakeAttempted, false
				}}
			}
			if !f.s.tryTimedRelease(ctx, entry, f.at) {
				t.Fatalf("release did not start: %s", entry.timedHold)
			}
			f.s.wg.Wait()
			if phase == "lost reply" {
				p, placeErr := f.db.WorkerPlacement(ctx, run)
				if placeErr != nil || p.State != store.WorkerReleasing || entry.gone || entry.end == nil || entry.end.Step != protocol.SandboxStepRemove || link.sends != 1 {
					t.Fatalf("unconfirmed release: placement %s, sends %d, error %v", p.State, link.sends, placeErr)
				}
				if entry.endDone != nil || entry.end.RetryAt.IsZero() {
					t.Fatal("unconfirmed release is not waiting to retry")
				}
				if killErr := f.s.Kill(ctx, run, f.run.MemberID); !errors.Is(killErr, errReleasing) || entry.killRequested {
					t.Fatalf("kill during retry returned %v", killErr)
				}
				if entry.end.Timed == nil || entry.end.Timed.Rule != timedHelper {
					t.Fatal("release did not use the subsession rule")
				}
				raw, readErr := os.ReadFile(f.s.sidecarPath(run))
				if readErr != nil {
					t.Fatal(readErr)
				}
				if err = InspectTimedWorker(raw, row.WorkspaceID, f.intent, f.at); err != nil {
					t.Fatal(err)
				}
				wrong := f.intent
				wrong.Wake++
				if InspectTimedWorker(raw, row.WorkspaceID, wrong, f.at) == nil || InspectTimedWorker(raw, row.WorkspaceID, f.intent, f.at.Add(time.Second)) == nil {
					t.Fatal("accepted a sidecar for another capture")
				}
				var sc sidecar
				if err = json.Unmarshal(raw, &sc); err != nil {
					t.Fatal(err)
				}
				sc.Ending.WorkerStopping = false
				damaged, marshalErr := json.Marshal(sc)
				if marshalErr != nil || InspectTimedWorker(damaged, row.WorkspaceID, f.intent, f.at) == nil {
					t.Fatalf("missing stop decision: %v", marshalErr)
				}
				if err = os.RemoveAll(row.Worktree); err != nil {
					t.Fatal(err)
				}
				f.reopen(t)
				f.s, _ = f.scheduler(t)
				delete(f.s.runs, run)
				start()
				recovery := workerRecovery{s: f.s, run: run}
				if err = recovery.try(ctx, &recoveringWorkers{}); err != nil {
					t.Fatal(err)
				}
				entry = f.s.runs[run]
				f.s.cfg.Now = func() time.Time { return f.at.Add(time.Hour) }
				f.s.drainOne(ctx)
				f.s.wg.Wait()
			}
			if source.destroyed || f.vm.boots != 0 || f.vm.removed || proof.asked() != 0 || link.stages != 1 {
				t.Fatal("release bypassed the worker or staged twice")
			}
			p, err := f.db.WorkerPlacement(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "publish failed" {
				_, marked, readErr := f.db.ReleasedTree(ctx, run)
				if readErr != nil || marked || p.State != store.WorkerReleasing || entry.gone || entry.end == nil ||
					entry.end.RetryAt.IsZero() || link.sends != 0 || len(f.git.published) != 1 {
					t.Fatalf("publish did not hold removal: %v", readErr)
				}
				return
			}
			if phase == "missing archive" {
				_, _, decision, readErr := f.db.WorkerCapture(ctx, f.intent)
				if readErr != nil || decision != (artifact.Digest{}) || p.State != store.WorkerReleasing || entry.gone ||
					entry.end == nil || !entry.end.WorkerStopping || entry.end.Step != protocol.SandboxStepSave || entry.end.RetryAt.IsZero() || link.sends != 0 || !f.vm.saved {
					t.Fatalf("missing archive did not hold removal: %v", readErr)
				}
				return
			}
			if phase == "new use" || phase == "new work before stop" || phase == "stage failed" {
				if p.State != store.WorkerPlaced || entry.gone || entry.end != nil || entry.timed.Retry.IsZero() || link.sends != 0 || f.vm.saved {
					t.Fatal("stage failure did not leave the original sandbox asleep and placed")
				}
				return
			}
			if phase == "message during export" && (!wakeAttempted || f.s.Awaiting(run, "later") != store.CauseSandbox) {
				t.Fatalf("message lost or no wake attempted after release: wake %t", wakeAttempted)
			}
			want := 1
			if phase == "lost reply" {
				want++
			}
			tree, released, err := f.db.ReleasedTree(ctx, run)
			if err != nil || !released || p.State != store.WorkerUnplaced || !entry.gone || entry.end != nil || link.sends != want {
				t.Fatalf("release: tree %t, placement %s, sends %d, error %v", released, p.State, link.sends, err)
			}
			if git == nil && len(f.git.published) != 1 {
				t.Fatalf("published %d times, want once", len(f.git.published))
			}
			if git != nil {
				dir, _, checkoutErr := git.CreateRunCheckout(ctx, row.WorkspaceID, parent, "main", "parent", "")
				if checkoutErr != nil {
					t.Fatal(checkoutErr)
				}
				ref := "refs/remotes/children/" + string(run)
				if _, err = git.FetchCaptured(ctx, row.WorkspaceID, tree, parent, ref); err != nil {
					t.Fatalf("fetch the released subsession after recovery: %v", err)
				}
				if got := runGit(t, dir, "show", ref+":work.txt"); got != "saved" {
					t.Fatalf("parent fetched %q, want the subsession's uncommitted work", got)
				}
			}
		})
	}
}
