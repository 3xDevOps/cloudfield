package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// placedRuns is n sessions of one workspace, each on host-a at generation 1.
func placedRuns(t *testing.T, db *DB, n int) []*domain.Run {
	t.Helper()
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	runs := make([]*domain.Run, n)
	for i := range runs {
		runs[i] = &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Task: "t", Harness: "claude", Branch: fmt.Sprintf("b-%d", i),
			Mode: domain.LaunchTUI, Status: domain.RunQueued, Machine: "host-a"}
		if err := db.CreateRun(ctx, runs[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := db.BumpVMGeneration(ctx, runs[i].ID, 0); err != nil {
			t.Fatal(err)
		}
	}
	return runs
}

// openDurableDB opens the database at path as a server that keeps recovery
// records does.
func openDurableDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := OpenDurable(path)
	if err != nil {
		t.Fatalf("OpenDurable: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func handoverOf(run domain.RunID) Handover {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return Handover{
		Run: run, FromMachine: "host-a", FromGeneration: 1, ToMachine: "host-b", ToGeneration: 2,
		Point:  artifact.Point{Capture: artifact.Capture{Run: run, Generation: 1, Wake: 3, At: at}, Manifest: artifact.Digest{1}, Size: 10, Disk: artifact.Digest{2}},
		LostAt: at.Add(time.Minute), At: at.Add(2 * time.Minute),
	}
}

func TestHandOverRunMovesASessionOnceAndRecordsIt(t *testing.T) {
	t.Parallel()
	db := openDurableDB(t, templateDBPath(t))
	ctx := context.Background()
	runs := placedRuns(t, db, 2)
	r, other := runs[0], runs[1]
	h := handoverOf(r.ID)
	placed := func(run domain.RunID, machine string, generation int64, when string) {
		t.Helper()
		got, err := db.GetRun(ctx, run)
		if err != nil || got.Machine != machine || got.VMGeneration != generation {
			t.Fatalf("%s: %s is on %q at generation %d, %v; want %q at %d", when, run, got.Machine, got.VMGeneration, err, machine, generation)
		}
	}
	unmoved := func(when string) {
		t.Helper()
		placed(r.ID, "host-a", 1, when)
		if _, err := db.RunHandover(ctx, r.ID, 1); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: RunHandover = %v, want ErrNotFound", when, err)
		}
	}

	for name, change := range map[string]func(*Handover){
		"the same machine":         func(h *Handover) { h.ToMachine = "host-a" },
		"no later generation":      func(h *Handover) { h.ToGeneration = 1 },
		"no machine left":          func(h *Handover) { h.FromMachine = "" },
		"another session's point":  func(h *Handover) { h.Point.Run = other.ID },
		"a point of no wake":       func(h *Handover) { h.Point.Wake = 0 },
		"a point of no manifest":   func(h *Handover) { h.Point.Manifest = artifact.Digest{} },
		"a later generation's":     func(h *Handover) { h.Point.Generation = 2 },
		"no time the loss was set": func(h *Handover) { h.LostAt = time.Time{} },
	} {
		bad := h
		change(&bad)
		if err := db.HandOverRun(ctx, bad); err == nil || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			t.Fatalf("a handover with %s = %v", name, err)
		}
		unmoved("after a handover with " + name)
	}
	for name, change := range map[string]func(*Handover){
		"another generation left": func(h *Handover) { h.FromGeneration, h.ToGeneration, h.Point.Generation = 2, 3, 2 },
		"another machine left":    func(h *Handover) { h.FromMachine = "host-c" },
	} {
		stale := h
		change(&stale)
		if err := db.HandOverRun(ctx, stale); !errors.Is(err, ErrConflict) {
			t.Fatalf("a handover from %s = %v, want ErrConflict", name, err)
		}
		unmoved("after a handover from " + name)
	}
	none := handoverOf("run-none")
	if err := db.HandOverRun(ctx, none); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a handover of no session = %v, want ErrNotFound", err)
	}
	// A transaction that never began moved nothing, and reading says so.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := db.HandOverRun(cancelled, h); err == nil {
		t.Fatal("a handover on an ended context was taken")
	}
	unmoved("after a handover that was cut")

	if err := db.HandOverRun(ctx, h); err != nil {
		t.Fatal(err)
	}
	recorded := func(when string) {
		t.Helper()
		placed(r.ID, "host-b", 2, when)
		got, err := db.RunHandover(ctx, r.ID, 1)
		if err != nil || !got.same(h) || !got.At.Equal(h.At) {
			t.Fatalf("%s: RunHandover = %+v, %v; want %+v", when, got, err, h)
		}
	}
	recorded("after the handover")

	// The same handover again is the one recorded, whenever it is sent.
	again := h
	again.At = h.At.Add(time.Hour)
	if err := db.HandOverRun(ctx, again); err != nil {
		t.Fatalf("the same handover again = %v", err)
	}
	recorded("after the same handover again")
	for name, change := range map[string]func(*Handover){
		"another machine":      func(h *Handover) { h.ToMachine = "host-c" },
		"another generation":   func(h *Handover) { h.ToGeneration = 5 },
		"another point":        func(h *Handover) { h.Point.Manifest = artifact.Digest{9} },
		"another time of loss": func(h *Handover) { h.LostAt = h.LostAt.Add(time.Second) },
	} {
		competing := h
		change(&competing)
		if err := db.HandOverRun(ctx, competing); !errors.Is(err, ErrConflict) {
			t.Fatalf("a handover of the same generation to %s = %v, want ErrConflict", name, err)
		}
		recorded("after a competing handover to " + name)
	}

	// The session is lost again where it went, and the first handover
	// stays as it was recorded.
	next := handoverOf(r.ID)
	next.FromMachine, next.FromGeneration, next.ToMachine, next.ToGeneration = "host-b", 2, "host-c", 3
	next.Point.Generation = 2
	if err := db.HandOverRun(ctx, next); err != nil {
		t.Fatal(err)
	}
	placed(r.ID, "host-c", 3, "after a second handover")
	if got, err := db.RunHandover(ctx, r.ID, 1); err != nil || !got.same(h) {
		t.Fatalf("the first handover after a second = %+v, %v", got, err)
	}
	placed(other.ID, "host-a", 1, "another session after both handovers")
	if _, err := db.RunHandover(ctx, other.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another session's handover = %v, want ErrNotFound", err)
	}
}

