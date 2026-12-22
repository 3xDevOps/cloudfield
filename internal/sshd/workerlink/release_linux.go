//go:build linux

package workerlink

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/workeradmission"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

// ErrReleaseRefused is a release the worker answered and did not carry
// out.
var ErrReleaseRefused = errors.New("the worker refused the release")

// Releaser is one worker as workerrelease.Deliveries reaches it. Every
// field is set.
type Releaser struct {
	Links  *workeradmission.Links[*sshd.HostConn]
	Scope  workeradmission.Scope
	Worker string
}

// Send is a workerrelease.Send: it carries op on one stream of the
// connection the worker's residents are reached on now, and returns the
// answer that came back on that same stream. ErrReleaseRefused is the
// worker's own answer that it still accounts for the VM; any other error
// leaves the release unknown. The caller asks again with the same
// operation.
func (x Releaser) Send(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return none, err
	}
	ch, err := link.Conn.OpenGuest(ctx, []byte(linkwire.ReleaseStream))
	if err != nil {
		return none, err
	}
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	if err = linkwire.WriteFrame(ch, op); err != nil {
		return none, fmt.Errorf("send the release: %w", err)
	}
	var answer linkwire.ReleaseAnswer
	if err = linkwire.ReadFrame(ch, &answer); err != nil {
		return none, fmt.Errorf("the worker's answer to the release was lost: %w", err)
	}
	switch {
	case answer.Refused:
		return none, ErrReleaseRefused
	case answer.Confirmation == nil:
		return none, errors.New("the worker's answer to the release says nothing")
	}
	return *answer.Confirmation, nil
}
