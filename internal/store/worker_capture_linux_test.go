package store

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native/binding"
)

func workerCandidates(run domain.RunID, id string, generation int64, wake uint64) (WorkerCaptureIntent, artifact.Capture, []artifact.Receipt) {
	i := WorkerCaptureIntent{ID: id, Worker: "worker-a", Team: "team", Controller: "controller", CreateID: "create",
		Run: run, Generation: generation, Epoch: 4, Wake: wake}
	c := artifact.Capture{Run: run, Generation: generation, Wake: wake, At: workerNow}
	tree := artifact.Receipt{Run: run, Generation: generation, Wake: wake, Checkout: run, At: c.At, Kind: "tree", Manifest: artifact.Digest{1}}
	carry := tree
	carry.Kind, carry.Manifest = "carry", artifact.Digest{2}
	return i, c, []artifact.Receipt{tree, carry}
}

func TestWorkerCaptureStagesOnlyTheSameFrozenCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openDurableDB(t, templateDBPath(t))
	run := placedRun(t, db)
	i, c, pair := workerCandidates(run, "first", 1, 1)
	keys := []domain.RunID{run}
	other := i
	other.Worker = "worker-b"
	if err := db.StageWorkerCapture(ctx, other, c, keys, pair); !errors.Is(err, ErrConflict) {
		t.Fatalf("another worker: %v", err)
	}
	if err := db.StageWorkerCapture(ctx, i, c, keys, pair[:1]); err == nil {
		t.Fatal("staged an incomplete checkout")
	}
	if _, _, _, err := db.WorkerCapture(ctx, i); !errors.Is(err, ErrNotFound) {
		t.Fatalf("found a stage after failure: %v", err)
	}
	if err := db.StageWorkerCapture(ctx, i, c, keys, pair); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*WorkerCaptureIntent){
		func(i *WorkerCaptureIntent) { i.Team += "-other" },
		func(i *WorkerCaptureIntent) { i.Controller += "-other" },
		func(i *WorkerCaptureIntent) { i.CreateID += "-other" },
		func(i *WorkerCaptureIntent) { i.ID += "-other" },
		func(i *WorkerCaptureIntent) { i.Epoch++ },
	} {
		other = i
		change(&other)
		if err := db.StageWorkerCapture(ctx, other, c, keys, pair); !errors.Is(err, ErrConflict) {
			t.Fatalf("replaced an intent: %v", err)
		}
	}
	diff := slices.Clone(pair)
	diff[0].Manifest[0] = 9
	if err := db.StageWorkerCapture(ctx, i, c, keys, diff); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced a manifest: %v", err)
	}
	next, later, fresh := workerCandidates(run, "second", 1, 2)
	if _, _, _, err := db.WorkerCapture(ctx, next); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reused the first wake: %v", err)
	}
	if err := db.StageWorkerCapture(ctx, next, later, keys, fresh); err != nil {
		t.Fatal(err)
	}
	if err := db.StageWorkerCapture(ctx, i, c, keys, pair); !errors.Is(err, ErrConflict) {
		t.Fatalf("went back to an earlier wake: %v", err)
	}
	again := later
	again.At = later.At.Add(time.Second)
	work := slices.Clone(fresh)
	work[0].At, work[1].At, work[0].Manifest[0] = again.At, again.At, 5
	if err := db.StageWorkerCapture(ctx, next, again, keys, work); err != nil {
		t.Fatalf("fresh capture of a paused guest: %v", err)
	}
	if err := db.StageWorkerCapture(ctx, next, later, keys, fresh); !errors.Is(err, ErrConflict) {
		t.Fatalf("went back to an earlier capture: %v", err)
	}
	if err := db.BeginWorkerRelease(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	later.At = again.At.Add(time.Second)
	fresh[0].At, fresh[1].At = later.At, later.At
	if err := db.StageWorkerCapture(ctx, next, later, keys, fresh); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced a capture after the stop began: %v", err)
	}
	if got, kept, _, err := db.WorkerCapture(ctx, next); err != nil || got != again || !slices.Equal(kept, work) {
		t.Fatalf("lost the fresh capture: %v", err)
	}
}

