package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type resumeSetupRuntime struct {
	*sudoRuntime
	during     func(context.Context) error
	hangBefore bool
}

func (r *resumeSetupRuntime) SetupStatus(_ context.Context, id runtime.ID) (bool, bool) {
	running := r.SettingUp(id)
	return running, running
}

func (r *resumeSetupRuntime) Start(ctx context.Context, id runtime.ID) error {
	c, err := r.get(id)
	if err != nil {
		return err
	}
	if r.hangBefore {
		<-ctx.Done()
		return context.Cause(ctx)
	}
	if c.spec.SetupScript != "" {
		runtime.Step(ctx, "guest_setup")
		r.setup.Store(true)
		err = r.during(ctx)
		r.setup.Store(false)
		if err != nil {
			return err
		}
		runtime.Step(ctx, "helper_boot")
	}
	return r.fakeRuntime.Start(ctx, id)
}

func releasedWithSetup(t *testing.T) (*testEnv, *domain.Run, *resumeSetupRuntime) {
	t.Helper()
	var rt *resumeSetupRuntime
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		rt = &resumeSetupRuntime{sudoRuntime: &sudoRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}}
		cfg.Runtime = rt
	})
	ctx := t.Context()
	run := e.idleSession(t)
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	if err := e.db.SetWorkspaceEnvironment(ctx, e.ws.ID, domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: "true"}}); err != nil {
		t.Fatal(err)
	}
	return e, run, rt
}

func TestReleasedResumeAllowsLaunchLengthSetup(t *testing.T) {
	t.Parallel()
	e, run, rt := releasedWithSetup(t)
	ctx := t.Context()
	ran := false
	rt.during = func(ctx context.Context) error {
		ran = true
		if state := e.sched.Sandbox(run.ID); state.Step != protocol.SandboxStepSetup {
			t.Errorf("sandbox during setup = %+v", state)
		}
		if _, limited := ctx.Deadline(); limited {
			return errors.New("setup inherited the sandbox build deadline")
		}
		return nil
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("resume skipped setup")
	}
}

func TestReleasedResumeStopsDuringSetup(t *testing.T) {
	for _, how := range []string{"kill", "close", "shutdown"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, run, rt := releasedWithSetup(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started := make(chan struct{})
			rt.during = func(build context.Context) error {
				close(started)
				select {
				case <-build.Done():
					return context.Cause(build)
				case <-ctx.Done():
					return errors.New("setup was not cancelled")
				}
			}
			done := make(chan error, 1)
			go func() { done <- e.sched.Resume(ctx, run.ID, e.member.ID) }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("resume did not reach setup: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			want := errStartStopped
			var err error
			switch how {
			case "kill":
				err = e.sched.Kill(ctx, run.ID, e.member.ID)
			case "close":
				err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned)
			case "shutdown":
				e.sched.superCancel()
				want = context.Canceled
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, want) {
				t.Fatalf("resume returned %v, want %v", err, want)
			}
		})
	}
}

func TestResumeSetupBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &resumeSetupRuntime{sudoRuntime: &sudoRuntime{fakeRuntime: newFakeRuntime()}}
		s := &Scheduler{cfg: Config{Runtime: rt, Git: newFakeGit(t.TempDir())}}
		ctx, stop := context.WithCancelCause(t.Context())
		defer stop(nil)
		id, err := rt.Create(ctx, runtime.Spec{Image: "fake", Command: []string{"true"}, SetupScript: "true"})
		if err != nil {
			t.Fatal(err)
		}
		rt.hangBefore = true
		hung, expire := context.WithCancelCause(t.Context())
		defer expire(nil)
		boot := &sandboxBuild{began: time.Now(), timer: time.AfterFunc(buildTimeout, func() { expire(context.DeadlineExceeded) })}
		if err := s.startWithSetup(context.WithValue(hung, buildKey{}, boot), &supervised{}, &domain.Run{}, id); !errors.Is(err, context.DeadlineExceeded) || boot.setupRan {
			t.Fatalf("stalled boot: %v, setup ran %t", err, boot.setupRan)
		}
		rt.hangBefore = false
		b := &sandboxBuild{began: time.Now(), timer: time.AfterFunc(buildTimeout, func() { stop(context.DeadlineExceeded) })}
		time.Sleep(time.Minute)
		rt.during = func(ctx context.Context) error {
			time.Sleep(2 * buildTimeout)
			return context.Cause(ctx)
		}
		if err := s.startWithSetup(context.WithValue(ctx, buildKey{}, b), &supervised{}, &domain.Run{}, id); err != nil {
			t.Fatalf("long setup failed: %v", err)
		}
		time.Sleep(buildTimeout - 2*time.Minute)
		if ctx.Err() != nil {
			t.Fatal("setup used the remaining build time")
		}
		time.Sleep(90 * time.Second)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal("the build deadline did not resume")
		}
	})
}

func TestReleasedResumeLogsFailedSetup(t *testing.T) {
	logs := captureLog(t)
	e, run, rt := releasedWithSetup(t)
	rt.during = func(context.Context) error {
		return &runtime.SetupError{ExitCode: 1, Output: "private-output"}
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("setup failure was lost")
	}
	lines := logs.of("scheduler: sandbox build steps", run.ID)
	if len(lines) != 1 || strings.Contains(lines[0], "private-output") {
		t.Fatalf("build timing lines: %v", lines)
	}
	for _, field := range []string{"result=failed", "setup_ran=true", "setup_exit_code=1", "setup_observed_ms=", "checkout_ms=", "failed_step_ms=", "total_ms="} {
		if !strings.Contains(lines[0], field) {
			t.Errorf("missing %s in %s", field, lines[0])
		}
	}
}

