//go:build linux

package workerlink

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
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
	return exchangeRelease(ctx, link.Conn, linkwire.ReleaseStream, op)
}

// LookupRelease reads the outcome of an earlier operation on the current
// link. An unavailable answer leaves the outcome unknown, even on refusal.
// Never retry a lookup as a release.
func (x Resident) LookupRelease(ctx context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	q := op.Request
	digest, err := workerrelease.OperationDigest(op)
	if err != nil || x.Blocks || q.Worker != x.Worker || q.Team != x.Scope.Team ||
		q.Controller != x.Scope.ControllerKey || op.Epoch < 1 || uint64(op.Epoch) >= x.Scope.Epoch {
		return none, workerrelease.ErrUnconfirmed
	}
	link, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return none, err
	}
	// A channel close can itself wait for SSH traffic. The read-only
	// exchange owns its request until the peer or the link closes.
	op.Request.Receipts = slices.Clone(op.Request.Receipts)
	if op.Frozen != nil {
		frozen := *op.Frozen
		op.Frozen = &frozen
	}
	type result struct {
		confirmation workerrelease.Confirmation
		err          error
	}
	done := make(chan result, 1)
	go func() {
		c, lookupErr := exchangeRelease(ctx, link.Conn, linkwire.LookupReleaseStream, op)
		done <- result{c, lookupErr}
	}()
	var got workerrelease.Confirmation
	select {
	case <-ctx.Done():
		return none, ctx.Err()
	case answer := <-done:
		if err = ctx.Err(); err != nil {
			return none, err
		}
		if answer.err != nil {
			return none, fmt.Errorf("%w: lookup: %v", workerrelease.ErrUnconfirmed, answer.err)
		}
		got = answer.confirmation
	}
	if got.ID != op.ID || got.OperationDigest != digest {
		return none, workerrelease.ErrUnconfirmed
	}
	current, _, err := x.Links.ForResident(x.Scope, x.Worker)
	if err != nil {
		return none, err
	}
	if current != link || !link.Conn.Current() {
		return none, sshd.ErrHostNotLinked
	}
	if err = ctx.Err(); err != nil {
		return none, err
	}
	return got, nil
}

func exchangeRelease(ctx context.Context, conn *sshd.HostConn, stream string, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	none := workerrelease.Confirmation{}
	ch, err := conn.OpenGuest(ctx, []byte(stream))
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