// v212 adds run_handovers: a database of the earlier version opens with
// none recorded and takes one.
func TestRunHandoverMigrationFromV211(t *testing.T) {
	t.Parallel()
	const previous = 211
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	if err := openLegacy(t, path, previous).Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := OpenDurable(path)
	if err != nil {
		t.Fatalf("OpenDurable (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	r := placedRuns(t, db, 1)[0]
	h := handoverOf(r.ID)
	if err = db.HandOverRun(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if got, err := db.RunHandover(context.Background(), r.ID, 1); err != nil || !got.same(h) {
		t.Fatalf("RunHandover = %+v, %v", got, err)
	}
}

// A handover is answered only where its commit is synced: a writer that is
// not moves nothing, and what a synced one took is there after a reopen.
func TestHandOverRunNeedsASyncedWriter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := placedRuns(t, db, 1)[0]
	h := handoverOf(r.ID)
	if err = db.HandOverRun(ctx, h); err == nil || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
		t.Fatalf("a handover on a writer that is not synced = %v", err)
	}
	if got, getErr := db.GetRun(ctx, r.ID); getErr != nil || got.Machine != "host-a" || got.VMGeneration != 1 {
		t.Fatalf("after the refusal the session is on %q at generation %d, %v", got.Machine, got.VMGeneration, getErr)
	}
	if _, err = db.RunHandover(ctx, r.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after the refusal RunHandover = %v, want ErrNotFound", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = OpenDurable(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.HandOverRun(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	db = openDurableDB(t, path)
	again := h
	again.At = h.At.Add(time.Hour)
	if err = db.HandOverRun(ctx, again); err != nil {
		t.Fatalf("the same handover after a reopen = %v", err)
	}
	if got, getErr := db.GetRun(ctx, r.ID); getErr != nil || got.Machine != "host-b" || got.VMGeneration != 2 {
		t.Fatalf("after a reopen the session is on %q at generation %d, %v", got.Machine, got.VMGeneration, getErr)
	}
	if got, readErr := db.RunHandover(ctx, r.ID, 1); readErr != nil || !got.same(h) || !got.At.Equal(h.At) {
		t.Fatalf("after a reopen RunHandover = %+v, %v; want %+v", got, readErr, h)
	}
}

// A spare is no session yet: a handover that names one finds none.
func TestHandOverRunFindsNoSpare(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openDurableDB(t, templateDBPath(t))
	spare := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID, Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true, Machine: "host-c", VMGeneration: 1}
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	if err := db.HandOverRun(ctx, handoverOf(spare.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a handover of a spare = %v, want ErrNotFound", err)
	}
	if got, err := db.WithSpares().GetRun(ctx, spare.ID); err != nil || got.Machine != "host-c" || got.VMGeneration != 1 {
		t.Fatalf("the spare is on %q at generation %d, %v", got.Machine, got.VMGeneration, err)
	}
}
