package scheduler

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// leftByAnOlderServer stops e's scheduler and leaves each of runs as a
// server before this one left a session it closed: the row ended as merged,
// with the reason the upgrade rewrites a kept sandbox's to, and the sandbox
// frozen with a record that kept it for 30 days.
func leftByAnOlderServer(t *testing.T, e *testEnv, runs ...*domain.Run) {
	t.Helper()
	ctx := t.Context()
	records := make(map[domain.RunID]sidecar, len(runs))
	e.sched.mu.Lock()
	for _, r := range runs {
		records[r.ID] = e.sched.runs[r.ID].sidecar()
	}
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	until := time.Now().UTC().Add(30 * 24 * time.Hour)
	for _, r := range runs {
		sc := records[r.ID]
		sc.Paused = true
		if err := e.rt.Pause(ctx, runtime.ID(sc.ContainerID)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(sc)
		var fields map[string]any
		if err == nil {
			err = json.Unmarshal(raw, &fields)
		}
		if err != nil {
			t.Fatal(err)
		}
		fields["retained"], fields["retained_until"] = true, until
		if raw, err = json.Marshal(fields); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(e.sched.sidecarPath(r.ID), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// waitEnded waits for run's end on s to remove its record.
func waitEnded(t *testing.T, s *Scheduler, run domain.RunID) {
	t.Helper()
	waitFor(t, "the end of "+string(run)+" to finish", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runs[run] == nil
	})
}

func (g *fakeGit) commitCount(run domain.RunID) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.commits[run])
}

func TestAFirstStartDestroysNothingBeforeItIsReady(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	first, firstSandbox := e.launchFake(t, "kept first")
	second, secondSandbox := e.launchFake(t, "kept second")
	leftByAnOlderServer(t, e, first, second)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []struct {
		run     *domain.Run
		sandbox *fakeContainer
	}{{first, firstSandbox}, {second, secondSandbox}} {
		id := kept.run.ID
		if got := e.rt.byName(string(id)); got != kept.sandbox || got.currentState() != "paused" {
			t.Fatalf("sandbox of %s after recovery = %v; want the kept one, still frozen", id, got)
		}
		if got := s2.Sandbox(id); got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepWaitToSave {
			t.Fatalf("sandbox state of %s after recovery = %+v; want ending, waiting to save", id, got)
		}
		sc, err := s2.readSidecar(id)
		if err != nil || sc.Ending == nil || sc.Ending.Step != protocol.SandboxStepSave || sc.Ending.Outcome != domain.RunMerged || sc.Ending.Reason != "closed" {
			t.Fatalf("record of %s after recovery = %+v, %v; want an end of the merged session that saves first", id, sc, err)
		}
		if row, err := e.db.GetRun(ctx, id); err != nil || row.Status != domain.RunMerged || row.Reason != "closed" {
			t.Fatalf("row of %s after recovery = %+v, %v; want it as it ended", id, row, err)
		}
		if n := e.git.commitCount(id); n != 0 {
			t.Fatalf("recovery made %d commits in %s; want none before the drain", n, id)
		}
		if !s2.RetainsContainer(ctx, id) {
			t.Fatalf("%s does not count as keeping its sandbox, so coordination recovery would remove the directory its VM mounts to boot", id)
		}
	}
}

func TestTheDrainTakesOneSandboxPerPassOffTheLoop(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	var runs []*domain.Run
	for _, task := range []string{"kept one", "kept two", "kept three"} {
		run, _ := e.launchFake(t, task)
		runs = append(runs, run)
	}
	entered, proceed := make(chan domain.RunID, len(runs)), make(chan struct{})
	e.git.commitHook = func(run domain.RunID, _ string) {
		entered <- run
		<-proceed
	}
	leftByAnOlderServer(t, e, runs...)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	release := sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(release)
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	pass := func() {
		t.Helper()
		returned := make(chan struct{})
		go func() {
			s2.drainOne(ctx)
			close(returned)
		}()
		select {
		case <-returned:
		case <-time.After(5 * time.Second):
			t.Fatal("a pass waited for the end it started")
		}
	}
	pass()
	started := <-entered
	pass()
	pass()
	select {
	case run := <-entered:
		t.Fatalf("passes while %s ended started the end of %s too", started, run)
	case <-time.After(200 * time.Millisecond):
	}
	if got := s2.Sandbox(started); got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepSave {
		t.Fatalf("sandbox state of the session the drain saves = %+v; want ending, saving", got)
	}
	release()
	waitEnded(t, s2, started)
	ended := []domain.RunID{started}
	for len(ended) < len(runs) {
		pass()
		run := <-entered
		waitEnded(t, s2, run)
		ended = append(ended, run)
	}
	for _, r := range runs {
		if !slices.Contains(ended, r.ID) || e.rt.byName(string(r.ID)) != nil {
			t.Fatalf("after %d passes: ended %v, sandbox of %s %v; want each removed once", len(runs)+2, ended, r.ID, e.rt.byName(string(r.ID)))
		}
		if got := s2.Sandbox(r.ID); got.State != protocol.SandboxNone {
			t.Fatalf("sandbox state of %s after its end = %+v; want none", r.ID, got)
		}
	}
}

// Each case is a server that stops at one step of a person's close, as the
// record, the row and the sandbox are then, and what the drain of the next
// server makes of it.
func TestARestartDuringAnEndSkipsTheCommitItAlreadyPublished(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		step, published string
		written, gone   bool
		commits         bool
	}{
		"while saving":           {step: protocol.SandboxStepSave, commits: true},
		"after the publish":      {step: protocol.SandboxStepRemove, published: "commit-1"},
		"after the status":       {step: protocol.SandboxStepRemove, published: "commit-1", written: true},
		"after the sandbox went": {step: protocol.SandboxStepRemove, published: "commit-1", written: true, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := t.Context()
			run, sandbox := e.launchFake(t, "close across a restart")
			e.sched.mu.Lock()
			sc := e.sched.runs[run.ID].sidecar()
			e.sched.mu.Unlock()
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			sc.Ending = &endIntent{Kind: endKindEnding, Outcome: domain.RunMerged, Reason: "closed", Actor: e.member.ID, Cause: memberCause(e.member.ID),
				Prefix: completedCommitPrefix, Step: tc.step, Published: tc.published}
			if err := e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			if tc.written {
				if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if tc.gone {
				if err := e.rt.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil {
					t.Fatal(err)
				}
			}
			before := e.git.commitCount(run.ID)
			s2 := e.newScheduler(t, e.rt, newFakePTY())
			if err := s2.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			if got := s2.Sandbox(run.ID); got.State != protocol.SandboxEnding {
				t.Fatalf("sandbox state after the restart = %+v; want the end waiting to go on", got)
			}
			if !tc.gone && e.rt.byName(string(run.ID)) != sandbox {
				t.Fatal("recovery removed the sandbox of the end it took up")
			}
			s2.drainOne(ctx)
			waitEnded(t, s2, run.ID)
			if made := e.git.commitCount(run.ID) - before; tc.commits != (made > 0) {
				t.Fatalf("the end made %d commits after the restart; want a commit %v", made, tc.commits)
			}
			if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunMerged || row.Reason != "closed" {
				t.Fatalf("row after the end = %+v, %v; want it merged, as the close recorded", row, err)
			}
			if _, statErr := os.Stat(s2.sidecarPath(run.ID)); e.rt.byName(string(run.ID)) != nil || !os.IsNotExist(statErr) {
				t.Fatalf("after the end: sandbox %v, record %v; want neither", e.rt.byName(string(run.ID)), statErr)
			}
		})
	}
}

