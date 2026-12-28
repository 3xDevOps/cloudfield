package workerlifecycle

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

// ledger is the calls of records with the store's rules for them: a call
// keeps the state it was answered with, and a generation whose last call
// has no answer, or was answered as interrupted, takes only that op again.
type ledger struct {
	*records
	kept []ledgerCall
}

type ledgerCall struct {
	store.WorkerCall
	state string
}

func (l *ledger) NextWorkerCall(_ context.Context, _ domain.RunID, _, after int64, op string, _ time.Time) (store.WorkerCall, error) {
	seq := max(after, 3)
	if n := len(l.kept); n > 0 {
		last := l.kept[n-1]
		switch {
		case last.state == store.HostOpSent && last.Op == op:
			return last.WorkerCall, nil
		case last.state == store.HostOpSent, last.state == store.HostOpInterrupted && last.Op != op:
			return store.WorkerCall{}, store.ErrConflict
		}
		seq = max(seq, last.Seq)
	}
	c := store.WorkerCall{ID: fmt.Sprintf("call-%d", len(l.kept)), Seq: seq + 1, Op: op}
	l.kept = append(l.kept, ledgerCall{c, store.HostOpSent})
	return c, nil
}

func (l *ledger) AnswerWorkerCall(_ context.Context, id, state, _ string, _ time.Time) error {
	for i, c := range l.kept {
		if c.ID == id && c.state == store.HostOpSent {
			l.kept[i].state = state
			return nil
		}
	}
	return store.ErrConflict
}

func (l *ledger) WorkerCallOpen(context.Context, domain.RunID, int64) (bool, error) {
	n := len(l.kept)
	return n > 0 && (l.kept[n-1].state == store.HostOpSent || l.kept[n-1].state == store.HostOpInterrupted), nil
}

func (l *ledger) LastWorkerCall(context.Context, domain.RunID, int64) (int64, error) {
	if n := len(l.kept); n > 0 {
		return l.kept[n-1].Seq, nil
	}
	return 0, nil
}

func (r *records) LastWorkerCall(context.Context, domain.RunID, int64) (int64, error) {
	return int64(len(r.calls)) + 3, nil
}

// states is each call's number, op and state, in order.
func (l *ledger) states() string {
	var out string
	for _, c := range l.kept {
		out += fmt.Sprintf("%d %s %s; ", c.Seq, c.Op, c.state)
	}
	return out
}

// restarted is a worker that keeps its answer to each call by the call's
// ID, as its record of calls does. It stopped during the first interrupts
// calls it took: each is answered as interrupted for ever. A call that is
// not numbered after the last it took is refused.
type restarted struct {
	*worker
	interrupts int
	answers    map[string]string
	last       int64
	// ran is the op of each call it carried out.
	ran []string
}

func (w *restarted) Call(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	w.calls = append(w.calls, req)
	if w.held {
		return nil, errHeld
	}
	status, seen := w.answers[req.GetOpId()]
	switch {
	case seen:
	case req.GetSeq() <= w.last:
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "this machine refused the call"}, nil
	case w.interrupts > 0:
		w.interrupts--
		status = hostcall.StatusInterrupted
	default:
		status = hostcall.StatusDone
		w.ran = append(w.ran, req.GetOp())
	}
	w.answers[req.GetOpId()], w.last = status, req.GetSeq()
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: status, Repeat: seen}, nil
}

// afterRestart is a fixture whose session is placed at generation 1 on
// worker-a, which stopped during the first interrupts calls it took.
func afterRestart(t *testing.T, interrupts int) (*fixture, *ledger, *restarted) {
	t.Helper()
	f := newFixture(t)
	f.records.placements[testRun] = store.WorkerPlacement{State: store.WorkerPlaced, Worker: "worker-a", Generation: 1}
	f.placer.reservation, f.placer.reserved = selected(1), true
	f.placer.reservation.Boot = workerplacement.Call{ID: "boot", Seq: 3, State: hostcall.StatusDone}
	l := &ledger{records: f.records}
	w := &restarted{worker: f.workers["worker-a"], interrupts: interrupts, answers: map[string]string{}, last: 3}
	f.life.cfg.Records = l
	f.life.cfg.Reach = func(context.Context, string) (Worker, bool, error) { return w, false, nil }
	return f, l, w
}

