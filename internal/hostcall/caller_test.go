package hostcall

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// link is a HostClient that reaches a Runner in this process. drop loses
// the next request before the host sees it; lose loses the next answer
// after the host ran the call.
type link struct {
	hostpb.HostClient
	runner     *Runner
	drop, lose bool
	seen       func(*hostpb.CallRequest)
}

func (l *link) Call(ctx context.Context, req *hostpb.CallRequest, _ ...grpc.CallOption) (*hostpb.CallReply, error) {
	if l.seen != nil {
		l.seen(req)
	}
	cut := status.Error(codes.Unavailable, "the link closed")
	if l.drop {
		l.drop = false
		return nil, cut
	}
	reply := l.runner.Call(ctx, req)
	if l.lose {
		l.lose = false
		return nil, cut
	}
	return reply, nil
}

func setup(t *testing.T) (*store.DB, domain.HostID, *link) {
	t.Helper()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	now := time.Now()
	if err = db.SetHostJoinCode(ctx, "hash", now.Add(time.Hour), 1, ""); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{Name: "rack-2", PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAm9hT6p2y1yZ8L1J0lJ4b0aWq8d8iVt3fL6m1o3s9Qx"}
	if err = db.JoinHost(ctx, "hash", h, now); err != nil {
		t.Fatal(err)
	}
	return db, h.ID, &link{runner: openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), done, now)}
}

func states(t *testing.T, db *store.DB, host domain.HostID) []string {
	t.Helper()
	open, err := db.OpenHostOps(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, op := range open {
		out = append(out, op.Op+"/"+op.State)
	}
	return out
}

func TestCallIsRecordedBeforeItLeaves(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	l.seen = func(req *hostpb.CallRequest) {
		if got := states(t, db, host); !slices.Equal(got, []string{"create/sent"}) {
			t.Errorf("records when the call left = %v; want it sent", got)
		}
		if req.GetSeq() != 1 || req.GetOpId() == "" {
			t.Errorf("the call left as %v; want an op id and seq 1", req)
		}
	}
	c := NewCaller(db)
	req := &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "create", Spec: &hostpb.HostSpec{Image: "ubuntu"}}
	reply, err := c.Call(ctx, host, l, req)
	if err != nil || reply.GetStatus() != StatusDone || reply.GetOpId() == "" || req.GetOpId() != "" {
		t.Fatalf("Call = %v, %v, request now %v; want done with an op id, the request left as it was", reply, err, req)
	}
	if got := states(t, db, host); len(got) != 0 {
		t.Fatalf("open records after the answer = %v; want none", got)
	}
}

func TestUnansweredCallGoesAgainWhole(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	c := NewCaller(db)
	for _, lost := range []string{"request", "answer"} {
		l.drop, l.lose = lost == "request", lost == "answer"
		run := "run-" + lost
		req := &hostpb.CallRequest{RunId: run, Generation: 1, Op: "create", Spec: &hostpb.HostSpec{Image: "ubuntu"}}
		if _, err := c.Call(ctx, host, l, req); !errors.Is(err, ErrUnknown) {
			t.Fatalf("lost %s: Call = %v; want ErrUnknown", lost, err)
		}
		open, err := db.OpenHostOps(ctx, host)
		if err != nil || len(open) != 1 || open[0].State != store.HostOpUnknown {
			t.Fatalf("lost %s: open records = %v, %v; want one unknown", lost, states(t, db, host), err)
		}
		var spec *hostpb.HostSpec
		l.seen = func(req *hostpb.CallRequest) { spec = req.GetSpec() }
		reply, err := c.Resend(ctx, l, open[0])
		l.seen = nil
		if err != nil || reply.GetStatus() != StatusDone || reply.GetRepeat() != (lost == "answer") || spec.GetImage() != "ubuntu" {
			t.Fatalf("lost %s: Resend = %v, %v, spec %v; want done, sent whole", lost, reply, err, spec)
		}
		if got := states(t, db, host); len(got) != 0 {
			t.Fatalf("lost %s: open records after the resend = %v; want none", lost, got)
		}
	}
}