func TestResumeDuringTheDrainSavesTheEarlierWorkFirst(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, kept := e.launchFake(t, "resume a kept sandbox")
	var saved, savedLate atomic.Int32
	e.git.commitHook = func(r domain.RunID, _ string) {
		if r == run.ID {
			saved.Add(1)
			if e.rt.byName(string(run.ID)) != kept {
				savedLate.Add(1)
			}
		}
	}
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	reopened, err := s2.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{})
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if reopened.Status != domain.RunNeedsAttention {
		t.Fatalf("resumed row = %+v; want it open at once", reopened)
	}
	waitAwake(t, s2, run.ID)
	if saved.Load() == 0 || savedLate.Load() != 0 {
		t.Fatalf("commits of the earlier work: %d, %d of them once the kept sandbox was gone; want them all made before", saved.Load(), savedLate.Load())
	}
	fresh := e.rt.byName(string(run.ID))
	if fresh == nil || fresh == kept || fresh.currentState() != "running" {
		t.Fatalf("sandbox after the resume = %v; want a new one running in place of the kept one", fresh)
	}
	e.git.mu.Lock()
	did := slices.Clone(e.git.reopened)
	e.git.mu.Unlock()
	if len(did) != 1 || did[0].How != gitengine.ReopenReused {
		t.Fatalf("checkouts the build made = %+v; want the kept one reused", did)
	}
	if sc, err := s2.readSidecar(run.ID); err != nil || sc.Ending != nil || sc.Starting != nil || sc.ContainerID != string(fresh.id) {
		t.Fatalf("record after the resume = %+v, %v; want the new sandbox and nothing of the end", sc, err)
	}
	var steps []string
	waitFor(t, "the build's steps", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunSleepPayload); ok && ev.RunID == run.ID && p.Sandbox != nil && p.Sandbox.State == protocol.SandboxStarting {
					steps = append(steps, p.Sandbox.Step)
				}
			default:
				return len(steps) > 0 && steps[0] == protocol.SandboxStepSaveEarlier && slices.Contains(steps, protocol.SandboxStepStart)
			}
		}
	})
}

