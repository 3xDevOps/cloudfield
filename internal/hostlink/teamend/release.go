//go:build linux

package teamend

import (
	"context"
	"log/slog"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// release answers one release stream of link's connection from the
// session path, which checks the operation against the link and against
// what this machine holds. Whatever it refuses is answered only as
// refused.
func (t *tunnel) release(ctx context.Context, link *workercheck.Link, nc ssh.NewChannel) {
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
	confirmation, err := t.streams.Residents.Release(fleetsession.WithLink(ctx, link), op)
	if err != nil {
		slog.Warn("teamend: a release is refused", "team", link.Team, "session", op.Request.Run, "error", err)
		_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Refused: true})
		return
	}
	_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Confirmation: &confirmation})
}
