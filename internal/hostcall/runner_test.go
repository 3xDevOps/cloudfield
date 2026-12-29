package hostcall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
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

// An end does not wait behind a stuck call of its run: it cancels that
// call's context and starts at once. A call taken before the end that has
// not started is refused, so nothing starts the VM after the end, and a
// call after the end waits for both.
func TestEndCutsTheRunShort(t *testing.T) {
	t.Parallel()
	cancelled := make(chan error, 1)
	cleaned := make(chan struct{})
	started := make(chan string, 4)
	r := openRunner(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		started <- q.GetOpId()
		if q.GetOpId() == "op-1" {
			<-ctx.Done()
			cancelled <- ctx.Err()
			// The create cleans up after it was cut short.
			<-cleaned
			started <- "op-1 exited"
			return &hostpb.CallReply{Status: StatusFailed, Error: ctx.Err().Error()}
		}
		return done(ctx, q)
	}, time.Now())
	ctx := context.Background()
	stuck := make(chan *hostpb.CallReply)
	go func() { stuck <- r.Call(ctx, req("op-1", "run-a", 1, 1, "create")) }()
	if got := <-started; got != "op-1" {
		t.Fatalf("first call carried out = %s", got)
	}
	queued := make(chan *hostpb.CallReply)
	go func() { queued <- r.Call(ctx, req("op-2", "run-a", 1, 2, "boot")) }()
	waitTaken(t, r, "op-2")
	if got := r.Call(ctx, req("op-3", "run-a", 1, 3, "end")); got.GetStatus() != StatusDone {
		t.Fatalf("end while a create is stuck = %v; want done at once", got)
	}
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("the stuck create's context = %v; want cancelled by the end", err)
	}
	destroyed := make(chan *hostpb.CallReply)
	go func() { destroyed <- r.Call(ctx, req("op-4", "run-a", 1, 4, "destroy")) }()
	waitTaken(t, r, "op-4")
	time.Sleep(20 * time.Millisecond)
	close(cleaned)
	if got := <-stuck; got.GetStatus() != StatusFailed {
		t.Fatalf("the stuck create = %v; want its own answer", got)
	}
	if got := <-queued; got.GetStatus() != StatusRefused || got.GetError() != "an end of this VM at generation 1 sequence 3 came after this call" {
		t.Fatalf("the boot queued before the end = %v; want refused", got)
	}
	if got := <-destroyed; got.GetStatus() != StatusDone {
		t.Fatalf("the call after the end = %v; want done", got)
	}
	close(started)
	var order []string
	for id := range started {
		order = append(order, id)
	}
	if !slices.Equal(order, []string{"op-3", "op-1 exited", "op-4"}) {
		t.Fatalf("carried out after the create: %v; want the end at once, the destroy once the create exited", order)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tail) != 0 || len(r.running) != 0 {
		t.Fatalf("tail %v and running %v after every call finished; want both empty", r.tail, r.running)
	}
}

// waitTaken waits until the runner has taken the call id.
func waitTaken(t *testing.T, r *Runner, id string) {
	t.Helper()
	for range 500 {
		r.mu.Lock()
		taken := r.calls[id] != nil
		r.mu.Unlock()
		if taken {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the runner never took %s", id)
}

// A repeat with no operation, about a call the runner holds nothing for:
// at or before the run's last position it may have run, after it never
// arrived. Neither is written down.
func TestRepeatOfAnUnseenCall(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	r := openRunner(t, path, done, time.Now())
	ctx := context.Background()
	r.Call(ctx, req("op-1", "run-a", 1, 2, "boot"))
	forgotten := r.Call(ctx, &hostpb.CallRequest{OpId: "op-0", RunId: "run-a", Generation: 1, Seq: 1})
	if forgotten.GetStatus() != StatusInterrupted || NeverReceived(forgotten) {
		t.Errorf("a call before the run's last = %v; want interrupted", forgotten)
	}
	never := r.Call(ctx, &hostpb.CallRequest{OpId: "op-9", RunId: "run-a", Generation: 1, Seq: 3})
	if !NeverReceived(never) {
		t.Errorf("a call after the run's last = %v; want never received", never)
	}
	// The call itself, late on a dead connection, must not run after this
	// server was told it never arrived.
	if got := r.Call(ctx, req("op-9", "run-a", 1, 3, "save")); got.GetStatus() != StatusRefused || got.GetError() != "generation 1 sequence 3 is not after 1/3" {
		t.Errorf("the call itself, arriving later = %v; want refused", got)
	}
}