// A parent's stop that arrives while a resume saves the earlier work is
// never answered ok while the reopened session is live: the stop goes on
// against the reopened session, which ends.
func TestAParentsStopDuringAResumesSaveEndsTheReopenedSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "stop during the resume's save")
	saving, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.git.commitHook = func(r domain.RunID, _ string) {
		if r == run.ID {
			once.Do(func() { close(saving) })
			<-release
		}
	}
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	<-saving
	stopped := make(chan error, 1)
	go func() { stopped <- s2.StopForParent(ctx, run.ID, "run-parent", nil) }()
	time.Sleep(200 * time.Millisecond)
	close(release)
	err := <-stopped
	var pe *protocol.Error
	if err != nil && (!errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState) {
		t.Fatalf("a parent's stop during the resume's save = %v", err)
	}
	if err == nil {
		if row, gerr := e.db.GetRun(ctx, run.ID); gerr != nil || !row.Status.Terminal() || row.FinishedAt == nil {
			t.Fatalf("a parent's stop during the resume's save answered ok with the session %+v, %v; want it ended with an end time", row, gerr)
		}
	}
	waitFor(t, "the reopened session to end", func() bool {
		row, gerr := e.db.GetRun(ctx, run.ID)
		return gerr == nil && row.Status.Terminal() && row.FinishedAt != nil
	})
}

// A resume that is refused leaves the kept sandbox's end as it was, for the
// drain to take.
func TestARefusedResumeLeavesTheKeptSandboxToTheDrain(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, kept := e.launchFake(t, "resume refused")
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("not allowed")
	stored := s2.cfg.Store
	s2.cfg.Store = &claimHookStore{Store: e.db, claim: func(*domain.Run) error { return refusal }}
	if _, err := s2.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); !errors.Is(err, refusal) {
		t.Fatalf("ResumeSession = %v, want the refusal", err)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunMerged {
		t.Fatalf("row after the refusal = %+v, %v; want it ended", row, err)
	}
	sc, err := s2.readSidecar(run.ID)
	if got := s2.Sandbox(run.ID); err != nil || sc.Ending == nil || sc.Starting != nil || sc.EndedBefore != nil ||
		got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepWaitToSave || e.rt.byName(string(run.ID)) != kept {
		t.Fatalf("after the refusal: record %+v, %v, state %+v; want the kept sandbox waiting to save, as before", sc, err, got)
	}
	s2.cfg.Store = stored
	s2.drainOne(ctx)
	waitEnded(t, s2, run.ID)
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("the drain left the kept sandbox after a refused resume")
	}
}

