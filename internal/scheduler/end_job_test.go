package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/moby/moby/client"
)

// sweepKept runs the hourly pass over kept checkouts in line.
func (s *Scheduler) sweepKept(t *testing.T, ctx context.Context) {
	t.Helper()
	runs, err := s.keptRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		_ = s.retryKept(ctx, run)
	}
}

// waitEnded waits for run's end job to remove its record.
func (e *testEnv) waitEnded(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the end to remove the session's record", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil
	})
}

// entryOf is the scheduler's entry of run.
func (e *testEnv) entryOf(run domain.RunID) *supervised {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run]
}

// holdCommits makes every commit wait for release; reached says one waits.
func (e *testEnv) holdCommits() (reached <-chan struct{}, release func()) {
	hold, at := make(chan struct{}), make(chan struct{}, 8)
	e.git.mu.Lock()
	e.git.commitHook = func(domain.RunID, string) {
		at <- struct{}{}
		<-hold
	}
	e.git.mu.Unlock()
	return at, func() { close(hold) }
}

// haltingVMs halts a VM as the VM runtime does: halted, it reads paused and
// its git service answers nothing until a boot for capture starts its
// vCPUs again, with its session still frozen.
type haltingVMs struct{ *checkoutVMs }

func (r *haltingVMs) Halt(ctx context.Context, id runtime.ID) error {
	r.setDown(id, true)
	return r.Pause(ctx, id)
}

func (r *haltingVMs) Unhalt(ctx context.Context, id runtime.ID) error {
	r.setDown(id, false)
	return r.Resume(ctx, id)
}

func (r *haltingVMs) Halted(_ context.Context, id runtime.ID) bool {
	c, err := r.get(id)
	return err == nil && containerState(c) == "paused"
}

func (r *haltingVMs) BootForCapture(ctx context.Context, id runtime.ID) error {
	if !r.Halted(ctx, id) {
		return r.checkoutVMs.BootForCapture(ctx, id)
	}
	r.boots.Add(1)
	r.setDown(id, false)
	return nil
}

// A close whose caller stopped waiting, of an awake, a halted and a saved
// VM, still saves the work, writes the status and removes the sandbox.
func TestAnEndFinishesAfterItsCallerLeft(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"awake", "halted", "saved"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
				cfg.captureAnswer = 50 * time.Millisecond
				if state == "halted" {
					cfg.VMUnloadAfter = time.Hour
					cfg.Runtime = &haltingVMs{checkoutVMs: cfg.Runtime.(*checkoutVMs)}
				}
			})
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			if state != "awake" {
				e.sleepRun(t, run.ID)
			}
			reached, release := e.holdCommits()
			if err := e.end(t, run.ID, "close"); err != nil {
				t.Fatalf("close: %v", err)
			}
			<-reached
			if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepSave {
				t.Fatalf("sandbox while the end saves = %+v, want ending at %q", got, protocol.SandboxStepSave)
			}
			if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || !row.Status.Live() {
				t.Fatalf("row while the end saves = %+v, %v; want it still open", row, err)
			}
			release()
			e.waitEnded(t, run.ID)
			row := e.waitTerminal(t, run.ID)
			if row.Status != domain.RunAbandoned || len(e.git.commitsFor(run.ID)) != 1 || e.rt.byName(string(run.ID)) != nil {
				t.Fatalf("status %s, commits %q, VM kept %v; want abandoned, one commit and no VM", row.Status, e.git.commitsFor(run.ID), e.rt.byName(string(run.ID)) != nil)
			}
			if want := map[string]int32{"awake": 0, "halted": 1, "saved": 1}[state]; vr.boots.Load() != want {
				t.Fatalf("%d boots for capture, want %d", vr.boots.Load(), want)
			}
			if row.SandboxReleasedAt == nil || e.sched.Sandbox(run.ID).State != protocol.SandboxNone {
				t.Fatalf("released at %v, sandbox %+v; want released and none", row.SandboxReleasedAt, e.sched.Sandbox(run.ID))
			}
		})
	}
}

