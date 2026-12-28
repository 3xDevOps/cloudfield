package hostcall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// neverReceived starts the host's refusal of a repeat that carries only an
// op_id the host has no record of: the call never reached it.
const neverReceived = "the host never received op "

// ErrUnknown is a call that left and got no answer. Its record says
// unknown, and the caller asks the same host again with Resend once the
// link is back, never another host.
var ErrUnknown = errors.New("hostcall: the host did not answer")

// ErrOnItsWay refuses to resend a call this process still has on its way
// to the host. Reconnect code closes the old link's connection first: gRPC
// then fails every call on it within a second (TestCallOnAClosedLinkFails),
// and the call can be resent.
var ErrOnItsWay = errors.New("hostcall: the call is still on its way on an older link; close that link, then resend it")

// Caller makes this server's numbered calls to hosts and records each
// before it leaves. At most one send of a call is on its way at a time.
type Caller struct {
	ops store.HostOpStore
	now func() time.Time

	mu sync.Mutex
	// requests holds the whole request of each call from before it leaves
	// until its answer is recorded, for as long as this process lives: the
	// record keeps no spec.
	requests map[string]*pending
}

type pending struct {
	req     *hostpb.CallRequest
	sending bool
}

func NewCaller(ops store.HostOpStore) *Caller {
	return &Caller{ops: ops, now: time.Now, requests: map[string]*pending{}}
}

// Call records req as sent to host and sends a copy of it with its op_id
// and seq on client, then records the answer. A call that got no answer
// is ErrUnknown.
func (c *Caller) Call(ctx context.Context, host domain.HostID, client hostpb.HostClient, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	op := &store.HostOp{HostID: host, RunID: domain.RunID(req.GetRunId()), Generation: req.GetGeneration(), Op: req.GetOp(), SentAt: c.now()}
	req = proto.CloneOf(req)
	p := &pending{req: req, sending: true}
	// Recorded and held under one lock: a Resend that read the record
	// finds the call on its way.
	c.mu.Lock()
	err := c.ops.RecordHostOp(ctx, op)
	if err == nil {
		req.OpId, req.Seq = op.ID, op.Seq
		c.requests[op.ID] = p
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.send(ctx, client, p)
}

// Resend asks the host of op, a call recorded sent or unknown, for its
// answer: with the whole request while this process has it, else with
// the op_id and its position alone. The host answers that from its
// journal, as interrupted when it no longer holds a call at or before its
// last position, or refuses it as never received. The answer is recorded.
// A call still on its way is ErrOnItsWay.
func (c *Caller) Resend(ctx context.Context, client hostpb.HostClient, op *store.HostOp) (*hostpb.CallReply, error) {
	c.mu.Lock()
	p := c.requests[op.ID]
	if p == nil {
		p = &pending{req: &hostpb.CallRequest{OpId: op.ID, RunId: string(op.RunID), Generation: op.Generation, Seq: op.Seq}}
		c.requests[op.ID] = p
	}
	if p.sending {
		c.mu.Unlock()
		return nil, ErrOnItsWay
	}
	p.sending = true
	c.mu.Unlock()
	return c.send(ctx, client, p)
}

func (c *Caller) send(ctx context.Context, client hostpb.HostClient, p *pending) (*hostpb.CallReply, error) {
	id := p.req.GetOpId()
	reply, err := client.Call(ctx, p.req)
	if err == nil && reply.GetStatus() == StatusRunning {
		err = errors.New("the call is still running on the host")
	}
	if err != nil {
		err = errors.New(clip(err.Error()))
		rerr := c.ops.AnswerHostOp(context.WithoutCancel(ctx), id, store.HostOpUnknown, err.Error(), c.now())
		c.mu.Lock()
		if p.req.GetOp() == "" {
			delete(c.requests, id)
		} else {
			p.sending = false
		}
		c.mu.Unlock()
		if rerr != nil {
			return nil, fmt.Errorf("%w: %v; and recording that failed: %w", ErrUnknown, err, rerr)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnknown, err)
	}
	reply.Error = clip(reply.GetError())
	state, text := reply.GetStatus(), reply.GetError()
	switch state {
	case StatusDone, StatusFailed, StatusRefused, StatusInterrupted:
	default:
		state, text = StatusFailed, clip(fmt.Sprintf("the host answered with status %q: %s", state, text))
		reply.Status, reply.Error = state, text
	}
	err = c.ops.AnswerHostOp(context.WithoutCancel(ctx), id, state, text, c.now())
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		// A conflict is a record answered already, by the call this
		// resend raced: nothing is left to ask.
		if errors.Is(err, store.ErrConflict) {
			delete(c.requests, id)
		} else {
			p.sending = false
		}
		return nil, fmt.Errorf("hostcall: record the answer to %s: %w", id, err)
	}
	delete(c.requests, id)
	return reply, nil
}

// The primary keeps the record of an answered call for keepRecords and
// prunes once every pruneEvery.
const (
	keepRecords = 30 * 24 * time.Hour
	pruneEvery  = 24 * time.Hour
)

// Prune drops the records of calls answered more than 30 days ago, as
// store.PruneHostOps keeps them, now and then once a day until ctx ends.
// The primary starts it once, beside the Caller.
func (c *Caller) Prune(ctx context.Context) error {
	tick := time.NewTicker(pruneEvery)
	defer tick.Stop()
	for {
		if _, err := c.ops.PruneHostOps(ctx, c.now().Add(-keepRecords)); err != nil && ctx.Err() == nil {
			return fmt.Errorf("hostcall: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// maxErrorText bounds the text of a host's answer this server keeps, so a
// host cannot fill the database: what is past it is cut and counted.
const maxErrorText = 1024

func clip(text string) string {
	if len(text) <= maxErrorText {
		return text
	}
	cut := strings.ToValidUTF8(text[:maxErrorText], "")
	return cut + fmt.Sprintf("...(%d more bytes)", len(text)-len(cut))
}

// NeverReceived says whether reply is the host's refusal of a repeat it
// has no record of.
func NeverReceived(reply *hostpb.CallReply) bool {
	return reply.GetStatus() == StatusRefused && strings.HasPrefix(reply.GetError(), neverReceived)
}

// ErrRestoreLost is a restore cut short after the VM's saved memory went:
// repeating it cannot work, and a boot would start the session over.
var ErrRestoreLost = errors.New("hostcall: the restore was cut short and the VM's saved memory is gone")

// After returns the calls that carry on after a call of op came back
// interrupted, or never reached the host, each to be sent with a new seq;
// vm is the VM as the host lists it now, nil when it is not listed. No
// calls and no error: what op did is already done.
func After(op string, vm *hostpb.VMState) ([]string, error) {
	switch op {
	case "create":
		// A create cut short can leave a VM directory without its record,
		// and the host keeps reservations only in memory: admit again.
		return []string{"destroy", "admit", "create"}, nil
	case "save":
		if vm.GetSaved() && vm.GetSnapshot() {
			return nil, nil
		}
	case "restore":
		// While a restore runs the record reads exited: only saved counts.
		if !vm.GetSaved() {
			return nil, ErrRestoreLost
		}
	}
	return []string{op}, nil
}
