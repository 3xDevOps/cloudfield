package hostcall

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

func openApart(t *testing.T, path string, do Do, now time.Time) *Runner {
	t.Helper()
	r, err := OpenApart(path, do, now)
	if err != nil {
		t.Fatalf("OpenApart: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestApartAnOlderGenerationStillTakesItsCalls(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	ctx := context.Background()
	r := openApart(t, path, done, time.Now())
	for _, q := range []*hostpb.CallRequest{
		req("op-1", "run-a", 1, 1, "create"),
		req("op-2", "run-a", 2, 1, "admit"),
		// Refused by a runner that orders a run's calls across generations.
		req("op-3", "run-a", 1, 2, "end"),
	} {
		if got := r.Call(ctx, q); got.GetStatus() != StatusDone {
			t.Fatalf("%s = %v", q.GetOpId(), got)
		}
	}
	for _, q := range []*hostpb.CallRequest{
		req("op-4", "run-a", 1, 2, "destroy"),
		req("op-5", "run-a", 2, 1, "create"),
		// A generation below one this machine was asked for is not made.
		req("op-6", "run-a", 1, 3, "create"),
		req("op-7", "run-a", 1, 4, "admit"),
	} {
		if got := r.Call(ctx, q); got.GetStatus() != StatusRefused {
			t.Fatalf("%s = %v, want refused", q.GetOpId(), got)
		}
	}
	// An end of a generation this machine was never asked to make, however
	// high, refuses no later create and moves no other generation on.
	if got := r.Call(ctx, req("op-far", "run-a", 9, 7, "end")); got.GetStatus() != StatusDone {
		t.Fatalf("end of generation 9 = %v", got)
	}
	if got := r.Call(ctx, req("op-next", "run-a", 3, 1, "admit")); got.GetStatus() != StatusDone {
		t.Fatalf("admit of generation 3 after an end of generation 9 = %v", got)
	}
	if seq := r.LastOf("run-a", 1); seq != 2 {
		t.Fatalf("LastOf generation 1 = %d", seq)
	}
	if seq := r.LastOf("run-a", 2); seq != 1 {
		t.Fatalf("LastOf generation 2 = %d", seq)
	}

	_ = r.Close()
	r = openApart(t, path, done, time.Now())
	if got := r.Call(ctx, req("op-8", "run-a", 1, 2, "destroy")); got.GetStatus() != StatusRefused {
		t.Fatalf("after a restart, a call at generation 1's last position = %v", got)
	}
	if got := r.Call(ctx, req("op-9", "run-a", 2, 2, "create")); got.GetStatus() != StatusRefused {
		t.Fatalf("after a restart, a create below generation 3 = %v", got)
	}
	if got := r.Call(ctx, req("op-11", "run-a", 4, 1, "create")); got.GetStatus() != StatusDone {
		t.Fatalf("after a restart, a create below the generation 9 an end named = %v", got)
	}
	if got := r.Call(ctx, req("op-10", "run-a", 1, 3, "destroy")); got.GetStatus() != StatusDone {
		t.Fatalf("after a restart, generation 1's next call = %v", got)
	}
}

func TestApartAnEndCutsOnlyItsOwnGeneration(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	r := openApart(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		if q.GetOp() != "boot" {
			return done(ctx, q)
		}
		close(started)
		select {
		case <-ctx.Done():
			return &hostpb.CallReply{Status: StatusFailed, Error: "cut"}
		case <-release:
			return done(ctx, q)
		}
	}, time.Now())
	ctx := context.Background()
	boot, queued := make(chan *hostpb.CallReply, 1), make(chan *hostpb.CallReply, 1)
	go func() { boot <- r.Call(ctx, req("op-boot", "run-a", 2, 1, "boot")) }()
	<-started
	go func() { queued <- r.Call(ctx, req("op-pause", "run-a", 2, 2, "pause")) }()
	// The pause is taken once the runner knows its call ID.
	for {
		r.mu.Lock()
		taken := r.calls["op-pause"] != nil
		r.mu.Unlock()
		if taken {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// Ends of an older and of a newer generation leave the boot running
	// and the pause in line.
	for _, q := range []*hostpb.CallRequest{req("op-end-1", "run-a", 1, 1, "end"), req("op-end-3", "run-a", 3, 1, "end")} {
		if got := r.Call(ctx, q); got.GetStatus() != StatusDone {
			t.Fatalf("%s = %v", q.GetOpId(), got)
		}
	}
	select {
	case got := <-boot:
		t.Fatalf("an end of another generation cut the boot: %v", got)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if got := <-boot; got.GetStatus() != StatusDone {
		t.Fatalf("boot = %v", got)
	}
	if got := <-queued; got.GetStatus() != StatusDone {
		t.Fatalf("the pause behind the boot = %v", got)
	}
}

func TestApartAnEndCutsItsOwnGenerationShort(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	r := openApart(t, filepath.Join(t.TempDir(), "journal.jsonl"), func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		if q.GetOp() != "boot" {
			return done(ctx, q)
		}
		close(started)
		<-ctx.Done()
		return &hostpb.CallReply{Status: StatusFailed, Error: "cut"}
	}, time.Now())
	ctx := context.Background()
	boot := make(chan *hostpb.CallReply, 1)
	go func() { boot <- r.Call(ctx, req("op-boot", "run-a", 2, 1, "boot")) }()
	<-started
	if got := r.Call(ctx, req("op-end", "run-a", 2, 2, "end")); got.GetStatus() != StatusDone {
		t.Fatalf("end = %v", got)
	}
	if got := <-boot; got.GetError() != "cut" {
		t.Fatalf("boot = %v, want it cut", got)
	}
}

func TestApartRestartKeepsEachGenerationsLast(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	start := time.Now()
	r := openApart(t, path, done, start)
	for _, q := range []*hostpb.CallRequest{req("op-1", "run-a", 1, 1, "create"), req("op-2", "run-a", 1, 2, "boot"), req("op-3", "run-a", 2, 1, "create")} {
		r.Call(context.Background(), q)
	}
	_ = r.Close()
	r = openApart(t, path, done, start.Add(2*keepAnswers))
	if got := r.Call(context.Background(), req("op-2", "run-a", 1, 2, "boot")); !got.GetRepeat() {
		t.Fatalf("generation 1's last call was dropped: %v", got)
	}
	if got := r.Call(context.Background(), req("op-3", "run-a", 2, 1, "create")); !got.GetRepeat() {
		t.Fatalf("generation 2's last call was dropped: %v", got)
	}
	if got := r.Call(context.Background(), req("op-1", "run-a", 1, 1, "create")); got.GetRepeat() {
		t.Fatalf("a call older than a day and not its generation's last was kept: %v", got)
	}
}

// The highest generation this machine was asked to make outlives the
// answers that are dropped at each start, and an end alone raises none.
func TestApartTheHighestGenerationAskedForOutlivesItsAnswers(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	ctx := context.Background()
	start := time.Now()
	r := openApart(t, path, done, start)
	for _, q := range []*hostpb.CallRequest{
		req("op-old", "run-a", 1, 1, "create"),
		req("op-old-end", "run-a", 1, 2, "end"),
		req("op-1", "run-a", 3, 1, "create"),
		req("op-2", "run-a", 3, 2, "end"),
		req("op-3", "run-a", 9, 1, "end"),
	} {
		if got := r.Call(ctx, q); got.GetStatus() != StatusDone {
			t.Fatalf("%s = %v", q.GetOpId(), got)
		}
	}
	for n := 1; n <= 2; n++ {
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		r = openApart(t, path, done, start.Add(time.Duration(2*n)*keepAnswers))
		low := req("op-low-"+string(rune('0'+n)), "run-a", 2, int64(n), "create")
		if got := r.Call(ctx, low); got.GetStatus() != StatusRefused {
			t.Fatalf("start %d: create of generation 2 below 3 = %v, want refused", n, got)
		}
		// The answer of a call that holds nothing is dropped with its age.
		if got := r.Call(ctx, req("op-old", "run-a", 1, 1, "create")); got.GetStatus() != StatusRefused {
			t.Fatalf("start %d: a repeat of the dropped create of generation 1 = %v, want refused as a new call", n, got)
		}
	}
	if got := r.Call(ctx, req("op-4", "run-a", 4, 1, "create")); got.GetStatus() != StatusDone {
		t.Fatalf("create of generation 4 after an end of generation 9 = %v", got)
	}
}

// The create that was answered done for the highest generation a run was
// asked for outlives its age beside the admit, at every start: what first
// starts the VM asks for that answer. A create answered anything else, and
// one of a lower generation, is dropped with its age.
func TestApartTheHighestGenerationsCreateOutlivesItsAge(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	ctx := context.Background()
	start := time.Now()
	do := func(ctx context.Context, q *hostpb.CallRequest) *hostpb.CallReply {
		if q.GetOpId() == "failed-create" {
			return &hostpb.CallReply{Status: StatusFailed, Error: "no disk"}
		}
		return done(ctx, q)
	}
	r := openApart(t, path, do, start)
	for _, q := range []*hostpb.CallRequest{
		req("made-admit", "run-a", 1, 1, "admit"), req("made-create", "run-a", 1, 2, "create"), req("made-boot", "run-a", 1, 3, "boot"),
		req("failed-admit", "run-b", 1, 1, "admit"), req("failed-create", "run-b", 1, 2, "create"), req("failed-boot", "run-b", 1, 3, "boot"),
		req("lower-create", "run-c", 1, 1, "create"), req("lower-boot", "run-c", 1, 2, "boot"),
		req("higher-admit", "run-c", 2, 1, "admit"), req("higher-create", "run-c", 2, 2, "create"), req("higher-boot", "run-c", 2, 3, "boot"),
	} {
		r.Call(ctx, q)
	}
	// A call with no operation asks for the answer to an earlier one.
	asked := func(id, run string, generation int64) *hostpb.CallReply {
		return r.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: run, Generation: generation})
	}
	for n := 1; n <= 2; n++ {
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		r = openApart(t, path, do, start.Add(time.Duration(2*n)*keepAnswers))
		for _, kept := range []struct {
			id, run    string
			generation int64
		}{{"made-admit", "run-a", 1}, {"made-create", "run-a", 1}, {"made-boot", "run-a", 1}, {"higher-admit", "run-c", 2}, {"higher-create", "run-c", 2}} {
			if got := asked(kept.id, kept.run, kept.generation); !got.GetRepeat() || got.GetStatus() != StatusDone {
				t.Errorf("start %d: the answer to %s = %v, want it kept", n, kept.id, got)
			}
		}
		for _, dropped := range []struct {
			id, run    string
			generation int64
		}{{"failed-create", "run-b", 1}, {"lower-create", "run-c", 1}} {
			if got := asked(dropped.id, dropped.run, dropped.generation); got.GetRepeat() {
				t.Errorf("start %d: the answer to %s = %v, want it dropped with its age", n, dropped.id, got)
			}
		}
		// Asking moved no generation on.
		if seq := r.LastOf("run-a", 1); seq != 3 {
			t.Errorf("start %d: LastOf run-a generation 1 = %d, want 3", n, seq)
		}
	}
}
