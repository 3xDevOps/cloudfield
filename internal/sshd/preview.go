package sshd

import (
	"context"
	"io"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The service writes the acknowledgement and owns the conversation from then
// on. A returned error refuses the initial request before any acknowledgement.
type previewService interface {
	ServePreview(context.Context, domain.Run, control.Principal, io.ReadWriteCloser, func(context.Context) error) error
}

func (s *Server) servePreview(ctx context.Context, member domain.MemberID, ch subsystemConn) {
	defer func() { _ = ch.Close() }()
	var req protocol.DevRunParams
	if err := readDevelopmentHeader(ch, &req); err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	run, principal, authorize, err := s.developmentAccess(ctx, member, req.RunID, true)
	if err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	service, ok := s.cfg.Services.Development.(previewService)
	if !ok {
		refuseDevelopmentStream(ch, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "this server does not support local previews"})
		return
	}
	ctx, finish := developmentStreamLifetime(ctx, ch, authorize)
	defer finish(-1)
	if err := service.ServePreview(ctx, *run, principal, ch, authorize); err != nil {
		refuseDevelopmentStream(ch, err)
	}
}
