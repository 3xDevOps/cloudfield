//go:build linux

package teamend

import (
	"context"
	"log/slog"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// The stream selects the operation before any request bytes are read.
func (t *tunnel) release(ctx context.Context, nc ssh.NewChannel, handle workerrelease.Send) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	var op workerrelease.Operation
	if err = linkwire.ReadFrame(ch, &op); err != nil {
		return
	}
	confirmation, err := handle(fleetsession.WithLink(ctx, t.link), op)
	if err != nil {
		slog.Warn("teamend: a release request is refused", "team", t.link.Team, "session", op.Request.Run, "error", err)
		_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Refused: true})
		return
	}
	_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Confirmation: &confirmation})
}