// After this server restarts it has only the record: it asks by op_id,
// and the host answers from its journal or says it never got the call.
func TestResendAfterRestartAsksByID(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	before := NewCaller(db)
	l.lose = true
	if _, err := before.Call(ctx, host, l, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "boot"}); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	l.drop = true
	if _, err := before.Call(ctx, host, l, &hostpb.CallRequest{RunId: "run-b", Generation: 1, Op: "create"}); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	after := NewCaller(db)
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 2 {
		t.Fatalf("open records = %v, %v; want two", states(t, db, host), err)
	}
	ran, err := after.Resend(ctx, l, open[0])
	if err != nil || ran.GetStatus() != StatusDone || !ran.GetRepeat() {
		t.Fatalf("Resend of a call the host ran = %v, %v; want its answer", ran, err)
	}
	never, err := after.Resend(ctx, l, open[1])
	if err != nil || !NeverReceived(never) {
		t.Fatalf("Resend of a call the host never got = %v, %v; want never received", never, err)
	}
	if got := states(t, db, host); len(got) != 0 {
		t.Fatalf("open records after both = %v; want none", got)
	}
	next, err := after.Call(ctx, host, l, &hostpb.CallRequest{RunId: "run-b", Generation: 1, Op: "create"})
	if err != nil || next.GetStatus() != StatusDone {
		t.Fatalf("the create sent again with a new seq = %v, %v; want done", next, err)
	}
}

func TestAfterAnInterruptedCall(t *testing.T) {
	t.Parallel()
	saved := &hostpb.VMState{Saved: true, Snapshot: true}
	for _, tc := range []struct {
		op   string
		vm   *hostpb.VMState
		want []string
		err  error
	}{
		{"create", nil, []string{"destroy", "admit", "create"}, nil},
		{"boot", &hostpb.VMState{}, []string{"boot"}, nil},
		{"save", saved, nil, nil},
		{"save", &hostpb.VMState{Saved: true}, []string{"save"}, nil},
		{"restore", saved, []string{"restore"}, nil},
		{"restore", &hostpb.VMState{Exited: true}, nil, ErrRestoreLost},
		{"stop", nil, []string{"stop"}, nil},
		{"destroy", nil, []string{"destroy"}, nil},
		{"end", nil, []string{"end"}, nil},
	} {
		got, err := After(tc.op, tc.vm)
		if !slices.Equal(got, tc.want) || !errors.Is(err, tc.err) {
			t.Errorf("After(%s, %v) = %v, %v; want %v, %v", tc.op, tc.vm, got, err, tc.want, tc.err)
		}
	}
}

// prunes is a HostOpStore that only counts calls.
type prunes struct {
	store.HostOpStore
	calls atomic.Int32
}

func (p *prunes) PruneHostOps(context.Context, time.Time) (int64, error) {
	p.calls.Add(1)
	return 0, nil
}

// With no host, Prune makes one store call, at start, and nothing else:
// any other method of the embedded nil store would panic.
func TestPruneOnAServerWithNoHost(t *testing.T) {
	t.Parallel()
	p := &prunes{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := NewCaller(p).Prune(ctx); err != nil {
		t.Fatalf("Prune = %v", err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Fatalf("Prune called the store %d times in its first day, want once", n)
	}
}

// Reusing one request for a second call leaves the first one's resend
// alone.
func TestReusedRequestKeepsEachCallApart(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	c := NewCaller(db)
	req := &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "boot"}
	l.drop = true
	if _, err := c.Call(ctx, host, l, req); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	req.Op = "stop"
	if _, err := c.Call(ctx, host, l, req); err != nil {
		t.Fatal(err)
	}
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 || open[0].Op != "boot" {
		t.Fatalf("open records = %v, %v; want the boot", states(t, db, host), err)
	}
	var sent *hostpb.CallRequest
	l.seen = func(q *hostpb.CallRequest) { sent = q }
	if _, err = c.Resend(ctx, l, open[0]); err != nil {
		t.Fatal(err)
	}
	if sent.GetOp() != "boot" || sent.GetOpId() != open[0].ID || sent.GetSeq() != 1 {
		t.Fatalf("resent %v; want the boot as first sent", sent)
	}
}

// A call on its way cannot be resent; once its link failed, it can.
func TestResendRefusedWhileOnItsWay(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	cut, arrived := make(chan struct{}), make(chan struct{})
	l.drop = true
	l.seen = func(*hostpb.CallRequest) {
		close(arrived)
		<-cut
	}
	c := NewCaller(db)
	failed := make(chan error)
	go func() {
		_, err := c.Call(ctx, host, l, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "create"})
		failed <- err
	}()
	<-arrived
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open records = %v, %v", states(t, db, host), err)
	}
	fresh := &link{runner: l.runner}
	if _, err = c.Resend(ctx, fresh, open[0]); !errors.Is(err, ErrOnItsWay) {
		t.Fatalf("Resend while the call is on its way = %v; want ErrOnItsWay", err)
	}
	close(cut)
	if err = <-failed; !errors.Is(err, ErrUnknown) {
		t.Fatalf("the call = %v; want ErrUnknown", err)
	}
	if reply, err := c.Resend(ctx, fresh, open[0]); err != nil || reply.GetStatus() != StatusDone {
		t.Fatalf("Resend once the link failed = %v, %v; want done", reply, err)
	}
}

