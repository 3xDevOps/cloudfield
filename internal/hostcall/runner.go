// Package hostcall carries the numbered calls a primary makes to a host:
// the host writes each down before it acts, answers a repeat from what it
// wrote, and refuses a call that is not after the last one on the same
// session's VM.
package hostcall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// The status of a CallReply.
const (
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusRefused     = "refused"
	StatusInterrupted = "interrupted"
	// StatusRunning answers a repeat whose call was still running when the
	// repeat's deadline came.
	StatusRunning = "running"
)

// interruptedError is the error of a call the journal holds no answer for.
const interruptedError = "the host agent stopped during this call"

// ops are the operations a CallRequest may name.
var ops = map[string]bool{
	"admit": true, "create": true, "boot": true, "stop": true, "save": true, "restore": true,
	"pause": true, "resume": true, "destroy": true, "end": true, "hold": true, "release": true,
}

// Do carries out one call on the host and answers it. It runs to the end
// even when the caller that asked has gone: a repeat waits for it. Its
// context is cancelled only when an end of its run is taken meanwhile.
type Do func(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply

// Runner answers the calls of one host. Its journal holds every call it
// started and every answer it gave, so that the answers outlive the agent.
type Runner struct {
	do Do

	// apart keeps the generations of one run apart: see OpenApart.
	apart bool

	mu      sync.Mutex
	journal *os.File
	broken  error
	calls   map[string]*call
	last    map[lane]position
	// top is the highest generation an admit or a create named for each
	// run, kept when apart. No other call raises it: an end of a
	// generation this machine never made refuses no later create.
	top map[string]int64
	// tail is the done channel of each run's last call taken: the calls of
	// one run are carried out one at a time, in the order they were taken.
	tail map[string]chan struct{}
	// ended is the position of each lane's last end taken: a call taken
	// before it and not yet started is refused.
	ended map[lane]position
	// running is each run's call being carried out, for an end to cut it
	// short.
	running map[string]running
}

// lane is what one sequence of calls is about: a run, or, when the
// runner keeps generations apart, one generation of a run.
type lane struct {
	run        string
	generation int64
}

type running struct {
	cancel     context.CancelFunc
	generation int64
}

func (r *Runner) lane(req *hostpb.CallRequest) lane {
	if r.apart {
		return lane{req.GetRunId(), req.GetGeneration()}
	}
	return lane{run: req.GetRunId()}
}

type call struct {
	done  chan struct{}
	reply *hostpb.CallReply
}

type position struct{ generation, seq int64 }

func (p position) before(q position) bool {
	return p.generation < q.generation || p.generation == q.generation && p.seq < q.seq
}

// Open reads the journal at path, answers every call it started and did
// not finish as interrupted, keeps the calls the compaction rule keeps
// (see compact), and returns a Runner that carries out calls with do.
func Open(path string, do Do, now time.Time) (*Runner, error) {
	return open(path, do, now, false)
}

// OpenApart is Open for a host that names the generation of every VM it
// acts on. A call is after the last one of its own generation, not of its
// run, so the VM of an older generation still takes its calls once a
// newer one was named. An end cuts short and overtakes the calls of its
// own generation only. An admit or a create below the highest generation
// an admit or a create named for its run is refused.
func OpenApart(path string, do Do, now time.Time) (*Runner, error) {
	return open(path, do, now, true)
}

func open(path string, do Do, now time.Time, apart bool) (*Runner, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("hostcall: make the journal's directory: %w", err)
	}
	entries, err := readJournal(path)
	if err != nil {
		return nil, err
	}
	entries = compact(entries, now, apart)
	if err = rewriteJournal(path, entries); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("hostcall: open the journal: %w", err)
	}
	r := &Runner{do: do, apart: apart, journal: f, calls: map[string]*call{}, last: map[lane]position{}, top: map[string]int64{},
		tail: map[string]chan struct{}{}, ended: map[lane]position{}, running: map[string]running{}}
	for _, e := range entries {
		done := make(chan struct{})
		close(done)
		r.calls[e.call.GetOpId()] = &call{done: done, reply: e.reply}
		r.advance(e.call)
	}
	return r, nil
}

// makes reports whether req asks this machine for the VM of its
// generation: an admit or a create.
func makes(req *hostpb.CallRequest) bool {
	return req.GetOp() == "admit" || req.GetOp() == "create"
}

// advance moves the run's last position to the call's, if it is later.
func (r *Runner) advance(req *hostpb.CallRequest) {
	p := position{req.GetGeneration(), req.GetSeq()}
	if l := r.lane(req); r.last[l].before(p) {
		r.last[l] = p
	}
	if r.apart && makes(req) && r.top[req.GetRunId()] < req.GetGeneration() {
		r.top[req.GetRunId()] = req.GetGeneration()
	}
}