func TestFrozenWorkerSelectsTheCurrentPause(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openDurableDB(t, templateDBPath(t))
	run := placedRun(t, db)
	i, c, pair := workerCandidates(run, "capture", 1, 2)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const conversation = "00000000-0000-4000-8000-000000000001"
	must(db.SetRunMode(ctx, run, domain.LaunchACP, true))
	must(db.SetRunAgentSession(ctx, run, conversation))
	pause, err := db.NextWorkerCall(ctx, run, i.Generation, 0, "pause", workerNow)
	must(err)
	must(db.AnswerWorkerCall(ctx, pause.ID, HostOpDone, "", workerNow))
	ref := binding.Ref{Pin: artifact.Digest{3}, Scope: binding.Scope{
		Run: run, Team: i.Team, Worker: i.Worker, ControllerRevision: i.Epoch, Generation: i.Generation, Wake: i.Wake,
		Attempt: pause.Seq, Adapter: "claude", NativeID: conversation, Mode: "acp", Schema: 1, CWD: "/workspace",
		Image: artifact.Digest{4}, Profile: artifact.Digest{5}, ACPHistory: artifact.Digest{6},
	}}
	objects, err := artifact.Open(t.TempDir(), i.Team, [32]byte{1})
	must(err)
	earlier := c
	earlier.At = c.At.Add(-time.Second)
	point, err := db.CaptureState(ctx, objects, earlier, []string{"home"}, strings.NewReader("state"))
	must(err)
	want := FrozenWorker{Intent: i, Point: point, Tree: pair[0], Carry: pair[1], Native: ref, PauseID: pause.ID}
	for j := range pair {
		pair[j].At = c.At.In(time.FixedZone("offset", 3600))
	}
	slices.Reverse(pair)
	must(db.StageWorkerProfile(ctx, i, c, []domain.RunID{run}, pair, &ref))
	got, err := db.FrozenWorker(ctx, i, c.At, point.Manifest)
	if err != nil || got != want {
		t.Fatalf("frozen selection = %+v, %v, want %+v", got, err, want)
	}
	refused := func(at time.Time) {
		t.Helper()
		if got, readErr := db.FrozenWorker(ctx, i, at, point.Manifest); !errors.Is(readErr, ErrConflict) || got != (FrozenWorker{}) {
			t.Fatalf("unexpected selection = %+v, %v", got, readErr)
		}
	}
	refused(point.At)
	const data = "same wake checkout"
	park := artifact.Park{Point: artifact.Point{Capture: c, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}, Checkout: run, Reason: "carry unavailable", Readable: true}
	parkReceipt, err := db.ParkCheckout(ctx, objects, park, strings.NewReader(data))
	must(err)
	must(db.SelectParks(ctx, run, i.Generation, i.Wake, []domain.RunID{run}, []artifact.Receipt{parkReceipt}))
	refused(c.At)
	must(db.UnselectParks(ctx, run, []domain.RunID{run}))
	_, err = db.CaptureState(ctx, objects, c, []string{"home"}, strings.NewReader("later"))
	must(err)
	refused(c.At)
	must(db.KeepOnlyStatePoint(ctx, run, point.Manifest))
	if _, err = db.FrozenWorker(ctx, i, c.At, point.Manifest); err != nil {
		t.Fatal(err)
	}
	_, err = db.NextWorkerCall(ctx, run, i.Generation, pause.Seq, "resume", c.At)
	must(err)
	refused(c.At)
}

