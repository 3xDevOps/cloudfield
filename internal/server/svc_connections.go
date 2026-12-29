package server

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() {
	registerService("connections", func(d Deps) (Service, error) {
		if d.DataDir == "" || d.Runtime == nil {
			return nil, nil
		}
		if !d.Config.AssistantConnections {
			// Only a previously enabled server can have owned containers.
			dir := filepath.Join(d.DataDir, "connections")
			if info, err := os.Lstat(dir); err == nil && info.IsDir() {
				return connectionCleanup{Stdio: connection.NewStdio(d.Runtime, d.DataDir), dir: dir}, nil
			}
			return nil, nil
		}
		svc := &connectionRuntime{images: connection.NewStdio(d.Runtime, d.DataDir), reviewRequested: make(chan struct{}, 1)}
		db, ok := d.Store.(*store.DB)
		if !ok {
			return nil, errors.New("connections require a persistent store")
		}
		svc.db = db
		signIns, err := connection.OpenSignIns(context.Background(), d.DataDir, db, svc.probe)
		if err != nil {
			return nil, errors.Join(err, svc.Close())
		}
		svc.signIns = signIns
		d.SSH.ConnectionSignIn = signIns
		d.SSH.Services.Connections = &sshd.ConnectionService{
			DB: db, Images: svc.images, List: svc.list, ReviewRequested: svc.reviewRequested,
		}
		return svc, nil
	})
}

type connectionRuntime struct {
	db      *store.DB
	images  *connection.Stdio
	signIns *connection.SignIns

	reviewRequested chan struct{}

	mu     sync.Mutex
	closed bool
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *connectionRuntime) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.closed || s.cancel != nil {
		s.mu.Unlock()
		return nil
	}
	deadline := s.expireReviews(ctx)
	run, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	s.mu.Unlock()
	go func() {
		defer close(s.done)
		for {
			select {
			case <-run.Done():
				return
			case <-s.reviewRequested:
			case <-deadline:
			}
			deadline = s.expireReviews(run)
		}
	}()
	return connectionCleanup{Stdio: s.images}.Start(ctx)
}

type connectionCleanup struct {
	*connection.Stdio
	dir string
}

func (s connectionCleanup) Start(ctx context.Context) error {
	// The active service already holds this lock through OpenSignIns.
	if s.dir != "" {
		dir, err := os.OpenFile(s.dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil
		}
		defer func() { _ = dir.Close() }()
		if syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return nil
		}
	}
	if err := s.Sweep(ctx); err != nil {
		slog.Error("connections: clean up local images", "error", err)
	}
	return nil
}

func (s *connectionRuntime) expireReviews(ctx context.Context) <-chan time.Time {
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	next, err := s.db.ExpireConnectionReviewRequests(attempt)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("connections: expire review requests", "error", err)
		}
		return time.After(time.Minute)
	}
	if next.IsZero() {
		return nil
	}
	return time.After(time.Until(next))
}

func (s *connectionRuntime) Close() error {
	s.mu.Lock()
	s.closed = true
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	err := s.images.Close()
	if s.signIns != nil {
		err = errors.Join(err, s.signIns.Close())
	}
	return err
}

func (s *connectionRuntime) list(ctx context.Context, m domain.ConnectionMember, check func(context.Context) error) ([]connection.Tool, error) {
	ctx, cancel, err := s.signIns.Operation(ctx, m)
	if err != nil {
		return nil, err
	}
	defer cancel()
	if err = check(ctx); err != nil {
		return nil, err
	}
	c, err := s.db.GetConnection(ctx, m.MemberID, m.ConnectionID)
	if err != nil {
		return nil, err
	}
	var transport mcp.Transport
	if c.Transport == "http" {
		transport, err = s.signIns.Transport(ctx, m, false)
		if err != nil {
			return nil, err
		}
	}
	return s.probe(ctx, m.MemberID, c, check, transport)
}

func (s *connectionRuntime) probe(ctx context.Context, id domain.MemberID, c domain.Connection, check func(context.Context) error, transport mcp.Transport) ([]connection.Tool, error) {
	var tools []connection.Tool
	use := func(ctx context.Context, t mcp.Transport) error {
		if err := check(ctx); err != nil {
			return err
		}
		session, err := connection.Open(ctx, t)
		if err != nil {
			return err
		}
		tools, err = session.List(ctx)
		return errors.Join(err, session.Close())
	}
	if c.Transport == "stdio" {
		op, cleanup := s.images.Run(ctx, id, c.RunnerRef, check, use)
		if cleanup != nil {
			slog.Error("connections: clean up local container", "error", cleanup)
		}
		return tools, op
	}
	err := use(ctx, transport)
	return tools, err
}
