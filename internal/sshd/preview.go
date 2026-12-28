package sshd

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// sshConn bounds sending close. A successful send still leaves Channel.Read
// blocked until the peer acknowledges it. Only handleSession seeing the end of
// the request queue confirms that, not cancellation of the preview context.
type previewConn struct {
	sshConn
	cancel context.CancelFunc
	closed <-chan struct{}
	once   sync.Once
	err    error
}

func (c *previewConn) Close() error {
	c.once.Do(func() {
		c.cancel()
		c.err = c.sshConn.Close()
		time.AfterFunc(sshChannelCloseTimeout, func() {
			select {
			case <-c.closed:
			default:
				c.abort()
			}
		})
	})
	return c.err
}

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