// Call answers req: a repeat of an op_id from its recorded answer, after
// waiting for it while it runs (until ctx ends, then StatusRunning); a call
// that is not after the run's last with StatusRefused; any other after
// writing it down, by do, once the run's earlier calls have finished;
// an end does not wait for them.
func (r *Runner) Call(ctx context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
	r.mu.Lock()
	if c := r.calls[req.GetOpId()]; c != nil {
		r.mu.Unlock()
		select {
		case <-c.done:
		case <-ctx.Done():
			return &hostpb.CallReply{OpId: req.GetOpId(), Status: StatusRunning}
		}
		reply := proto.CloneOf(c.reply)
		reply.Repeat = true
		return reply
	}
	if req.GetOp() == "" && req.GetOpId() != "" {
		reply := r.unseen(req)
		r.mu.Unlock()
		return reply
	}
	if err := r.admit(req); err != nil {
		r.mu.Unlock()
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: StatusRefused, Error: err.Error()}
	}
	c := &call{done: make(chan struct{})}
	if err := r.write(phaseBegin, req, nil); err != nil {
		r.mu.Unlock()
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: StatusRefused, Error: err.Error()}
	}
	r.calls[req.GetOpId()] = c
	r.advance(req)
	run, at := req.GetRunId(), position{req.GetGeneration(), req.GetSeq()}
	l := r.lane(req)
	prev := r.tail[run]
	r.tail[run] = c.done
	if req.GetOp() == "end" {
		r.ended[l] = at
		if now, ok := r.running[run]; ok && (!r.apart || now.generation == req.GetGeneration()) {
			now.cancel()
		}
		if prev != nil {
			// An end cuts a stuck VM: it starts at once, and what comes
			// after it waits for it and for every call before it.
			r.tail[run] = r.joined(run, prev, c.done)
			prev = nil
		}
	}
	r.mu.Unlock()

	if prev != nil {
		<-prev
	}
	// The call runs to its end after its caller has gone; only an end of
	// its run cancels it.
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	r.mu.Lock()
	end, ended := r.ended[l]
	overtaken := ended && at.before(end)
	if !overtaken && req.GetOp() != "end" {
		r.running[run] = running{cancel, req.GetGeneration()}
	}
	r.mu.Unlock()
	var reply *hostpb.CallReply
	if overtaken {
		// Taken before an end and not started: running it now could
		// start the VM the end stopped.
		reply = &hostpb.CallReply{Status: StatusRefused, Error: fmt.Sprintf("an end of this VM at generation %d sequence %d came after this call", end.generation, end.seq)}
	} else {
		reply = r.do(callCtx, req)
	}
	if reply == nil {
		reply = &hostpb.CallReply{Status: StatusFailed, Error: "hostcall: the call gave no answer"}
	}
	reply.OpId, reply.Repeat, reply.RefusedClass = req.GetOpId(), false, classOf(reply)

	r.mu.Lock()
	// The answer stands even when it cannot be written down: the call ran.
	// After a restart the journal says interrupted, which every caller
	// takes as "do it again"; until then no new call is taken.
	_ = r.write(phaseEnd, req, reply)
	c.reply = reply
	if req.GetOp() != "end" {
		delete(r.running, run)
	}
	if r.tail[run] == c.done {
		delete(r.tail, run)
	}
	r.mu.Unlock()
	close(c.done)
	return proto.CloneOf(reply)
}

// joined returns a channel closed once a and b are, and drops it from
// the run's tail then if it is still there.
func (r *Runner) joined(run string, a, b chan struct{}) chan struct{} {
	both := make(chan struct{})
	go func() {
		<-a
		<-b
		r.mu.Lock()
		if r.tail[run] == both {
			delete(r.tail, run)
		}
		r.mu.Unlock()
		close(both)
	}()
	return both
}

// unseen answers a repeat that carries no operation, about a call the
// runner holds no answer for: one at or before the run's last position
// may have run before the journal dropped it; any other never arrived,
// and its position becomes the run's last, so the call itself, still on
// its way on a dead connection, is refused if it arrives. Nothing is
// written: after a restart no such call can arrive. Called with mu held.
func (r *Runner) unseen(req *hostpb.CallRequest) *hostpb.CallReply {
	last := r.last[r.lane(req)]
	if req.GetRunId() != "" && !last.before(position{req.GetGeneration(), req.GetSeq()}) {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: StatusInterrupted,
			Error: fmt.Sprintf("the host has no record of op %s any more; it may have run", req.GetOpId())}
	}
	if req.GetRunId() != "" {
		r.advance(req)
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: StatusRefused, Error: neverReceived + req.GetOpId()}
}

// admit refuses a call the runner cannot take. Called with mu held.
func (r *Runner) admit(req *hostpb.CallRequest) error {
	switch {
	case r.broken != nil:
		return r.broken
	case req.GetOpId() == "" || req.GetRunId() == "":
		return errors.New("hostcall: a call names its op_id and run_id")
	case !ops[req.GetOp()]:
		return fmt.Errorf("hostcall: no operation %q", req.GetOp())
	case req.GetGeneration() < 1 || req.GetSeq() < 1:
		return fmt.Errorf("hostcall: generation %d sequence %d: both start at 1", req.GetGeneration(), req.GetSeq())
	}
	last := r.last[r.lane(req)]
	if !last.before(position{req.GetGeneration(), req.GetSeq()}) {
		return fmt.Errorf("generation %d sequence %d is not after %d/%d", req.GetGeneration(), req.GetSeq(), last.generation, last.seq)
	}
	if top := r.top[req.GetRunId()]; makes(req) && req.GetGeneration() < top {
		return fmt.Errorf("generation %d is below %d, which this machine was already asked to make", req.GetGeneration(), top)
	}
	return nil
}

// Close closes the journal. Calls after it are refused.
func (r *Runner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken == nil {
		r.broken = errors.New("hostcall: the host agent is stopping")
	}
	if err := r.journal.Close(); err != nil {
		return fmt.Errorf("hostcall: close the journal: %w", err)
	}
	return nil
}