// The end of a sandbox an earlier server kept says on the session what
// became of it, once.
func TestADrainedSessionSaysItsSandboxWasRemoved(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "kept and drained")
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	s2.drainOne(ctx)
	waitEnded(t, s2, run.ID)
	note := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload)
	if msg := note.Message; !note.AgentNamed || !strings.Contains(msg, "no longer keeps the sandbox") || !strings.Contains(msg, "work is on branch "+run.Branch) {
		t.Fatalf("timeline note of the drained session = %+v; want it to say the sandbox went and where the work is, tagged AgentNamed", note)
	}
}

// A close of an ended session whose kept sandbox waits in the drain stands:
// the end that saves and removes that sandbox does not write the old
// outcome back, whether the close comes before the end runs or while it
// saves.
func TestACloseDuringTheDrainStands(t *testing.T) {
	t.Parallel()
	for name, during := range map[string]bool{"before the end runs": false, "while the end saves": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchFake(t, "kept, then abandoned")
			entered, proceed := make(chan struct{}, 1), make(chan struct{})
			e.git.mu.Lock()
			e.git.commitHook = func(r domain.RunID, _ string) {
				if during && r == run.ID {
					entered <- struct{}{}
					<-proceed
				}
			}
			e.git.mu.Unlock()
			leftByAnOlderServer(t, e, run)
			s2 := e.newScheduler(t, e.rt, newFakePTY())
			release := sync.OnceFunc(func() { close(proceed) })
			t.Cleanup(release)
			if err := s2.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			if during {
				s2.drainOne(ctx)
				<-entered
			}
			if err := s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
			if !during {
				s2.drainOne(ctx)
			}
			release()
			waitEnded(t, s2, run.ID)
			if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunAbandoned {
				t.Fatalf("row after the end = %+v, %v; want it abandoned, as the close said", row, err)
			}
		})
	}
}

// A sandbox whose removal keeps failing goes behind the ends that wait, so
// the drain still saves and removes every other sandbox.
func TestASandboxThatWillNotGoDoesNotHoldTheDrain(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	first, _ := e.launchFake(t, "kept one")
	second, _ := e.launchFake(t, "kept two")
	leftByAnOlderServer(t, e, first, second)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s2.mu.Lock()
	next := s2.nextEndLocked(nil)
	stuck, sandbox := next.runID, next.containerID
	s2.mu.Unlock()
	other := first.ID
	if stuck == first.ID {
		other = second.ID
	}
	e.rt.mu.Lock()
	e.rt.destroyHook = func(id runtime.ID) {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		e.rt.destroyErr = nil
		if id == sandbox {
			e.rt.destroyErr = errors.New("driver overlay2 failed to remove root filesystem: device or resource busy")
		}
	}
	e.rt.mu.Unlock()
	for range 3 {
		s2.drainOne(ctx)
		waitFor(t, "the end the pass started to stop", func() bool {
			s2.mu.Lock()
			defer s2.mu.Unlock()
			for _, entry := range s2.runs {
				if entry.endDone != nil {
					return false
				}
			}
			return true
		})
	}
	s2.mu.Lock()
	left, stillEnding := s2.runs[other], s2.runs[stuck] != nil && s2.runs[stuck].end != nil
	s2.mu.Unlock()
	if left != nil || e.rt.byName(string(other)) != nil {
		t.Fatalf("after three passes the other session's record %v, sandbox %v; want both gone", left != nil, e.rt.byName(string(other)) != nil)
	}
	if !stillEnding || e.rt.byName(string(stuck)) == nil {
		t.Fatalf("the sandbox that will not go: ending %v, sandbox %v; want it still waiting to be removed", stillEnding, e.rt.byName(string(stuck)) != nil)
	}
}