// While an end runs, a wake, a pause, a resume and a close as another
// outcome are each answered at once that the session is ending. A second
// kill and a close as the end's outcome succeed at once; a parent's stop
// waits for the end and says it is still under way.
func TestAWakeDuringAnEndIsAnsweredAtOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.captureAnswer = 50 * time.Millisecond })
	run, _ := e.launchFake(t, "ending")
	reached, release := e.holdCommits()
	if err := e.end(t, run.ID, "kill"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	<-reached
	for what, call := range map[string]func(context.Context) error{
		"wake":   func(ctx context.Context) error { return e.sched.WakeRun(ctx, run.ID, e.member.ID) },
		"pause":  func(ctx context.Context) error { return e.sched.Pause(ctx, run.ID, e.member.ID) },
		"resume": func(ctx context.Context) error { return e.sched.Resume(ctx, run.ID, e.member.ID) },
		"open a conversation": func(ctx context.Context) error {
			_, err := e.sched.OpenConversation(ctx, run.ID, e.member.ID, false)
			return err
		},
		"close as merged": func(ctx context.Context) error {
			return e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged)
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := call(ctx)
		cancel()
		if !errors.Is(err, errEnding) {
			t.Errorf("%s during the end = %v, want %v at once", what, err, errEnding)
		}
	}
	for what, call := range map[string]func(context.Context) error{
		"kill": func(ctx context.Context) error { return e.sched.Kill(ctx, run.ID, e.member.ID) },
		"close as abandoned": func(ctx context.Context) error {
			return e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned)
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := call(ctx)
		cancel()
		if err != nil {
			t.Errorf("%s during the end = %v, want success at once", what, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	err := e.sched.StopForParent(ctx, run.ID, "run-parent", nil)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "is still ending") {
		t.Errorf("a parent's stop during the end = %v, want it told the end is still under way", err)
	}
	release()
	e.waitEnded(t, run.ID)
	if row := e.waitTerminal(t, run.ID); row.Status != domain.RunAbandoned || row.Reason != "killed" {
		t.Fatalf("row after the kill's end: %s %q, want abandoned %q", row.Status, row.Reason, "killed")
	}
}

// Mark complete answers before a slow end has written anything, and the
// end writes the acceptance with the completed status.
func TestMarkCompleteKeepsItsAcceptanceThroughASlowEnd(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.captureAnswer = 50 * time.Millisecond })
	run, _ := e.launchFake(t, "slow end")
	reached, release := e.holdCommits()
	got, err := e.sched.Review(t.Context(), run.ID, e.member.ID, protocol.RunReviewComplete, false)
	if err != nil {
		t.Fatalf("Mark complete: %v", err)
	}
	<-reached
	if !got.Status.Live() || got.Review == domain.ReviewAccepted {
		t.Fatalf("Mark complete answered %s %q before the end wrote it", got.Status, got.Review)
	}
	release()
	e.waitEnded(t, run.ID)
	row := e.waitTerminal(t, run.ID)
	if row.Status != domain.RunCompleted || row.Review != domain.ReviewAccepted {
		t.Fatalf("after the end: %s, review %q; want completed and accepted", row.Status, row.Review)
	}
	if commits := e.git.commitsFor(run.ID); len(commits) != 1 || !strings.HasPrefix(commits[0], completedCommitPrefix) {
		t.Fatalf("commits %q, want one completed commit", commits)
	}
}

// A capture that fails after the work is saved is a note on the timeline:
// the sandbox goes all the same.
func TestAFailedEvidenceCaptureNoLongerHoldsASandbox(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	capture.failures = 10
	e.sched.UseEvidence(capture)
	sub := e.subscribe(t)
	run, _ := e.launchFake(t, "capture fails")
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	e.waitEnded(t, run.ID)
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("a failed capture kept the sandbox")
	}
	for {
		ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote)
		if strings.HasPrefix(ev.Payload.(events.TimelinePayload).Message, endEvidenceNote) {
			break
		}
	}
}

// A delete of a session whose sandbox will not go is answered at once with
// the runtime's error; a delete once it can go removes the session.
func TestADeleteWhoseSandboxWillNotGoAnswersAtOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "removal fails")
	busy := "driver overlay2 failed to remove root filesystem: device or resource busy"
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New(busy)
	e.rt.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := e.sched.DeleteRun(ctx, run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), busy) {
		t.Fatalf("DeleteRun while the sandbox will not go = %v; want the refusal with the runtime's error", err)
	}
	if _, err := e.db.GetRun(ctx, run.ID); err != nil {
		t.Fatalf("the session's row after the refused delete: %v", err)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = nil
	e.rt.mu.Unlock()
	if err := e.sched.DeleteRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("DeleteRun once the sandbox can go: %v", err)
	}
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("the delete left the sandbox")
	}
}

