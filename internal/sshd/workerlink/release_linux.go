//go:build linux

package workerlink

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// ErrReleaseRefused is a release the worker answered and did not carry
// out.
var ErrReleaseRefused = errors.New("the worker refused the release")

// Release is a workerrelease.Send: it carries op on one stream of the
// connection the worker's residents are reached on now, and returns the
// answer that came back on that same stream. ErrReleaseRefused is the
// worker's own answer that it still accounts for the VM; any other error
// leaves the release unknown. The caller asks again with the same
// operation.
func (x Resident) Release(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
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

// Call sends a call on a VM the worker holds for the team, on the
// connection its residents are reached on now.
func (x Resident) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return nil, err
	}
	return link.Conn.Call(ctx, req)
}

// List reads the VMs the worker holds for the team.
func (x Resident) List(ctx context.Context) (*hostpb.ListReply, error) {
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return nil, err
	}
	return link.Conn.List(ctx)
}

// Thaw lifts the hold on the VMs the worker has for the team.
func (x Resident) Thaw(ctx context.Context) error {
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return err
	}
	return link.Conn.Thaw(ctx)
}
