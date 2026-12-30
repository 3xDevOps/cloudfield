package vm

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func TestWorkerTerminalOwnsAndQuiescesItsDraft(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt bool
		exit      int
		freezeErr error
	}{
		{"finished", false, 0, nil}, {"failed", false, 1, nil}, {"stopped", true, 0, nil},
		{"unconfirmed state", false, 0, errors.ErrUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = teamA + "-terminal-0123456789abcdef0123456789abcdef"
			h := newTeamHarness(t)
			host := &Host{e: h.engine}
			dir := t.TempDir()
			spec := runtime.Spec{Image: "standard", User: "1000:1000", MemoryLimitBytes: 2 << 30, Offline: true, CreationKey: key, WorkingDir: "/draft", Command: []string{"install"},
				Mounts: []runtime.Mount{{Kind: runtime.MountState, ContainerPath: "/draft", HostPath: dir, Subpath: "0"}}}
			if err := host.Create(t.Context(), spec); err == nil {
				t.Fatal("terminal with no end")
			}
			ctx := EndingAt(t.Context(), time.Now().Add(time.Hour))
			if err := host.Create(ctx, spec); err != nil {
				t.Fatal(err)
			}
			rec := mustLoad(t, h.engine, key)
			wantDisk := fakeDataDisk{filepath.Join(dir, stateDiskFile), 64 << 30, 0}
			if rec.Kind != vmkind.Terminal || rec.Instance == "" || rec.Net != offline || len(rec.CheckoutDisks) != 0 || !slices.Equal(rec.OwnedDirs, []string{"/draft"}) || !slices.Contains(h.images.dataDisks, wantDisk) {
				t.Fatal("terminal is missing its private draft disk")
			}
			if err := host.Start(ctx, key); err != nil {
				t.Fatal(err)
			}
			g := h.guest(key)
			g.sessionErr = context.DeadlineExceeded
			if err := host.Pause(ctx, key); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("failed pause: %v", err)
			}
			if after := mustLoad(t, h.engine, key); after.Frozen || after.WakeCount != 2 {
				t.Fatal("pause rollback did not advance the wake")
			}
			g.sessionErr = nil
			if err := host.Pause(ctx, key); err != nil || !g.isSessionFrozen() {
				t.Fatalf("freeze draft: %v", err)
			}
			if _, err := host.CloneState(ctx, key, false); err == nil {
				t.Fatal("live draft clone")
			}
			g.sessionErr = guest.ErrNotFrozen
			if _, err := host.CloneState(ctx, key, true); !errors.Is(err, guest.ErrNotFrozen) {
				t.Fatalf("draft cloned without guest freeze acknowledgement: %v", err)
			}
			g.sessionErr = nil
			flushed := g.flushes
			export, err := host.CloneState(ctx, key, true)
			if err == nil {
				_ = export.State.Close()
				if !export.Frozen || export.Clean || export.Stopped || export.Wake != 2 {
					t.Fatal("unexpected checkpoint state")
				}
			} else if !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.ENOTTY) {
				t.Fatal(err)
			}
			if g.flushes != flushed+1 {
				t.Fatal("frozen draft was not flushed")
			}
			g.sessionErr = guest.ErrNotFrozen
			if err = host.Resume(ctx, key); !errors.Is(err, guest.ErrNotFrozen) {
				t.Fatalf("failed thaw: %v", err)
			}
			if after := mustLoad(t, h.engine, key); !after.Frozen || after.WakeCount != 3 {
				t.Fatal("failed thaw did not reserve the next wake while paused")
			}
			g.sessionErr = nil
			if err = host.Resume(ctx, key); err != nil {
				t.Fatal(err)
			}
			g.stateFreezeErr = tc.freezeErr
			g.procs[guest.MainID].exit(tc.exit)
			if tc.interrupt {
				if err = host.Stop(ctx, key, time.Second); err != nil {
					t.Fatal(err)
				}
			} else {
				watch, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { host.WatchExits(watch); close(done) }()
				defer func() { cancel(); <-done }()
				for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					state, readErr := host.State(ctx, key)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if state.Exited && !state.UnitActive {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("worker did not record job exit")
					}
				}
			}
			if err = host.ExportStopped(ctx, key, func(e Exported) error {
				if !e.Stopped || e.Wake != 4 || e.Clean != (tc.exit == 0 && !tc.interrupt && tc.freezeErr == nil) || e.State == nil || e.Instance == "" || len(e.Checkouts) != 0 {
					t.Fatal("incorrect terminal export")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