// An end that waits after its sandbox's removal failed says why and from
// when it tries again, on a read of the session and in the event that
// updates the page once the end's job has stopped.
func TestAnEndThatWaitsSaysWhyAndWhenItTriesAgain(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	run, _ := e.launchFake(t, "removal fails")
	busy := "driver overlay2 failed to remove root filesystem: device or resource busy"
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New(busy)
	e.rt.mu.Unlock()
	_ = e.end(t, run.ID, "close")
	waitFor(t, "the end to wait after the failed removal", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		return entry != nil && entry.end != nil && entry.end.RemoveError != "" && entry.endDone == nil
	})
	got := e.sched.Sandbox(run.ID)
	if _, err := time.Parse(time.RFC3339, got.RetryAt); got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepRemove || !strings.Contains(got.Error, busy) || err != nil {
		t.Fatalf("sandbox while the end waits = %+v (retry_at %v); want ending at %q with the runtime's error and the time of the next try", got, err, protocol.SandboxStepRemove)
	}
	waitFor(t, "the page told why the end waits", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunSleepPayload); ok && ev.RunID == run.ID && p.Sandbox != nil && *p.Sandbox == got {
					return true
				}
			default:
				return false
			}
		}
	})
}

// A parent's stop of a session whose end waits after a failed step is
// answered with that step's error, never as a stop that ended it.
func TestAParentsStopOfAnEndThatWaitsSaysWhy(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "removal fails")
	busy := "driver overlay2 failed to remove root filesystem: device or resource busy"
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New(busy)
	e.rt.mu.Unlock()
	_ = e.end(t, run.ID, "close")
	waitFor(t, "the end to wait after the failed removal", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		return entry != nil && entry.end != nil && entry.end.RemoveError != "" && entry.endDone == nil
	})
	if err := e.sched.StopForParent(t.Context(), run.ID, "run-parent", nil); err == nil || !strings.Contains(err.Error(), busy) || !strings.Contains(err.Error(), "tries again from") {
		t.Fatalf("a parent's stop while the end waits = %v; want the runtime's error and when it tries again", err)
	}
}

// A parent's stop of a session still starting is recorded and answered as
// not ended yet, since the session has no end time.
func TestAParentsStopOfAStartingSessionSaysItIsNotEndedYet(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var stopErr error
	e.git.watchHook = func(run domain.RunID) {
		stopErr = e.sched.StopForParent(t.Context(), run, "run-parent", nil)
	}
	_, _ = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{})
	var pe *protocol.Error
	if !errors.As(stopErr, &pe) || pe.Code != protocol.CodeInvalidState || !strings.Contains(pe.Message, "list it again for its end time") {
		t.Fatalf("a parent's stop while the session starts = %v; want it told the session has not ended yet", stopErr)
	}
}

// A parent's stop that finds the launch still being admitted only after it
// read the session's row is told the session has not ended yet.
func TestAParentsStopOfAnAdmittedLaunchSaysItIsNotEndedYet(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var stopErr error
	admitted := func() {
		active, err := e.db.ListActiveRuns(t.Context())
		if err != nil || len(active) != 1 {
			t.Errorf("active sessions = %v, %v; want the launching run", active, err)
			return
		}
		stopErr = e.sched.killUnsupervised(t.Context(), active[0].ID, "", "run-parent", nil)
	}
	_, _ = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: admitted})
	var pe *protocol.Error
	if !errors.As(stopErr, &pe) || pe.Code != protocol.CodeInvalidState || !strings.Contains(pe.Message, "list it again for its end time") {
		t.Fatalf("a parent's stop of an admitted launch = %v; want it told the session has not ended yet", stopErr)
	}
}

// The subsessions of an ended parent are stopped without waiting for an
// end already under way, which no one waits on.
func TestSettlingASubsessionDoesNotWaitForItsEnd(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.captureAnswer = time.Minute })
	run, _ := e.launchFake(t, "ending")
	reached, release := e.holdCommits()
	defer release()
	if err := e.end(t, run.ID, "kill"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	<-reached
	settled := make(chan error, 1)
	go func() { settled <- e.sched.SettleForParent(t.Context(), run.ID, "run-parent", nil) }()
	select {
	case err := <-settled:
		if err != nil {
			t.Fatalf("settle during the end = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("settle waited for an end already under way")
	}
}

// An end whose sandbox removal found Docker unreachable says so in plain
// words, without the daemon's socket path.
func TestAnEndDockerDidNotAnswerSaysSoWithoutTheSocketPath(t *testing.T) {
	t.Parallel()
	socket := "unix://" + filepath.Join(t.TempDir(), "docker.sock")
	cli, err := client.New(client.WithHost(socket))
	if err != nil {
		t.Fatal(err)
	}
	_, unreachable := cli.ContainerRemove(t.Context(), "made-up", client.ContainerRemoveOptions{})
	if !strings.Contains(fmt.Sprint(unreachable), "docker.sock") {
		t.Fatalf("Docker's error = %v, want one naming its socket", unreachable)
	}
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "removal finds no Docker")
	e.rt.mu.Lock()
	e.rt.destroyErr = fmt.Errorf("runtime: destroy container: %w", unreachable)
	e.rt.mu.Unlock()
	_ = e.end(t, run.ID, "close")
	waitFor(t, "the end to wait after the failed removal", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		return entry != nil && entry.end != nil && entry.end.RemoveError != "" && entry.endDone == nil
	})
	if got := e.sched.Sandbox(run.ID); got.Error != endDockerUnreachable || !strings.HasSuffix(got.Error, "sudo systemctl status docker.") {
		t.Fatalf("sandbox error while the end waits = %q, want %q", got.Error, endDockerUnreachable)
	}
}

