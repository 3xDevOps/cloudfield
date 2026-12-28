package scheduler

import (
	"context"
	"errors"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func calledFrom(function string) bool {
	pcs := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pcs[:goruntime.Callers(2, pcs)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, "."+function) {
			return true
		}
		if !more {
			return false
		}
	}
}

type lateUnhaltError struct{ *haltRuntime }

func (r lateUnhaltError) Unhalt(ctx context.Context, id runtime.ID) error {
	if err := r.haltRuntime.Unhalt(ctx, id); err != nil {
		return err
	}
	return errors.New("clock sync failed after resume")
}

func TestAwakeCountRetriesAPartialWake(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"watch", "clock sync"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			var git *watchFailGit
			e, hr := newWaitEnv(t, time.Hour, false, func(cfg *Config) {
				git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
				cfg.Git = git
				if failure == "clock sync" {
					cfg.Runtime = lateUnhaltError{cfg.Runtime.(*haltRuntime)}
				}
			})
			cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
			run := e.runOf(t, cid)
			e.sleepRun(t, run)
			e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
			hr.setAvailable(100 << 20)
			git.fail.Store(failure == "watch")
			if err := e.sched.WakeRun(ctx, run, e.member.ID); !IsCapacityRefusal(err) {
				t.Fatalf("wake without memory: %v", err)
			}
			if hr.Halted(ctx, cid) {
				t.Fatal("VM stayed halted")
			}
			e.checkRunningSleeper(t, run)
			git.fail.Store(false)
			hr.setAvailable(24 << 30)
			g := &e.sched.awake
			g.mu.Lock()
			w := g.waiting[run]
			w.tried = time.Now().Add(-2 * returnRetryGap)
			g.waiting[run] = w
			g.mu.Unlock()
			if !w.wake {
				t.Fatal("wake did not wait")
			}
			e.sched.noteAwake("observed")
			waitAwake(t, e.sched, run)
			if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
				t.Fatalf("after queued wake: %v", got)
			}
		})
	}
}

func TestAwakeCountAfterFailedWatch(t *testing.T) {
	t.Parallel()
	t.Run("saved", func(t *testing.T) { checkWatchWake(t, nil, false) })
	t.Run("save failed", func(t *testing.T) { checkWatchWake(t, errors.New("save unavailable"), false) })
	t.Run("exit before retry", func(t *testing.T) { checkWatchWake(t, errors.New("save unavailable"), true) })
}

func checkWatchWake(t *testing.T, saveErr error, exit bool) {
	t.Helper()
	ctx := t.Context()
	var git *watchFailGit
	e, hr := newWaitEnv(t, time.Hour, false, func(cfg *Config) {
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
	})
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	other, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	git.fail.Store(true)
	hr.saveMu.Lock()
	hr.saveErr = saveErr
	hr.saveMu.Unlock()
	err = e.sched.WakeRun(ctx, run, e.member.ID)
	if exit {
		defer other.release()
		if !errors.Is(err, saveErr) {
			t.Fatalf("save: %v", err)
		}
		e.container(t, run).endProcess(137)
		git.fail.Store(false)
		hr.saveMu.Lock()
		hr.saveErr = nil
		hr.saveMu.Unlock()
		if err = e.sched.WakeRun(ctx, run, e.member.ID); !errors.Is(err, ErrAwakeLimit) {
			t.Fatalf("cold retry with the only place held: %v", err)
		}
		return
	}
	other.release()
	if err == nil || errors.Is(err, ErrAwakeLimit) || !strings.Contains(err.Error(), "diff watch") {
		t.Fatalf("wake from memory with another place held: %v, want the watch failure", err)
	}
	if saveErr != nil && !errors.Is(err, saveErr) {
		t.Fatalf("wake: %v, want the save failure", err)
	}
	if !hr.Halted(ctx, cid) && !hr.isSaved(cid) {
		e.checkRunningSleeper(t, run)
	} else if got := e.awakeRuns(); len(got) != 0 {
		t.Errorf("stopped VM still counted: %v", got)
	}
	hr.saveMu.Lock()
	hr.saveErr = nil
	hr.saveMu.Unlock()
	git.fail.Store(false)
	if err = e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
		t.Fatalf("after retry: %v", got)
	}
	e.sleepRun(t, run)
	if got := e.awakeRuns(); len(got) != 0 {
		t.Fatalf("after sleep: %v", got)
	}
}

// Let Inspect see the exit before Wait reports it. The supervisor would
// otherwise race settleUnstopped for the lifecycle lock it only tries.
func (e *testEnv) holdExitSupervisor(t *testing.T) {
	done := t.Context().Done()
	e.rt.waitHook = func() {
		if calledFrom("superviseWait") {
			<-done
		}
	}
}

func TestAwakeCountSettlesWhenTheVMStops(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"exit", "halt"} {
		t.Run(stop, func(t *testing.T) {
			ctx := t.Context()
			p := &proofs{err: errors.New("one tree has no copy")}
			e, vr := takebackEnv(t, p, true)
			if stop == "exit" {
				e.holdExitSupervisor(t)
			}
			run := e.finishedAsleep(t, 2*time.Hour)
			cid := e.cid(t, run)
			vr.setHaltErr(errors.New("no reply"))
			e.takeBack(t, p, run, "F5: one tree has no copy")
			vr.setHaltErr(nil)
			e.sched.settleUnstopped(ctx)
			if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
				t.Fatalf("before %s: %v", stop, got)
			}
			sub := e.subscribe(t)
			if stop == "exit" {
				e.container(t, run).endProcess(137)
			} else if err := vr.Halt(ctx, cid); err != nil {
				t.Fatal(err)
			}
			e.sched.settleUnstopped(ctx)
			if got := e.awakeRuns(); len(got) != 0 {
				t.Fatalf("after %s: %v", stop, got)
			}
			if stop == "exit" {
				timeout := time.After(3 * time.Second)
				for {
					select {
					case event, ok := <-sub.Events():
						if !ok {
							t.Fatal("event stream closed")
						}
						if sleep, ok := event.Payload.(events.RunSleepPayload); ok && event.RunID == run && !sleep.AsleepInMemory && sleep.AsleepSince != nil {
							return
						}
					case <-timeout:
						t.Fatal("no sleep event after exit")
					}
				}
			}
		})
	}
}

type lateSaveError struct {
	*haltRuntime
	err error
}

func (r lateSaveError) Save(ctx context.Context, id runtime.ID) error {
	if err := r.haltRuntime.Save(ctx, id); err != nil {
		return err
	}
	return r.err
}

func TestAwakeCountRequiresAPlaceBeforeRestoringALateSave(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var git *watchFailGit
	late := errors.New("monitor stop failed after save")
	e, hr := newWaitEnv(t, time.Hour, false, func(cfg *Config) {
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
		cfg.Runtime = lateSaveError{cfg.Runtime.(*haltRuntime), late}
	})
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	other, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	git.fail.Store(true)
	if err = e.sched.WakeRun(ctx, run, e.member.ID); !errors.Is(err, late) || !hr.isSaved(cid) {
		t.Fatalf("late save: %v, saved %t", err, hr.isSaved(cid))
	}
	git.fail.Store(false)
	restores := hr.restores
	err = e.sched.WakeRun(ctx, run, e.member.ID)
	if !errors.Is(err, ErrAwakeLimit) || hr.restores != restores || !hr.isSaved(cid) {
		t.Fatalf("retry while full: %v, restores %d to %d, saved %t", err, restores, hr.restores, hr.isSaved(cid))
	}
	other.release()
	waitAwake(t, e.sched, run)
}