// verbose is a host that answers every call with a long error.
type verbose struct{ hostpb.HostClient }

func (verbose) Call(context.Context, *hostpb.CallRequest, ...grpc.CallOption) (*hostpb.CallReply, error) {
	return &hostpb.CallReply{Status: StatusFailed, Error: strings.Repeat("é", 4096)}, nil
}

// A host cannot make this server keep more than maxErrorText of its text.
func TestHostErrorTextIsCut(t *testing.T) {
	t.Parallel()
	db, host, _ := setup(t)
	ctx := context.Background()
	rec := &recorded{DB: db}
	reply, err := NewCaller(rec).Call(ctx, host, verbose{}, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "boot"})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("é", maxErrorText/2) + "...(7168 more bytes)"
	if reply.GetError() != want || rec.text != want {
		t.Fatalf("answer's error %d bytes, stored %d bytes; want both %d", len(reply.GetError()), len(rec.text), len(want))
	}
	odd, err := NewCaller(rec).Call(ctx, host, oddStatus{}, &hostpb.CallRequest{RunId: "run-b", Generation: 1, Op: "boot"})
	if err != nil || odd.GetStatus() != StatusFailed || odd.GetError() != rec.text {
		t.Fatalf("answer with an unknown status = %v, %v; want failed, as recorded", odd.GetStatus(), err)
	}
	if !strings.HasSuffix(rec.text, "more bytes)") || len(rec.text) > maxErrorText+32 {
		t.Fatalf("stored %d bytes for an unknown status; want at most %d and the cut counted", len(rec.text), maxErrorText+32)
	}
	if got := clip(strings.Repeat("a", maxErrorText-1) + "é"); got != strings.Repeat("a", maxErrorText-1)+"...(2 more bytes)" {
		t.Fatalf("cut through a character = %q", got[maxErrorText-8:])
	}
}

type oddStatus struct{ hostpb.HostClient }

func (oddStatus) Call(context.Context, *hostpb.CallRequest, ...grpc.CallOption) (*hostpb.CallReply, error) {
	return &hostpb.CallReply{Status: strings.Repeat("x", 4096)}, nil
}

// recorded keeps the last error text written to the store.
type recorded struct {
	*store.DB
	text string
}

func (r *recorded) AnswerHostOp(ctx context.Context, id, state, errText string, at time.Time) error {
	r.text = errText
	return r.DB.AnswerHostOp(ctx, id, state, errText, at)
}

// A resend that raced the call's own answer finds the record answered
// and keeps nothing of the call.
func TestResendAfterTheAnswerKeepsNothing(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	c := NewCaller(db)
	seen := &seenRequest{HostClient: l}
	if _, err := c.Call(ctx, host, seen, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "boot"}); err != nil {
		t.Fatal(err)
	}
	q := seen.req
	op := &store.HostOp{ID: q.GetOpId(), HostID: host, RunID: domain.RunID(q.GetRunId()), Generation: q.GetGeneration(), Seq: q.GetSeq(), Op: q.GetOp()}
	if _, err := c.Resend(ctx, l, op); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("resend of an answered call = %v; want the conflict", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) != 0 {
		t.Fatalf("requests held after the resend: %d; want none", len(c.requests))
	}
}

type seenRequest struct {
	hostpb.HostClient
	req *hostpb.CallRequest
}

func (s *seenRequest) Call(ctx context.Context, q *hostpb.CallRequest, opts ...grpc.CallOption) (*hostpb.CallReply, error) {
	s.req = q
	return s.HostClient.Call(ctx, q, opts...)
}
