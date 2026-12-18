package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type usageMeter struct {
	dir     string
	db      *store.DB
	mu      sync.Mutex
	pending []store.AwakeChange
}

func (u *usageMeter) changed(c scheduler.AwakeChange) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pending = append(u.pending, c)
	if len(u.pending) == 1 {
		if err := u.flush(context.Background()); err != nil {
			slog.Error("server: retry recording awake changes in order", "error", err)
		}
	}
}

func (u *usageMeter) flush(ctx context.Context) error {
	for len(u.pending) > 0 {
		if err := u.db.RecordAwake(ctx, u.pending[0]); err != nil {
			return err
		}
		u.pending = u.pending[1:]
	}
	return nil
}

func reconcileUsage(ctx context.Context, db *store.DB, live []domain.RunID) error {
	open, err := db.UsageAwake(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	adopt := make([]domain.RunID, 0, len(live))
	for _, id := range live {
		if _, ok := open[id]; !ok {
			adopt = append(adopt, id)
		}
		delete(open, id)
	}
	// Retire stale slots before adopting new ones to avoid a false peak.
	for id, owner := range open {
		if err = db.RecordAwake(ctx, store.AwakeChange{Run: id, Member: owner, From: "awake", To: "none", Cause: "recovery", At: now}); err != nil {
			return err
		}
	}
	for _, id := range adopt {
		run, getErr := db.GetRun(ctx, id)
		if getErr != nil {
			return getErr
		}
		if err = db.RecordAwake(ctx, store.AwakeChange{Run: id, Member: run.MemberID, From: "none", To: "awake", Cause: "recovery", At: now}); err != nil {
			return err
		}
	}
	return nil
}

func (u *usageMeter) sample(ctx context.Context, rt runtime.Runtime) error {
	due, err := u.db.UsageDiskDue(ctx, time.Now())
	if err != nil || !due {
		return err
	}
	sessions, err := u.db.UsageSessions(ctx)
	if err != nil {
		return err
	}
	controller, sandboxes, err := disk.UsageBytes(u.dir, sessions)
	if err != nil {
		return err
	}
	if docker, ok := rt.(containerSizer); ok {
		layers, sizeErr := docker.ContainerSizes(ctx)
		if sizeErr != nil {
			return sizeErr
		}
		for key, n := range layers {
			if sessions[domain.RunID(key)] {
				sandboxes += n
			}
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err = u.flush(ctx); err != nil {
		return err
	}
	return u.db.RecordUsageDisk(ctx, store.UsageDisk{At: time.Now(), Controller: controller, Sessions: sandboxes})
}

func (u *usageMeter) report(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	err := u.flush(r.Context())
	u.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	rows, err := u.db.UsageTotals(r.Context(), time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err = json.NewEncoder(w).Encode(struct {
		Version int                `json:"version"`
		Rows    []store.UsageTotal `json:"rows"`
	}{1, rows}); err != nil {
		slog.Warn("server: write usage totals", "error", err)
	}
}

func (u *usageMeter) serve(ctx context.Context, s *scheduler.Scheduler, rt runtime.Runtime) error {
	select {
	case <-ctx.Done():
		return nil
	case <-s.RecoveryReady():
	}
	u.mu.Lock()
	err := u.flush(ctx)
	if err == nil {
		var live []domain.RunID
		for _, h := range s.AwakeSessions() {
			if h.Run != "" {
				live = append(live, h.Run)
			}
		}
		err = reconcileUsage(ctx, u.db, live)
	}
	u.mu.Unlock()
	if err != nil {
		return fmt.Errorf("recover awake sessions: %w", err)
	}
	// Bind privately so even a permissive umask cannot expose the socket
	// between listen and chmod.
	path := filepath.Join(u.dir, "usage.sock")
	if info, e := os.Lstat(path); e == nil && info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", path)
	}
	stage, err := os.MkdirTemp(u.dir, ".u")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(stage) }()
	tmp := filepath.Join(stage, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	if err = os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	defer func() { _ = os.Remove(path) }()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/usage", u.report)
	server := http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	defer func() { _ = server.Close() }()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err = u.sample(ctx, rt); err != nil && ctx.Err() == nil {
			slog.Warn("server: retry daily usage reading", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case err = <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-tick.C:
			u.mu.Lock()
			err = u.flush(ctx)
			u.mu.Unlock()
			if err != nil && ctx.Err() == nil {
				slog.Error("server: retry recording awake changes", "error", err)
			}
		}
	}
}
