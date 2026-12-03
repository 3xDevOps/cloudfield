package hostcall

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
)

func req(id, run string, generation, seq int64, op string) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: run, Generation: generation, Seq: seq, Op: op}
}

func openRunner(t *testing.T, path string, do Do, now time.Time) *Runner {
	t.Helper()
	r, err := Open(path, do, now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func done(context.Context, *hostpb.CallRequest) *hostpb.CallReply {
	return &hostpb.CallReply{Status: StatusDone, State: &hostpb.VMState{Booted: true}}
}

func TestCallRunsOnceAndRepeatsItsAnswer(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	r := openRunner(t, filepath.Join(t.TempDir(), "host", "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		runs.Add(1)
		return &hostpb.CallReply{OpId: "ignored", Status: StatusFailed, Error: "vm runtime: no room"}
	}, time.Now())
	ctx := context.Background()
	first := r.Call(ctx, req("op-1", "run-a", 1, 1, "create"))
	if first.GetOpId() != "op-1" || first.GetStatus() != StatusFailed || first.GetError() != "vm runtime: no room" || first.GetRepeat() {
		t.Fatalf("first answer = %v", first)
	}
	again := r.Call(ctx, req("op-1", "run-a", 1, 1, "create"))
	if again.GetStatus() != StatusFailed || again.GetError() != first.GetError() || !again.GetRepeat() {
		t.Fatalf("repeat = %v; want the first answer with repeat", again)
	}
	if runs.Load() != 1 {
		t.Fatalf("the call ran %d times, want once", runs.Load())
	}
}

func TestRepeatWaitsForARunningCall(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	started := make(chan struct{})
	r := openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		close(started)
		<-release
		if ctx.Err() != nil {
			return &hostpb.CallReply{Status: StatusFailed, Error: "canceled with the caller"}
		}
		return done(ctx, q)
	}, time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	answered := make(chan *hostpb.CallReply)
	go func() { answered <- r.Call(ctx, req("op-1", "run-a", 1, 1, "boot")) }()
	<-started
	cancel()
	short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if got := r.Call(short, req("op-1", "run-a", 1, 1, "boot")); got.GetStatus() != StatusRunning || got.GetOpId() != "op-1" {
		t.Fatalf("repeat while running = %v; want running", got)
	}
	waiting := make(chan *hostpb.CallReply)
	go func() { waiting <- r.Call(context.Background(), req("op-1", "run-a", 1, 1, "boot")) }()
	close(release)
	if got := <-answered; got.GetStatus() != StatusDone {
		t.Fatalf("the call = %v; want done although its caller went", got)
	}
	if got := <-waiting; got.GetStatus() != StatusDone || !got.GetRepeat() {
		t.Fatalf("the waiting repeat = %v; want done with repeat", got)
	}
}

func TestCallMustBeAfterTheRunsLast(t *testing.T) {
	t.Parallel()
	r := openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), done, time.Now())
	ctx := context.Background()
	for _, q := range []*hostpb.CallRequest{
		req("op-1", "run-a", 2, 1, "create"), req("op-2", "run-a", 2, 3, "boot"), req("op-3", "run-b", 1, 1, "create"),
	} {
		if got := r.Call(ctx, q); got.GetStatus() != StatusDone {
			t.Fatalf("%s = %v; want done", q.GetOpId(), got)
		}
	}
	for q, want := range map[*hostpb.CallRequest]string{
		req("op-4", "run-a", 2, 3, "save"):    "generation 2 sequence 3 is not after 2/3",
		req("op-5", "run-a", 2, 2, "save"):    "generation 2 sequence 2 is not after 2/3",
		req("op-6", "run-a", 1, 9, "destroy"): "generation 1 sequence 9 is not after 2/3",
		req("op-7", "run-a", 3, 0, "create"):  "generation 3 sequence 0: both start at 1",
		req("op-8", "run-a", 3, 1, "reboot"):  `hostcall: no operation "reboot"`,
		req("", "run-a", 3, 1, "create"):      "hostcall: a call names its op_id and run_id",
		req("op-9", "", 3, 1, "create"):       "hostcall: a call names its op_id and run_id",
	} {
		got := r.Call(ctx, q)
		if got.GetStatus() != StatusRefused || !strings.Contains(got.GetError(), want) {
			t.Errorf("%v = %v; want refused with %q", q, got, want)
		}
	}
	if got := r.Call(ctx, req("op-10", "run-a", 3, 1, "create")); got.GetStatus() != StatusDone {
		t.Errorf("the next generation's first call = %v; want done", got)
	}
}