// Below the reclaim line, sandboxes an earlier server kept for ended
// sessions go before an open session's saved memory: disk reclaim leaves the
// saved memory while their ends can run, starts them, and each starts the
// next as it finishes, with no pass of the loop between them.
func TestALowDiskEndsKeptSandboxesBeforeDroppingSavedMemory(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	ctx := t.Context()
	open := e.launchACP(t, "say pong")
	waitItems(t, e.sched, open.ID, "the open session's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, open.ID)
	saved := e.cid(t, open.ID)
	first, _ := e.launchFake(t, "kept one")
	second, _ := e.launchFake(t, "kept two")
	leftByAnOlderServer(t, e, first, second)
	e.cfg.filesystemCapacity = func(string) (disk.Usage, error) { return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1 << 30}, nil }
	s2 := e.newScheduler(t, sr, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if len(s2.savedByAge()) != 1 {
		t.Fatal("the open session's saved memory was not recovered")
	}
	s2.reclaimDisk(ctx, "")
	if !sr.isSaved(saved) {
		t.Fatal("disk reclaim dropped the open session's saved memory while the kept sandboxes' ends could still run")
	}
	waitEnded(t, s2, first.ID)
	waitEnded(t, s2, second.ID)
	if e.rt.byName(string(first.ID)) != nil || e.rt.byName(string(second.ID)) != nil {
		t.Fatal("the kept sandboxes' ends finished and left a sandbox")
	}
	s2.reclaimDisk(ctx, "")
	if sr.isSaved(saved) {
		t.Fatal("disk reclaim kept the open session's saved memory with no end left to run and the disk still short")
	}
}

// A kept sandbox whose removal failed holds disk reclaim back no longer: a
// low disk then takes the open session's saved memory as before.
func TestALowDiskDropsSavedMemoryPastASandboxThatWillNotGo(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	ctx := t.Context()
	open := e.launchACP(t, "say pong")
	waitItems(t, e.sched, open.ID, "the open session's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, open.ID)
	saved := e.cid(t, open.ID)
	kept, _ := e.launchFake(t, "kept one")
	leftByAnOlderServer(t, e, kept)
	e.cfg.filesystemCapacity = func(string) (disk.Usage, error) { return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 1 << 30}, nil }
	s2 := e.newScheduler(t, sr, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New("driver overlay2 failed to remove root filesystem: device or resource busy")
	e.rt.mu.Unlock()
	s2.reclaimDisk(ctx, "")
	waitFor(t, "the kept sandbox's removal to fail", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		entry := s2.runs[kept.ID]
		return entry != nil && entry.end.RemoveError != "" && entry.endDone == nil
	})
	s2.reclaimDisk(ctx, "")
	if sr.isSaved(saved) {
		t.Fatal("a sandbox that will not go kept disk reclaim from the open session's saved memory")
	}
}

// An open session's end that waits, as for host memory, is run again before
// any sandbox an earlier server kept, whatever their sizes.
func TestAnOpenSessionsEndGoesAheadOfTheDrain(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	kept := &supervised{runID: "run-kept", containerID: "big", status: domain.RunMerged, end: &endIntent{}}
	open := &supervised{runID: "run-open", containerID: "small", status: domain.RunNeedsAttention, end: &endIntent{}}
	size := map[runtime.ID]runtime.DiskParts{"big": {Data: 1 << 40}, "small": {Data: 1}}
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	e.sched.runs[kept.runID], e.sched.runs[open.runID] = kept, open
	defer func() {
		delete(e.sched.runs, kept.runID)
		delete(e.sched.runs, open.runID)
	}()
	// Map order varies from one walk to the next.
	for range 20 {
		if got := e.sched.nextEndLocked(size); got != open {
			t.Fatalf("next end = %s, want the open session's", got.runID)
		}
	}
}

// A parent's stop during a resume's save whose removal of the kept sandbox
// fails is told why and when the end is tried again.
func TestAParentsStopDuringAResumesFailedRemovalSaysWhy(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "removal fails during the resume's save")
	saving, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.git.commitHook = func(r domain.RunID, _ string) {
		if r == run.ID {
			once.Do(func() { close(saving) })
			<-release
		}
	}
	leftByAnOlderServer(t, e, run)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	<-saving
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New("test: device or resource busy")
	e.rt.mu.Unlock()
	stopped := make(chan error, 1)
	go func() { stopped <- s2.StopForParent(ctx, run.ID, "run-parent", nil) }()
	time.Sleep(200 * time.Millisecond)
	close(release)
	err := <-stopped
	e.rt.mu.Lock()
	e.rt.destroyErr = nil
	e.rt.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "device or resource busy") || !strings.Contains(err.Error(), "tries again from") {
		t.Fatalf("a parent's stop after the resume's removal failed = %v; want the removal's error and the retry time", err)
	}
}