// A worker that stopped during a call answers that call as interrupted
// for ever. The call is recorded as that, and the same op is sent as a new
// call under the next number, whose answer says what the sandbox became.
// The calls after it are numbered on.
func TestACallTheWorkerStoppedDuringIsSentAgainUnderTheNextNumber(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"pause", "resume", "stop", "boot"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			f, l, w := afterRestart(t, 1)
			// A worker that restarted holds the team until it is thawed.
			w.held = true
			h := Hosts{Life: f.life}
			reply, err := h.Call(t.Context(), "worker-a", &hostpb.CallRequest{OpId: "op", RunId: string(testRun), Generation: 1, Op: op})
			// A pause and a stop go on to their point, which this test has not.
			if (op == "resume" || op == "boot") && (err != nil || reply.GetStatus() != hostcall.StatusDone) {
				t.Fatalf("%s after the worker stopped during it = %v, %v; want it done", op, reply, err)
			}
			if got, want := l.states(), fmt.Sprintf("4 %s interrupted; 5 %s done; ", op, op); got != want {
				t.Fatalf("the calls recorded are %q; want %q", got, want)
			}
			if len(w.calls) != 3 || w.calls[0].GetOpId() != w.calls[1].GetOpId() || w.calls[1].GetOpId() == w.calls[2].GetOpId() ||
				w.calls[2].GetSeq() != 5 || w.calls[2].GetOp() != op || w.calls[2].GetGeneration() != 1 || len(w.ran) != 1 || w.thaws != 1 {
				t.Fatalf("the worker took %v and carried out %v; want the held call, the same call interrupted, then a new one numbered 5", w.calls, w.ran)
			}
			if open, _ := l.WorkerCallOpen(t.Context(), testRun, 1); open {
				t.Fatal("a call is still open after the worker answered the op as done")
			}
			if err = f.life.Resume(t.Context(), testRun); err != nil || l.kept[len(l.kept)-1] != (ledgerCall{store.WorkerCall{ID: "call-2", Seq: 6, Op: "resume"}, store.HostOpDone}) {
				t.Fatalf("the next call: %v, recorded %q; want a resume numbered 6, done", err, l.states())
			}
		})
	}
}

// A worker that stopped again during the op sent anew leaves what the
// sandbox became unknown: the generation stays open, takes no other op
// and no release, and the same op asked again is numbered on.
func TestACallInterruptedTwiceLeavesTheGenerationOpen(t *testing.T) {
	t.Parallel()
	f, l, w := afterRestart(t, 2)
	if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Resume on a worker that stopped twice: %v; want ErrUnsettled", err)
	}
	if got := l.states(); got != "4 resume interrupted; 5 resume interrupted; " || len(w.calls) != 2 || len(w.ran) != 0 {
		t.Fatalf("the calls recorded are %q, and the worker took %v; want two interrupted resumes", got, w.calls)
	}
	if open, err := l.WorkerCallOpen(t.Context(), testRun, 1); err != nil || !open {
		t.Fatalf("WorkerCallOpen = %v, %v; want the generation open", open, err)
	}
	if _, err := f.life.Pause(t.Context(), testRun); !errors.Is(err, store.ErrConflict) || len(w.calls) != 2 {
		t.Fatalf("another op while what the resume became is unknown: %v, calls %v; want ErrConflict and nothing sent", err, w.calls)
	}
	if err := f.life.Resume(t.Context(), testRun); err != nil {
		t.Fatal(err)
	}
	if got := l.states(); got != "4 resume interrupted; 5 resume interrupted; 6 resume done; " || len(w.ran) != 1 {
		t.Fatalf("the calls recorded are %q, carried out %v; want the resume done as call 6", got, w.ran)
	}
}

