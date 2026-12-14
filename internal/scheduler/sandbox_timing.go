package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type buildKey struct{}

type sandboxBuild struct {
	run      domain.RunID
	began    time.Time
	timer    *time.Timer
	first    sync.Once
	setupRan bool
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
	out    io.Reader
	build  *sandboxBuild
	notice string
	exit   string
}

func (t *buildTerminal) Stdout() io.Reader { return t }

func (t *buildTerminal) Read(p []byte) (int, error) {
	n, err := t.out.Read(p)
	for _, c := range p[:n] {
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
		t.build.firstOutput("standard", time.Now())
		t.build = nil
	}
	return n, err
}

type setupStatus interface {
	SetupStatus(context.Context, runtime.ID) (ran, running bool)
}

// Start also boots the VM or container. Only the time the runtime
// reports in setup is free. A completed start of a new sandbox or a
// setup exit status also identifies scripts shorter than a poll.
func (b *sandboxBuild) startWithSetup(ctx context.Context, s *Scheduler, entry *supervised, cid runtime.ID) error {
	if !b.timer.Stop() {
		return context.DeadlineExceeded
	}
	watch, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := time.Now()
		left := buildTimeout - last.Sub(b.began)
		defer func() { b.timer.Reset(left) }()
		paused := false
		for {
			wait := time.Second
			if !paused {
				wait = min(wait, left)
			}
			select {
			case <-watch.Done():
				if !paused {
					left -= time.Since(last)
				}
				return
			case <-time.After(wait):
			}
			var ran, running bool
			switch rt := s.cfg.Runtime.(type) {
			case setupStatus:
				probe, end := context.WithTimeout(watch, time.Second)
				ran, running = rt.SetupStatus(probe, cid)
				end()
			case runtime.SudoRuntime:
				running = rt.SettingUp(cid)
			}
			if watch.Err() != nil {
				return
			}
			now := time.Now()
			b.setupRan = b.setupRan || ran || running
			if running && !paused {
				s.startStep(entry, "guest_setup")
			}
			if !running {
				left -= now.Sub(last)
				if left <= 0 {
					return
				}
			}
			last, paused = now, running
		}
	}()
	err := s.cfg.Runtime.Start(ctx, cid)
	cancel()
	<-done
	_, failed := errors.AsType[*runtime.SetupError](err)
	b.setupRan = b.setupRan || err == nil || failed
	return err
}
