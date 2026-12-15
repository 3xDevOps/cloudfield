package server

import (
	"context"
	"errors"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/connection"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() {
	registerService("connections", func(d Deps) (Service, error) {
		if d.DataDir == "" || d.Runtime == nil {
			return nil, nil
		}
		svc := &connectionRuntime{images: connection.NewStdio(d.Runtime, d.DataDir)}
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
		d.SSH.Services.Connections = &sshd.ConnectionService{DB: db, Images: svc.images, List: svc.list}
		return svc, nil
	})
}

type connectionRuntime struct {
	db      *store.DB
	images  *connection.Stdio
	signIns *connection.SignIns
}

func (s *connectionRuntime) Start(ctx context.Context) error {
	if err := s.images.Sweep(ctx); err != nil {
		slog.Error("connections: clean up local images", "error", err)
	}
	return nil
}

func (s *connectionRuntime) Close() error {
	var err error
	if s.signIns != nil {
		err = s.signIns.Close()
	}
	return errors.Join(err, s.images.Close())
}

func (s *connectionRuntime) list(ctx context.Context, m domain.ConnectionMember, check func(context.Context) error) ([]connection.Tool, error) {
	ctx, cancel, err := s.signIns.Operation(ctx, m)
	if err != nil {
		return nil, err
	}
	defer cancel()
	if err := check(ctx); err != nil {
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