// An answer that does not say the worker stopped is as before: a call
// with no answer or still running is the same call again, and one that
// was refused or failed is not sent again.
func TestOnlyAnInterruptedCallIsSentAnew(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]struct {
		err   error
		state string
	}{
		hostcall.StatusRunning: {ErrUnsettled, store.HostOpSent},
		hostcall.StatusRefused: {ErrRefused, store.HostOpRefused},
		hostcall.StatusFailed:  {ErrRefused, store.HostOpFailed},
		"":                     {ErrUnsettled, store.HostOpSent},
	} {
		f, l, _ := afterRestart(t, 0)
		w := f.workers["worker-a"]
		w.status = status
		f.life.cfg.Reach = func(context.Context, string) (Worker, bool, error) { return w, false, nil }
		for range 2 {
			if err := f.life.Resume(t.Context(), testRun); !errors.Is(err, want.err) {
				t.Fatalf("Resume answered %q: %v; want %v", status, err, want.err)
			}
		}
		if l.kept[0].state != want.state || len(w.calls) != 2 || (w.calls[0].GetOpId() == w.calls[1].GetOpId()) != (want.state == store.HostOpSent) {
			t.Fatalf("answered %q: recorded %q, sent %v", status, l.states(), w.calls)
		}
	}
}

// The calls on a sandbox are numbered after its first boot, which is
// numbered past 3 once its worker refused one: no number is sent twice.
func TestCallsAreNumberedAfterAFirstBootThatWasNumberedAnew(t *testing.T) {
	t.Parallel()
	f, l, w := afterRestart(t, 0)
	f.placer.reservation.Boot.Seq, w.last = 6, 6
	for range 2 {
		if err := f.life.Resume(t.Context(), testRun); err != nil {
			t.Fatal(err)
		}
	}
	if got := l.states(); got != "7 resume done; 8 resume done; " {
		t.Fatalf("the calls recorded are %q; want resumes numbered 7 and 8", got)
	}
}

// A first boot its worker refused is numbered anew after the calls made
// on the sandbox since, once each has an answer that says what it did.
// While one has none, or was interrupted, no number is given.
func TestTheNumbersOfCallsAreGivenOnlyOnceEachIsAnswered(t *testing.T) {
	t.Parallel()
	f, l, w := afterRestart(t, 0)
	called := Called(l)
	scope := f.life.cfg.Scope
	if last, err := called(t.Context(), scope, string(testRun), 1); err != nil || last != 0 {
		t.Fatalf("the numbers of a generation with no call = %d, %v; want 0", last, err)
	}
	w.held, w.thawErr = true, errors.New("the link ended")
	if _, err := f.life.Stop(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Stop with no answer: %v; want ErrUnsettled", err)
	}
	if last, err := called(t.Context(), scope, string(testRun), 1); err == nil {
		t.Fatalf("the numbers while a stop has no answer = %d; want an error", last)
	}
	// The worker stopped during the stop, twice: still not known.
	w.thawErr, w.interrupts = nil, 2
	if _, err := f.life.Stop(t.Context(), testRun); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Stop on a worker that stopped twice: %v; want ErrUnsettled", err)
	}
	if last, err := called(t.Context(), scope, string(testRun), 1); err == nil {
		t.Fatalf("the numbers after an interrupted stop = %d; want an error", last)
	}
	_, _ = f.life.Stop(t.Context(), testRun)
	if last, err := called(t.Context(), scope, string(testRun), 1); err != nil || last != 6 || l.states() != "4 stop interrupted; 5 stop interrupted; 6 stop done; " {
		t.Fatalf("the numbers once the stop was done = %d, %v, of %q; want 6", last, err, l.states())
	}
}
