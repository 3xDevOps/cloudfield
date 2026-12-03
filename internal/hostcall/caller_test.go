package hostcall

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	db, err := store.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	now := time.Now()
	if err = db.SetHostJoinCode(ctx, "hash", now.Add(time.Hour), 1); err != nil {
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

// A resend while the call itself is still on its way sends the whole
// request, and the one answer is recorded once.
func TestResendRacingTheCall(t *testing.T) {
	t.Parallel()
	db, host, l := setup(t)
	ctx := context.Background()
	release, arrived := make(chan struct{}), make(chan *hostpb.CallRequest, 2)
	l.seen = func(q *hostpb.CallRequest) {
		arrived <- q
		<-release
	}
	c := NewCaller(db)
	first := make(chan error)
	go func() {
		_, err := c.Call(ctx, host, l, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "create", Spec: &hostpb.HostSpec{Image: "ubuntu"}})
		first <- err
	}()
	<-arrived
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open records = %v, %v", states(t, db, host), err)
	}
	resent := make(chan error)
	go func() {
		reply, err := c.Resend(ctx, l, open[0])
		if err == nil && reply.GetStatus() != StatusDone {
			err = errors.New("status " + reply.GetStatus())
		}
		resent <- err
	}()
	if q := <-arrived; q.GetSpec().GetImage() != "ubuntu" {
		t.Fatalf("the resend carried %v; want the whole request", q)
	}
	close(release)
	if err = <-first; err != nil {
		t.Fatalf("Call = %v", err)
	}
	if err = <-resent; err != nil {
		t.Fatalf("Resend = %v; want done", err)
	}
	if got := states(t, db, host); len(got) != 0 {
		t.Fatalf("open records = %v; want none", got)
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

// The call fails late on the old link after a resend on the new one got
// its answer: the call returns that answer, not ErrUnknown.
func TestLateFailureAfterAResendAnswered(t *testing.T) {
	t.Parallel()
	db, host, old := setup(t)
	ctx := context.Background()
	release, arrived := make(chan struct{}), make(chan struct{})
	old.drop = true
	old.seen = func(*hostpb.CallRequest) {
		close(arrived)
		<-release
	}
	fresh := &link{runner: old.runner}
	c := NewCaller(db)
	type result struct {
		reply *hostpb.CallReply
		err   error
	}
	first := make(chan result)
	go func() {
		reply, err := c.Call(ctx, host, old, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "create"})
		first <- result{reply, err}
	}()
	<-arrived
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open records = %v, %v", states(t, db, host), err)
	}
	if reply, err := c.Resend(ctx, fresh, open[0]); err != nil || reply.GetStatus() != StatusDone {
		t.Fatalf("Resend on the new link = %v, %v; want done", reply, err)
	}
	close(release)
	if got := <-first; got.err != nil || got.reply.GetStatus() != StatusDone {
		t.Fatalf("the call after its link failed late = %v, %v; want the resend's answer", got.reply, got.err)
	}
	if got := states(t, db, host); len(got) != 0 {
		t.Fatalf("open records = %v; want none", got)
	}
}

// holdDone holds each write of a done answer until release is closed.
type holdDone struct {
	*store.DB
	writing chan struct{}
	release chan struct{}
}

func (h *holdDone) AnswerHostOp(ctx context.Context, id, state, errText string, at time.Time) error {
	if state == store.HostOpDone {
		h.writing <- struct{}{}
		<-h.release
	}
	return h.DB.AnswerHostOp(ctx, id, state, errText, at)
}

// The old link fails while a resend's answer is being written: the call
// waits for that resend and returns its answer.
func TestLateFailureDuringTheResendsWrite(t *testing.T) {
	t.Parallel()
	db, host, old := setup(t)
	ctx := context.Background()
	held := &holdDone{DB: db, writing: make(chan struct{}, 1), release: make(chan struct{})}
	cut, arrived := make(chan struct{}), make(chan struct{})
	old.drop = true
	old.seen = func(*hostpb.CallRequest) {
		close(arrived)
		<-cut
	}
	c := NewCaller(held)
	type result struct {
		reply *hostpb.CallReply
		err   error
	}
	first := make(chan result)
	go func() {
		reply, err := c.Call(ctx, host, old, &hostpb.CallRequest{RunId: "run-a", Generation: 1, Op: "create"})
		first <- result{reply, err}
	}()
	<-arrived
	open, err := db.OpenHostOps(ctx, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open records = %v, %v", states(t, db, host), err)
	}
	resent := make(chan error)
	go func() {
		_, err := c.Resend(ctx, &link{runner: old.runner}, open[0])
		resent <- err
	}()
	<-held.writing
	close(cut)
	select {
	case got := <-first:
		t.Fatalf("the call returned %v, %v while the resend's answer was being written", got.reply, got.err)
	case <-time.After(50 * time.Millisecond):
	}
	close(held.release)
	if err = <-resent; err != nil {
		t.Fatalf("Resend = %v", err)
	}
	if got := <-first; got.err != nil || got.reply.GetStatus() != StatusDone {
		t.Fatalf("the call = %v, %v; want the resend's answer", got.reply, got.err)
	}
	if got := states(t, db, host); len(got) != 0 {
		t.Fatalf("open records = %v; want none", got)
	}
}