// A person's end waiting for the one capture boot goes ahead of a
// background boot that waited first.
func TestAPersonsEndGoesAheadOfABackgroundCapture(t *testing.T) {
	t.Parallel()
	g := newBootGate()
	ctx := t.Context()
	if err := g.take(ctx, false); err != nil {
		t.Fatal(err)
	}
	order := make(chan string, 2)
	took := func(who string, urgent bool) {
		if err := g.take(ctx, urgent); err != nil {
			t.Error(err)
			return
		}
		order <- who
		g.give()
	}
	go took("background", false)
	time.Sleep(20 * time.Millisecond)
	go took("person", true)
	waitFor(t, "the person's end to wait", func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.urgent == 1
	})
	g.give()
	if first, second := <-order, <-order; first != "person" || second != "background" {
		t.Fatalf("the gate went to %s, then %s; want the person's end first", first, second)
	}
}

// outdatedGuestGit is vmCheckoutGit whose VM's guest predates the check
// for work a commit cannot carry until the VM boots again.
type outdatedGuestGit struct {
	*vmCheckoutGit
	checks   atomic.Int32
	rebooted atomic.Bool
}

func (g *outdatedGuestGit) CheckUncarried(_ context.Context, run domain.RunID) error {
	g.checks.Add(1)
	if g.rt.serves(run) && !g.rebooted.Load() {
		return fmt.Errorf("fake git: %w", guest.ErrGuestCheckOutdated)
	}
	return nil
}

// An awake VM whose guest is too old for the check is shut down after its
// work is saved and booted once more from its disks, where the check runs.
func TestAnOldGuestIsBootedAgainForTheCheck(t *testing.T) {
	t.Parallel()
	var og *outdatedGuestGit
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		og = &outdatedGuestGit{vmCheckoutGit: cfg.Git.(*vmCheckoutGit)}
		cfg.Git = og
	})
	vr.mu.Lock()
	vr.bootHook = func(context.Context) error {
		og.rebooted.Store(true)
		return nil
	}
	vr.mu.Unlock()
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	e.waitEnded(t, run.ID)
	if vr.boots.Load() != 1 || !og.rebooted.Load() || len(e.git.commitsFor(run.ID)) != 1 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("%d boots, rebooted %v, commits %q, VM kept %v; want the work committed, one boot for the check and the VM gone",
			vr.boots.Load(), og.rebooted.Load(), e.git.commitsFor(run.ID), e.rt.byName(string(run.ID)) != nil)
	}
}

// stuckCheckGit is fakeGit whose check for work a commit cannot carry runs,
// for each session marked stuck, until its context ends, as git over a FIFO
// named .gitignore does. entered hears each stuck check that starts.
type stuckCheckGit struct {
	*fakeGit
	entered chan domain.RunID
	mu      sync.Mutex
	stuck   map[domain.RunID]bool
	checked []domain.RunID
}

func newStuckCheckGit(g *fakeGit) *stuckCheckGit {
	return &stuckCheckGit{fakeGit: g, entered: make(chan domain.RunID, 8), stuck: map[domain.RunID]bool{}}
}

func (g *stuckCheckGit) CheckUncarried(ctx context.Context, run domain.RunID) error {
	g.mu.Lock()
	g.checked = append(g.checked, run)
	stuck := g.stuck[run]
	g.mu.Unlock()
	if !stuck {
		return nil
	}
	select {
	case g.entered <- run:
	default:
	}
	<-ctx.Done()
	return fmt.Errorf("fake git: git status over a FIFO named .gitignore: %w", ctx.Err())
}

func (g *stuckCheckGit) setStuck(run domain.RunID, stuck bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stuck[run] = stuck
}