// A call the agent died in is answered interrupted after a restart, and
// the run's position survives; a line the crash cut short never began.
func TestRestartAnswersAnUnfinishedCallInterrupted(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	release := make(chan struct{})
	started := make(chan struct{})
	var runs atomic.Int32
	blocking := func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		runs.Add(1)
		if q.GetOpId() == "op-2" {
			close(started)
			<-release
		}
		return done(ctx, q)
	}
	dead, err := Open(path, blocking, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer close(release)
	ctx := context.Background()
	dead.Call(ctx, req("op-1", "run-a", 1, 1, "create"))
	go dead.Call(ctx, req("op-2", "run-a", 1, 2, "boot"))
	<-started
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(`{"at":"2026-12-03T00:00:00Z","phase":"begin","call":{"opId":"op-3"`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	r := openRunner(t, path, blocking, time.Now())
	if got := r.Call(ctx, req("op-2", "run-a", 1, 2, "boot")); got.GetStatus() != StatusInterrupted ||
		got.GetError() != "the host agent stopped during this call" || !got.GetRepeat() {
		t.Fatalf("repeat of the unfinished call = %v; want interrupted", got)
	}
	if got := r.Call(ctx, req("op-1", "run-a", 1, 1, "create")); got.GetStatus() != StatusDone || !got.GetRepeat() || got.GetState() != nil {
		t.Fatalf("repeat of the finished call = %v; want its answer, with no state after a restart", got)
	}
	if got := r.Call(ctx, req("op-3", "run-a", 1, 2, "boot")); got.GetStatus() != StatusRefused {
		t.Fatalf("a call at the unfinished call's position = %v; want refused", got)
	}
	if got := r.Call(ctx, req("op-3", "run-a", 1, 3, "boot")); got.GetStatus() != StatusDone || got.GetRepeat() {
		t.Fatalf("the cut-short call, sent again = %v; want it run", got)
	}
	if runs.Load() != 3 {
		t.Fatalf("calls ran %d times, want 3", runs.Load())
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}
}

// At start the journal keeps a day of calls and the last of every run.
func TestRestartKeepsADayAndEachRunsLast(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	start := time.Now()
	r, err := Open(path, done, start)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []*hostpb.CallRequest{
		req("op-1", "run-a", 1, 1, "create"), req("op-2", "run-a", 1, 2, "boot"), req("op-3", "run-b", 1, 1, "create"),
	} {
		r.Call(ctx, q)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	r = openRunner(t, path, done, start.Add(25*time.Hour))
	if got := r.Call(ctx, req("op-1", "run-a", 1, 1, "create")); got.GetStatus() != StatusRefused {
		t.Errorf("a call dropped after a day, sent again = %v; want refused by position", got)
	}
	for _, id := range []string{"op-2", "op-3"} {
		if got := r.Call(ctx, &hostpb.CallRequest{OpId: id}); !got.GetRepeat() || got.GetStatus() != StatusDone {
			t.Errorf("%s, the last of its run = %v; want its answer kept", id, got)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n != 4 {
		t.Errorf("the journal has %d lines after compaction, want 4:\n%s", n, data)
	}
}

func TestJournalHoldsNoEnvironment(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	r := openRunner(t, path, func(context.Context, *hostpb.CallRequest) *hostpb.CallReply {
		return &hostpb.CallReply{Status: StatusDone, State: &hostpb.VMState{Env: []string{"ANTHROPIC_API_KEY=not-a-real-value"}}}
	}, time.Now())
	q := req("op-1", "run-a", 1, 1, "create")
	q.Spec = &hostpb.HostSpec{Env: []string{"ANTHROPIC_API_KEY=not-a-real-value"}, SecretEnv: []string{"ANTHROPIC_API_KEY"}}
	if got := r.Call(context.Background(), q); len(got.GetState().GetEnv()) != 1 {
		t.Fatalf("answer = %v; want the VM's environment in it", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "not-a-real-value") || !strings.Contains(string(data), "op-1") {
		t.Fatalf("journal = %s; want the call without its spec and the answer without the environment", data)
	}
	if q.GetSpec() == nil {
		t.Fatal("writing the journal changed the caller's request")
	}
}

func TestClosedRunnerRefuses(t *testing.T) {
	t.Parallel()
	r, err := Open(filepath.Join(t.TempDir(), "journal.jsonl"), done, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	if got := r.Call(context.Background(), req("op-1", "run-a", 1, 1, "create")); got.GetStatus() != StatusRefused {
		t.Fatalf("a call after Close = %v; want refused", got)
	}
}

// A later call on the same run waits for the earlier one: a stop that is
// slow to start never lands after the boot that followed it.
func TestCallsOfOneRunRunInOrder(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	started := make(chan string, 3)
	r := openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		started <- q.GetOpId()
		if q.GetOpId() == "op-1" {
			<-release
		}
		return done(ctx, q)
	}, time.Now())
	ctx := context.Background()
	first := make(chan *hostpb.CallReply)
	go func() { first <- r.Call(ctx, req("op-1", "run-a", 1, 1, "stop")) }()
	if got := <-started; got != "op-1" {
		t.Fatalf("first call carried out = %s, want op-1", got)
	}
	second := make(chan *hostpb.CallReply)
	go func() { second <- r.Call(ctx, req("op-2", "run-a", 1, 2, "boot")) }()
	if got := r.Call(ctx, req("op-3", "run-b", 1, 1, "boot")); got.GetStatus() != StatusDone {
		t.Fatalf("another run's call = %v; want done while run-a's stop runs", got)
	}
	if got := <-started; got != "op-3" {
		t.Fatalf("carried out %s while op-1 ran; want only another run's call", got)
	}
	select {
	case id := <-started:
		t.Fatalf("%s began before the run's earlier call finished", id)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-first
	if got := <-second; got.GetStatus() != StatusDone {
		t.Fatalf("the later call = %v; want done", got)
	}
	if got := <-started; got != "op-2" {
		t.Fatalf("then carried out %s, want op-2", got)
	}
}

// An end does not wait behind a stuck call of its run, and a call after
// the end waits for both.
func TestEndDoesNotWaitBehindTheRun(t *testing.T) {
	t.Parallel()
	stuck := make(chan struct{})
	started := make(chan string, 3)
	r := openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		started <- q.GetOpId()
		if q.GetOpId() == "op-1" {
			<-stuck
		}
		return done(ctx, q)
	}, time.Now())
	ctx := context.Background()
	go r.Call(ctx, req("op-1", "run-a", 1, 1, "boot"))
	if got := <-started; got != "op-1" {
		t.Fatalf("first call carried out = %s", got)
	}
	if got := r.Call(ctx, req("op-2", "run-a", 1, 2, "end")); got.GetStatus() != StatusDone {
		t.Fatalf("end while a boot is stuck = %v; want done at once", got)
	}
	<-started
	after := make(chan *hostpb.CallReply)
	go func() { after <- r.Call(ctx, req("op-3", "run-a", 1, 3, "destroy")) }()
	select {
	case id := <-started:
		t.Fatalf("%s began before the stuck call finished", id)
	case <-time.After(50 * time.Millisecond):
	}
	close(stuck)
	if got := <-after; got.GetStatus() != StatusDone {
		t.Fatalf("the call after the end = %v; want done", got)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tail) != 0 {
		t.Fatalf("tail after every call finished = %v; want empty", r.tail)
	}
}
