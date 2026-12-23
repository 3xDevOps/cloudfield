package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type buildKey struct{}

type sandboxBuild struct {
	run      domain.RunID
	began    time.Time
	timer    *time.Timer
	first    sync.Once
	cpu      *cpuMark
	setupRan bool
	excluded time.Duration
}

func (b *sandboxBuild) firstOutput(mode string, at time.Time) {
	b.first.Do(func() {
		slog.Info("scheduler: sandbox first agent output", "run", b.run, "build", b.began.UnixNano(), "mode", mode, "first_output_ms", at.Sub(b.began).Milliseconds())
	})
}

// A Standard sandbox's supervisor can print the notice in pieces, in the
// same read as the agent, or before Docker attaches. Observe the live
// stream without retaining any of it or changing what the terminal reads.
type buildTerminal struct {
	runtime.Attachment
	build  *sandboxBuild
	notice string
	exit   string
}

func (t *buildTerminal) AgentOutput(p []byte, at time.Time) {
	for _, c := range p {
		if t.build == nil {
			break
		}
		if c == '\r' {
			continue
		}
		if len(t.notice) > 0 && c == t.notice[0] {
			t.notice = t.notice[1:]
			continue
		}
		t.notice = ""
		// A silent agent can exit directly into the supervisor's shell.
		if c == t.exit[0] {
			t.exit = t.exit[1:]
			if t.exit == "" {
				t.build = nil
			}
			continue
		}
		t.build.firstOutput("standard", at)
		t.build = nil
	}
}

type setupStatus interface {
	SetupStatus(context.Context, runtime.ID) (ran, running bool)
}

func (s *Scheduler) returnIgnored(ctx context.Context, run *domain.Run) error {
	ctx = context.WithoutCancel(ctx)
	var errs []error
	for _, checkout := range checkoutKeys(run) {
		moved, err := s.cfg.Git.ReturnIgnored(ctx, checkout)
		s.noteIgnoredMoved(ctx, run, moved)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s *Scheduler) noteIgnoredMoved(ctx context.Context, run *domain.Run, moved []string) {
	if len(moved) > 0 {
		s.publishAgentNote(ctx, run.WorkspaceID, run.ID, "", "The setup script took the place of files git ignores that this session's checkout keeps. They are beside it now: "+boundedError(strings.Join(moved, "; "))+".")
	}
}

func (s *Scheduler) startWithSetup(ctx context.Context, entry *supervised, run *domain.Run, cid runtime.ID) error {
	for _, member := range []domain.MemberID{run.HomeMember(), run.AccountMember()} {
		s.setupStarts.Store(member, cid)
		defer s.setupStarts.Delete(member)
	}
	// No setup script reaches the ignored files a kept checkout holds.
	for _, checkout := range checkoutKeys(run) {
		if err := s.cfg.Git.SetIgnoredAside(ctx, checkout); err != nil {
			return errors.Join(err, s.returnIgnored(ctx, run))
		}
	}
	ctx = runtime.WithSetupEnd(ctx, func(ctx context.Context) error { return s.returnIgnored(ctx, run) })
	ctx = runtime.WithIgnoredMoved(ctx, func(moved []string) { s.noteIgnoredMoved(context.WithoutCancel(ctx), run, moved) })
	err := s.startRunningSetup(ctx, entry, cid)
	if err != nil {
		return errors.Join(err, s.returnIgnored(ctx, run))
	}
	return nil
}

func (s *Scheduler) startRunningSetup(ctx context.Context, entry *supervised, cid runtime.ID) error {
	b, _ := ctx.Value(buildKey{}).(*sandboxBuild)
	if b == nil {
		return s.cfg.Runtime.Start(runtime.WithStepObserver(ctx, func(name string) {
			if name == "guest_setup" {
				s.launchAt(entry, protocol.SandboxStepSetup)
			}
		}), cid)
	}
	before := b.excluded
	finish := b.watchSetup(ctx, s, entry, func() runtime.ID { return cid })
	err := s.cfg.Runtime.Start(ctx, cid)
	finish()
	_, failed := errors.AsType[*runtime.SetupError](err)
	b.setupRan = b.setupRan || err == nil || failed
	if b.setupRan {
		runtime.Within(ctx, "setup_observed", b.excluded-before)
	}
	return err
}

// A build can wait for its own setup or another setup holding a cache
// lock. Only a running script pauses the timer, never a stalled probe.
func (b *sandboxBuild) watchSetup(ctx context.Context, s *Scheduler, entry *supervised, container func() runtime.ID) func() {
	watch, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var paused time.Time
		resume := func() {
			if paused.IsZero() {
				return
			}
			elapsed := time.Since(paused)
			b.excluded += elapsed
			b.timer.Reset(buildTimeout + b.excluded - time.Since(b.began))
			paused = time.Time{}
		}
		defer resume()
		for {
			select {
			case <-watch.Done():
				return
			case <-time.After(time.Second):
			}
			var ran, running bool
			if cid := container(); cid != "" {
				if rt, ok := s.cfg.Runtime.(setupStatus); ok {
					probe, end := context.WithTimeout(watch, time.Second)
					ran, running = rt.SetupStatus(probe, cid)
					end()
				}
			}
			if watch.Err() != nil {
				return
			}
			if entry != nil {
				b.setupRan = b.setupRan || ran || running
			}
			if !running {
				resume()
			} else if paused.IsZero() {
				if !b.timer.Stop() {
					return
				}
				paused = time.Now()
				if entry != nil {
					s.startStep(entry, "guest_setup")
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