func TestReleasedResumeEnhancedOutput(t *testing.T) {
	logs := captureLog(t)
	e, _ := newACPEnv(t, func(cfg *Config) { cfg.RunReleaseAfter = time.Hour })
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	ctx := t.Context()
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	const msg = "scheduler: sandbox first agent output"
	if lines := logs.of(msg, run.ID); len(lines) > 0 {
		t.Fatalf("opening counted as output: %v", lines)
	}
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first agent output", func() bool { return len(logs.of(msg, run.ID)) > 0 })
	if lines := logs.of(msg, run.ID); len(lines) != 1 || !strings.Contains(lines[0], "mode=enhanced") || strings.Contains(lines[0], "carry on") {
		t.Fatalf("output timing: %v", lines)
	}
}

func TestReleasedResumeStandardOutput(t *testing.T) {
	logs := captureLog(t)
	e := releaseEnv(t)
	run := e.idleSession(t)
	ctx := t.Context()
	if err := e.db.SetRunAgentSession(ctx, run.ID, "sess-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	c := e.container(t, run.ID)
	_, after, ok := strings.Cut(c.spec.Command[2], "notice='")
	if !ok {
		t.Fatal("missing new sandbox notice")
	}
	notice, _, _ := strings.Cut(after, "'\n")
	line := "[cloudfield] " + notice + "\r\n"
	c.output(line[:7])
	c.output(line[7:])
	waitFor(t, "notice in the terminal", func() bool { return e.pty.session(run.ID).output() == line })
	const msg = "scheduler: sandbox first agent output"
	if lines := logs.of(msg, run.ID); len(lines) > 0 {
		t.Fatalf("notice counted as output: %v", lines)
	}
	c.output("private output")
	c.output("more")
	waitFor(t, "agent output in the terminal", func() bool { return e.pty.session(run.ID).output() == line+"private outputmore" })
	if lines := logs.of(msg, run.ID); len(lines) != 1 || !strings.Contains(lines[0], "mode=standard") || !strings.Contains(lines[0], "first_output_ms=") || strings.Contains(lines[0], "private") {
		t.Fatalf("output timing: %v", lines)
	}
}

func TestReleasedResumeLogsTimeoutBeforeSetup(t *testing.T) {
	logs := captureLog(t)
	e, run, _ := releasedWithSetup(t)
	e.git.mu.Lock()
	e.git.reopenHook = func(context.Context) error { return context.DeadlineExceeded }
	e.git.mu.Unlock()
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resume: %v", err)
	}
	lines := logs.of("scheduler: sandbox build steps", run.ID)
	if len(lines) != 1 || !strings.Contains(lines[0], "result=timeout setup_ran=false") || !strings.Contains(lines[0], "failed_step_ms=") {
		t.Fatalf("timeout timing: %v", lines)
	}
}

func TestResumeWaitingForSetup(t *testing.T) {
	homes, err := memberhome.New(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		rt := &resumeSetupRuntime{sudoRuntime: &sudoRuntime{fakeRuntime: newFakeRuntime()}}
		s := &Scheduler{cfg: Config{Runtime: rt, Homes: homes, Git: newFakeGit(t.TempDir())}}
		first := &domain.Run{MemberID: "m1"}
		unlock := homes.LockCaches(first.MemberID)
		id, err := rt.Create(t.Context(), runtime.Spec{Image: "fake", Command: []string{"true"}, SetupScript: "true"})
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		rt.during = func(ctx context.Context) error {
			close(started)
			time.Sleep(2 * buildTimeout)
			return context.Cause(ctx)
		}
		go func() {
			defer unlock()
			if startErr := s.startWithSetup(t.Context(), &supervised{}, first, id); startErr != nil {
				t.Error(startErr)
			}
		}()
		<-started
		ctx, stop := context.WithCancelCause(t.Context())
		defer stop(nil)
		b := &sandboxBuild{began: time.Now(), timer: time.AfterFunc(buildTimeout, func() { stop(context.DeadlineExceeded) })}
		defer b.timer.Stop()
		ctx = context.WithValue(ctx, buildKey{}, b)
		time.Sleep(time.Minute)
		release, err := s.lockRunCaches(ctx, first.MemberID, first.MemberID)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if b.setupRan || ctx.Err() != nil {
			t.Fatalf("waiting build reported setup or expired: %v", ctx.Err())
		}
		time.Sleep(buildTimeout - 30*time.Second)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal("lost original budget after waiting")
		}
	})
}

func TestAFailedSetupPutsTheKeptIgnoredFilesBack(t *testing.T) {
	t.Parallel()
	e, run, rt := releasedWithSetup(t)
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	e.git.mu.Lock()
	e.git.ignoredMoved = []string{`"a" is at "a.cloudfield-kept"`}
	e.git.mu.Unlock()
	moves := func() []string {
		e.git.mu.Lock()
		defer e.git.mu.Unlock()
		return slices.Clone(e.git.ignoredMoves)
	}
	rt.during = func(context.Context) error {
		if got := moves(); !slices.Equal(got, []string{"aside"}) {
			t.Errorf("before the setup script: %v", got)
		}
		return errors.New("setup failed")
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("the resume went on past a failed setup script")
	}
	if got := moves(); !slices.Equal(got, []string{"aside", "back"}) {
		t.Fatalf("after the setup script: %v", got)
	}
	waitFor(t, "the note that says where a kept file is now", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && strings.Contains(p.Message, `"a" is at "a.cloudfield-kept"`) {
					return true
				}
			default:
				return false
			}
		}
	})
}