func TestWorkerCaptureCommitsTheDecisionWithTheReceipts(t *testing.T) {
	t.Parallel()
	ctx, path := t.Context(), templateDBPath(t)
	db := openDurableDB(t, path)
	run := placedRun(t, db)
	i, c, pair := workerCandidates(run, "release", 1, 2)
	keys := []domain.RunID{run}
	objects, err := artifact.Open(t.TempDir(), "team", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string) {
		t.Helper()
		if _, execErr := db.db.ExecContext(ctx, stmt); execErr != nil {
			t.Fatal(execErr)
		}
	}
	db.db.SetMaxOpenConns(1)
	exec("PRAGMA synchronous = NORMAL")
	if err = db.StageWorkerCapture(ctx, i, c, keys, pair); err == nil {
		t.Fatal("staged on a writer without durable commits")
	}
	exec("PRAGMA synchronous = FULL")
	if err = db.StageWorkerCapture(ctx, i, c, keys, pair); err != nil {
		t.Fatal(err)
	}
	stopped := c
	stopped.Clean = true
	point, err := db.CaptureState(ctx, objects, stopped, []string{"home"}, strings.NewReader("state"))
	if err != nil {
		t.Fatal(err)
	}
	state := artifact.Receipt{Run: run, Generation: 1, Wake: 2, At: c.At, Clean: true,
		Kind: "state", Manifest: point.Manifest, Size: point.Size, Disk: point.Disk}
	op := artifact.Digest{3}
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("decided before release began: %v", err)
	}
	if err := db.BeginWorkerRelease(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.DecideWorkerCapture(ctx, i, state, []artifact.Receipt{pair[1], pair[0]}, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("another candidate order: %v", err)
	}
	changed := state
	changed.Disk[0]++
	if err := db.DecideWorkerCapture(ctx, i, changed, pair, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed disk: %v", err)
	}
	newer := stopped
	newer.At = newer.At.Add(time.Second)
	if _, err := db.CaptureState(ctx, objects, newer, []string{"home"}, strings.NewReader("later")); err != nil {
		t.Fatal(err)
	}
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("decided on a superseded point: %v", err)
	}
	if err := db.KeepOnlyStatePoint(ctx, run, point.Manifest); err != nil {
		t.Fatal(err)
	}
	exec("PRAGMA synchronous = NORMAL")
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); err == nil {
		t.Fatal("decided without durable commits")
	}
	exec("PRAGMA synchronous = FULL")
	exec(`CREATE TRIGGER refuse_decision BEFORE UPDATE ON worker_captures BEGIN SELECT RAISE(ABORT, 'write failed'); END`)
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); err == nil || !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("failed decision write: %v", err)
	}
	if receipts, err := db.CapturedWork(ctx, run); err != nil || len(receipts) != 0 {
		t.Fatalf("kept %d receipts without a decision: %v", len(receipts), err)
	}
	exec("DROP TRIGGER refuse_decision")
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openDurableDB(t, path)
	if err := db.DecideWorkerCapture(ctx, i, state, pair, op); err != nil {
		t.Fatalf("retry after restart: %v", err)
	}
	if err := db.DecideWorkerCapture(ctx, i, state, pair, artifact.Digest{4}); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced the decision: %v", err)
	}
	if err := db.DecideWorkerCapture(ctx, i, changed, pair, op); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced the disk: %v", err)
	}
	next, later, fresh := workerCandidates(run, "later", 1, 3)
	if err := db.StageWorkerCapture(ctx, next, later, keys, fresh); !errors.Is(err, ErrConflict) {
		t.Fatalf("staged over a decision: %v", err)
	}
	src := WorkerReturn{Generation: 1, Worker: i.Worker, Operation: i.ID, Digest: op, Wake: i.Wake}
	if err := db.UnplaceReleasedRun(ctx, run, src, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.ReleaseCapture(ctx, run, 1, i.Wake, keys); err != nil {
		t.Fatal(err)
	}
	if got, receipts, digest, err := db.WorkerCapture(ctx, i); err != nil || got != c || !slices.Equal(receipts, pair) || digest != op {
		t.Fatalf("lost the confirmed capture: %v", err)
	}
	exec("UPDATE worker_returns SET wake = wake + 1")
	if _, _, _, err := db.WorkerCapture(ctx, i); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted another wake's confirmation: %v", err)
	}
	exec("UPDATE worker_returns SET wake = wake - 1")
	exec("DELETE FROM captured_work WHERE kind = 'tree'")
	if _, _, _, err := db.WorkerCapture(ctx, i); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused incomplete receipts: %v", err)
	}
	if _, err := db.ReserveWorkerGeneration(ctx, run, 1, workerNow); err != nil {
		t.Fatal(err)
	}
	if err := db.PlaceRunOnWorker(ctx, run, 2, i.Worker, workerNow); err != nil {
		t.Fatal(err)
	}
	newVM, frozen, work := workerCandidates(run, "new", 2, 1)
	if err := db.StageWorkerCapture(ctx, newVM, frozen, keys, work); err != nil {
		t.Fatalf("next generation: %v", err)
	}
	if _, _, _, err := db.WorkerCapture(ctx, i); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused an earlier generation: %v", err)
	}
}
