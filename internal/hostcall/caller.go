package hostcall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// neverReceived starts the host's refusal of a repeat that carries only an
// op_id the host has no record of: the call never reached it.
const neverReceived = "the host never received op "

// ErrUnknown is a call that left and got no answer. Its record says
// unknown, and the caller asks the same host again with Resend once the
// link is back, never another host.
var ErrUnknown = errors.New("hostcall: the host did not answer")

// Caller makes this server's numbered calls to hosts and records each
// before it leaves.
type Caller struct {
	ops store.HostOpStore
	now func() time.Time

	mu sync.Mutex
	// requests holds the whole request of each call from before it leaves
	// until its answer is recorded, for as long as this process lives: the
	// record keeps no spec.
	requests map[string]*pending
	// settled is signalled when a send's outcome is recorded.
	settled *sync.Cond
}

// pending is a call this process sent, and the answer recorded for it.
type pending struct {
	req   *hostpb.CallRequest
	reply *hostpb.CallReply
	// sending counts the sends of req not yet recorded.
	sending int
}

func NewCaller(ops store.HostOpStore) *Caller {
	c := &Caller{ops: ops, now: time.Now, requests: map[string]*pending{}}
	c.settled = sync.NewCond(&c.mu)
	return c
}

// Call records req as sent to host and sends a copy of it with its op_id
// and seq on client, then records the answer. A call that got no answer
// is ErrUnknown.
func (c *Caller) Call(ctx context.Context, host domain.HostID, client hostpb.HostClient, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	op := &store.HostOp{HostID: host, RunID: domain.RunID(req.GetRunId()), Generation: req.GetGeneration(), Op: req.GetOp(), SentAt: c.now()}
	if err := c.ops.RecordHostOp(ctx, op); err != nil {
		return nil, err
	}
	req = proto.CloneOf(req)
	req.OpId, req.Seq = op.ID, op.Seq
	p := &pending{req: req}
	c.mu.Lock()
	c.requests[op.ID] = p
	c.mu.Unlock()
	return c.send(ctx, client, p)
}

// Resend asks the host of op, a call recorded sent or unknown, for its
// answer: with the whole request while this process has it, else with
// the op_id and its position alone. The host answers that from its
// journal, as interrupted when it no longer holds a call at or before its
// last position, or refuses it as never received. The answer is recorded.
func (c *Caller) Resend(ctx context.Context, client hostpb.HostClient, op *store.HostOp) (*hostpb.CallReply, error) {
	c.mu.Lock()
	p := c.requests[op.ID]
	c.mu.Unlock()
	if p == nil {
		p = &pending{req: &hostpb.CallRequest{OpId: op.ID, RunId: string(op.RunID), Generation: op.Generation, Seq: op.Seq}}
	}
	return c.send(ctx, client, p)
}

func (c *Caller) send(ctx context.Context, client hostpb.HostClient, p *pending) (*hostpb.CallReply, error) {
	id := p.req.GetOpId()
	c.mu.Lock()
	p.sending++
	c.mu.Unlock()
	reply, err := client.Call(ctx, p.req)
	if err == nil && reply.GetStatus() == StatusRunning {
		err = errors.New("the call is still running on the host")
	}
	if err != nil {
		rerr := c.ops.AnswerHostOp(context.WithoutCancel(ctx), id, store.HostOpUnknown, err.Error(), c.now())
		// A resend of the same call on a newer link may be on its way to
		// an answer: wait for it, and its answer, recorded over unknown,
		// is this call's.
		stop := context.AfterFunc(ctx, func() {
			c.mu.Lock()
			c.settled.Broadcast()
			c.mu.Unlock()
		})
		c.mu.Lock()
		p.sending--
		c.settled.Broadcast()
		for p.reply == nil && p.sending > 0 && ctx.Err() == nil {
			c.settled.Wait()
		}
		answered := p.reply
		c.mu.Unlock()
		stop()
		if answered != nil {
			return proto.CloneOf(answered), nil
		}
		if rerr != nil {
			return nil, fmt.Errorf("%w: %v; and recording that failed: %w", ErrUnknown, err, rerr)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnknown, err)
	}
	state, text := reply.GetStatus(), reply.GetError()
	switch state {
	case StatusDone, StatusFailed, StatusRefused, StatusInterrupted:
	default:
		state, text = StatusFailed, fmt.Sprintf("the host answered with status %q: %s", state, text)
	}
	// A resend that raced the call itself gets the same answer, recorded
	// once.
	err = c.ops.AnswerHostOp(context.WithoutCancel(ctx), id, state, text, c.now())
	c.mu.Lock()
	defer c.mu.Unlock()
	p.sending--
	c.settled.Broadcast()
	if err != nil && !errors.Is(err, store.ErrConflict) {
		return nil, fmt.Errorf("hostcall: record the answer to %s: %w", id, err)
	}
	p.reply = reply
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
