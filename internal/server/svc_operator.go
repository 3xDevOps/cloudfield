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

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerService("operator", func(d Deps) (Service, error) {
		if d.Config.Operator == nil {
			return nil, nil
		}
		return &operatorService{d: d, apply: func(ctx context.Context) error {
			changed, err := d.Runs.ApplyOperator(ctx)
			if srv := d.SSHServer(); changed && srv != nil {
				srv.RoomAppeared()
			}
			return err
		}}, nil
	})
}

type operatorService struct {
	d Deps
	// apply puts the accepted file's settings into force where they are
	// not read at each use. It is called after every read of the file, so
	// one that failed is tried again.
	apply  func(context.Context) error
	http   *http.Server
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func (s *operatorService) reload(ctx context.Context) error {
	audit, ok := s.d.Store.(store.AuditStore)
	if !ok {
		return errors.New("audit store unavailable")
	}
	return s.d.Config.Operator.Reload(auditOperator(ctx, audit))
}

func auditOperator(ctx context.Context, audit store.AuditStore) func(field, delta string) error {
	return func(field, delta string) error {
		return audit.AddAudit(ctx, &store.AuditEntry{At: time.Now().UTC(), Via: "operator", Method: "operator." + field, Target: delta, Security: true})
	}
}

func (s *operatorService) Start(ctx context.Context) error {
	path := filepath.Join(s.d.DataDir, "operator.sock")
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Bind privately so only the server can connect before chmod.
	stage, err := os.MkdirTemp(s.d.DataDir, ".o")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(stage) }()
	tmp := filepath.Join(stage, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0600); err != nil {
		_ = listener.Close()
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = listener.Close()
		return err
	}
	listener.SetUnlinkOnClose(false)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/operator", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(s.d.Config.Operator.Status()); err != nil {
			slog.Warn("write operator status", "error", err)
		}
	})
	mux.HandleFunc("POST /v1/prepare-reboot", func(w http.ResponseWriter, r *http.Request) {
		if err := s.d.Runs.PrepareReboot(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/sessions/{run}/hold", s.holdSession)
	mux.HandleFunc("POST /v1/sessions/{run}/release", s.releaseSession)
	mux.HandleFunc("GET /v1/sessions/holds", s.listHolds)
	mux.HandleFunc("POST /v1/sessions/{run}/pause-unattended", s.pauseUnattended)
	if s.d.Config.OperatorFirstOwner {
		mux.HandleFunc("POST /v1/first-owner/acceptance", s.firstOwnerAcceptance)
	}
	if s.d.Config.OperatorMembership {
		mux.HandleFunc("POST /v1/membership", s.membership)
		mux.HandleFunc("POST /v1/membership/history/start", s.membershipPosition(true))
		mux.HandleFunc("POST /v1/membership/position", s.membershipPosition(false))
	}
	lifetime, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return lifetime }}
	last := s.reload(ctx)
	if last != nil {
		slog.Warn("operator file refused", "error", last)
	}
	lastApply := s.apply(ctx)
	if lastApply != nil {
		slog.Warn("operator settings not in force", "error", lastApply)
	}
	s.wg.Go(func() {
		defer func() { _ = os.Remove(path) }()
		if err := s.http.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve operator status", "error", err)
		}
	})
	s.wg.Go(func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
				err := s.reload(lifetime)
				if err != nil && fmt.Sprint(err) != fmt.Sprint(last) {
					slog.Warn("operator file refused", "error", err)
				}
				last = err
				err = s.apply(lifetime)
				if err != nil && fmt.Sprint(err) != fmt.Sprint(lastApply) {
					slog.Warn("operator settings not in force", "error", err)
				}
				lastApply = err
			}
		}
	})
	s.wg.Go(func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			if s.d.Config.Operator.Paused() {
				if err := s.d.Runs.SleepForOperator(lifetime); err != nil && lifetime.Err() == nil {
					slog.Warn("pause compute", "error", err)
				}
			}
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
			}
		}
	})
	return nil
}

func (s *operatorService) Close() error {
	if s.cancel == nil {
		return nil
	}
	s.cancel()
	err := s.http.Shutdown(context.Background())
	s.wg.Wait()
	return err
}