// takeChecked returns the sessions checked since it last did, in order.
func (g *stuckCheckGit) takeChecked() []domain.RunID {
	g.mu.Lock()
	defer g.mu.Unlock()
	checked := g.checked
	g.checked = nil
	return checked
}

// A check that does not finish holds up nothing past its budget: the end
// goes on, writes the status, removes the sandbox and keeps the checkout;
// the drain then runs the next end; and the hourly pass checks such a
// checkout after the others.
func TestAnEndWhoseCheckDoesNotFinishGoesOn(t *testing.T) {
	t.Parallel()
	var g *stuckCheckGit
	e := newTestEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.uncarriedCheck = 200 * time.Millisecond
		g = newStuckCheckGit(cfg.Git.(*fakeGit))
		cfg.Git = g
	})
	ctx := t.Context()
	closed, _ := e.launchFake(t, "a FIFO named .gitignore")
	g.setStuck(closed.ID, true)
	row := closeEnded(t, e, closed)
	if _, err := os.Stat(row.Worktree); err != nil || e.rt.byName(string(closed.ID)) != nil {
		t.Fatalf("after the end: checkout %v, sandbox kept %v; want the checkout kept and the sandbox gone", err, e.rt.byName(string(closed.ID)) != nil)
	}

	stuck, _ := e.launchFake(t, "kept, a FIFO named .gitignore")
	other, _ := e.launchFake(t, "kept")
	g.setStuck(stuck.ID, true)
	e.failRemoval(errors.New("gitengine: remove checkout: device busy"))
	leftByAnOlderServer(t, e, stuck, other)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s2.drainOne(ctx)
		waitFor(t, "the end the drain started to stop", func() bool {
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
	for _, run := range []domain.RunID{stuck.ID, other.ID} {
		waitEnded(t, s2, run)
		if e.rt.byName(string(run)) != nil {
			t.Fatalf("the sandbox of %s is still there after two passes of the drain", run)
		}
	}

	pass := func() []domain.RunID {
		t.Helper()
		g.takeChecked()
		s2.goRetryKept(ctx)
		waitFor(t, "the hourly pass to finish", func() bool {
			s2.publishRefusedMu.Lock()
			defer s2.publishRefusedMu.Unlock()
			return !s2.publishRetrying
		})
		return g.takeChecked()
	}
	pass()
	if checked := pass(); len(checked) != 3 || checked[0] != other.ID {
		t.Fatalf("the pass checked %v; want %s first, then the two whose checks did not finish", checked, other.ID)
	}
}

// A server's stop waits for an end's check no longer than the check's
// budget, and the end then finishes: its sandbox is not left behind.
func TestAStopWaitsNoLongerThanAnEndsCheck(t *testing.T) {
	t.Parallel()
	var g *stuckCheckGit
	e := newTestEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.uncarriedCheck = 200 * time.Millisecond
		g = newStuckCheckGit(cfg.Git.(*fakeGit))
		cfg.Git = g
	})
	run, _ := e.launchFake(t, "a FIFO named .gitignore")
	g.setStuck(run.ID, true)
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-g.entered:
	case <-time.After(waitTimeout):
		t.Fatal("the end never reached its check")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- e.sched.Close() }()
	select {
	case <-stopped:
	case <-time.After(waitTimeout):
		t.Fatal("the server's stop waited past the check's budget")
	}
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status != domain.RunAbandoned || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("after the stop = %+v, %v, sandbox kept %v; want the end finished and its sandbox gone", row, err, e.rt.byName(string(run.ID)) != nil)
	}
}

// timelineNote returns the first note published for run that contains want.
func timelineNote(t *testing.T, sub events.Subscription, run domain.RunID, want string) string {
	t.Helper()
	return timelineNoteOf(t, sub, run, want).Message
}

// agentNote is timelineNote of a note that names what run's agent chose,
// which must be tagged AgentNamed.
func agentNote(t *testing.T, sub events.Subscription, run domain.RunID, want string) string {
	t.Helper()
	p := timelineNoteOf(t, sub, run, want)
	if !p.AgentNamed {
		t.Errorf("the note %q names what the agent chose and is not tagged AgentNamed", p.Message)
	}
	return p.Message
}

func timelineNoteOf(t *testing.T, sub events.Subscription, run domain.RunID, want string) events.TimelinePayload {
	t.Helper()
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && p.Kind == events.TimelineNote && strings.Contains(p.Message, want) {
				return p
			}
		case <-time.After(waitTimeout):
			t.Fatalf("no timeline note for %s containing %q", run, want)
		}
	}
}
