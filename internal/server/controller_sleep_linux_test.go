package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// restartedController is the scheduler and VM runtime a controller starts
// over c's records and links, with c's session recorded asleep.
func restartedController(t *testing.T, c *parkedCase) *scheduler.Scheduler {
	t.Helper()
	s, dir := c.e.s, t.TempDir()
	started := time.Now().UTC()
	if _, err := s.db.UpdateRunStatus(c.ctx, c.run, domain.RunRunning, "", "", &started, nil); err != nil {
		t.Fatal(err)
	}
	row, err := s.db.GetRun(c.ctx, c.run)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "scheduler")
	if err = os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(map[string]any{
		"run_id": c.id, "container_id": "vm-" + c.id, "workspace_id": row.WorkspaceID, "mode": row.Mode, "asleep_since": started,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(state, c.id+".json"), record, 0o600); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	git, err := gitengine.New(gitengine.Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = git.Close() })
	pty, err := ptyhost.New(ptyhost.Config{TranscriptDir: filepath.Join(dir, "transcripts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pty.Close() })
	images, err := vmimage.OpenConfigs(filepath.Join(dir, "images"), disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	rt, err := vm.NewController(c.ctx, vm.ControllerConfig{DataDir: dir, Images: images, Hosts: s.hosts()})
	if err != nil {
		t.Fatal(err)
	}
	sched, err := scheduler.New(scheduler.Config{
		Store: s.db.WithSpares(), Runtime: rt, Bus: bus, Git: lazyGit{git}, PTY: pty, StateDir: state, DataDir: dir,
		WorkerSessions: s, ControllerOnly: true, MinFreeBytes: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(c.ctx)
	ended := make(chan error, 1)
	go func() { ended <- sched.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if startErr := <-ended; startErr != nil {
			t.Errorf("the scheduler: %v", startErr)
		}
		_ = sched.Close()
	})
	return sched
}

// A controller that restarts takes up a session that slept on a worker
// through the runtime, the lifecycle and the link a server has: only the
// worker's end is simulated. The session has an owner only once its worker
// lists it paused, and is paused by a numbered call when it is not.
func TestARestartedControllerTakesUpASleepingWorkerSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		// before is what the last server and the worker did.
		before func(t *testing.T, c *parkedCase)
		calls  string
	}{
		{"paused", func(t *testing.T, c *parkedCase) {
			// Its disk was not kept, which its wake still owes.
			at := vm.HostRun{Run: c.id, Host: "w0", Generation: 1}
			if _, err := c.e.s.hosts().(vm.SessionSleeper).SleepSession(c.ctx, at); !errors.Is(err, runtime.ErrHaltPending) {
				t.Fatalf("a pause whose disk was not kept: %v", err)
			}
		}, "create boot pause"},
		{"the pause was never sent", func(*testing.T, *parkedCase) {}, "create boot pause"},
		{"the pause gets no answer", func(_ *testing.T, c *parkedCase) {
			c.lost.set(func(l *linkEnd) { l.loseAnswer = "pause" })
		}, "create boot pause pause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newRunningLinkCase(t)
			c.lost.set(func(l *linkEnd) {
				l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, UnitActive: true}}
			})
			tc.before(t, c)
			// Until the worker lists the sandbox nothing is asked of it.
			var listed []*hostpb.VMState
			c.lost.set(func(l *linkEnd) { listed, l.listed = l.listed, nil })
			quiet, _ := c.lost.took()
			sched := restartedController(t, c)
			<-sched.RecoveryReady()
			time.Sleep(200 * time.Millisecond)
			if calls, _ := c.lost.took(); calls != quiet || sched.Sleep(c.run).AsleepSince != nil {
				t.Fatalf("with no sandbox listed: calls %q, asleep %+v; want %q and no owner", calls, sched.Sleep(c.run), quiet)
			}
			c.lost.set(func(l *linkEnd) { l.listed = listed })
			for deadline := time.Now().Add(time.Minute); !sched.Sleep(c.run).InMemory; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					calls, _ := c.lost.took()
					t.Fatalf("the session was not taken up; the worker took %q", calls)
				}
			}
			var paused bool
			c.lost.set(func(l *linkEnd) { paused = len(l.listed) == 1 && l.listed[0].GetPaused() })
			if calls, _ := c.lost.took(); calls != tc.calls || !paused {
				t.Errorf("the worker took %q and lists it paused %v; want %q, paused", calls, paused, tc.calls)
			}
			if calls, _ := c.taking.took(); calls != "" {
				t.Errorf("another worker took %q", calls)
			}
			row, err := c.e.s.db.GetRun(c.ctx, c.run)
			if err != nil || row.Status.Terminal() || row.Machine != "w0" || row.VMGeneration != 1 {
				t.Errorf("the session is %+v, %v; want it open on w0 at generation 1", row, err)
			}
		})
	}
}
