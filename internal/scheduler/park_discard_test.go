package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestDiscardKeptWithSavedCheckouts(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	ctx := t.Context()
	run, _ := launchTwoRepos(t, e, seed, "two checkouts")
	for _, dir := range []string{run.Worktree, run.Extras[0].Worktree} {
		runGit(t, dir, "add", "work.txt")
		runGit(t, dir, "stash")
	}
	run = closeEnded(t, e, run)
	if rows := e.refusals(t, run.ID); len(rows) == 0 {
		t.Fatal("expected kept checkouts")
	}

	db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vm := &parkRuntime{stopped: true}
	s := &Scheduler{cfg: Config{StateDir: e.cfg.StateDir, StateObjects: objects}, images: vm, parks: db}
	if err = s.parkCheckouts(ctx, run, parkRequest{Generation: run.VMGeneration, At: time.Now().UTC()}, 1, true); err != nil {
		t.Fatal(err)
	}
	if selected, readErr := db.SelectedParks(ctx, run.ID); readErr != nil || len(selected) != 2 {
		t.Fatalf("before discard: %d images selected, %v", len(selected), readErr)
	}
	e.sched.mu.Lock()
	e.sched.parks = db
	e.sched.mu.Unlock()
	if err = e.sched.DiscardKept(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if selected, readErr := db.SelectedParks(ctx, run.ID); readErr != nil || len(selected) != 0 {
		t.Fatalf("after discard: %d images selected, %v", len(selected), readErr)
	}
	if roots, readErr := db.RecoveryManifests(ctx); readErr != nil || len(roots) != 2 {
		t.Fatalf("after discard: %d saved images, %v", len(roots), readErr)
	}
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, run.ID)
	for _, dir := range []string{run.Worktree, run.Extras[0].Worktree} {
		if stashes := runGit(t, dir, "stash", "list"); stashes != "" {
			t.Fatalf("stashes on resume: %q", stashes)
		}
	}
}

func TestDiscardKeptWaitsForTheImageSelection(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.Git = refusingCheckGit{cfg.Git.(*fakeGit)} })
	run, _ := e.launchFake(t, "kept checkout")
	row := closeEnded(t, e, run)
	p := &selectionParks{selected: map[domain.RunID]artifact.Park{row.ID: {Checkout: row.ID, Readable: true}}}
	e.sched.mu.Lock()
	e.sched.parkIndex = p
	e.sched.mu.Unlock()
	if err := e.sched.DiscardKept(t.Context(), row.ID, e.member.ID); !errors.Is(err, errRecoveryOff) {
		t.Fatalf("discard with recovery off: %v", err)
	}
	p.readErr = errors.New("selection unavailable")
	e.sched.mu.Lock()
	e.sched.parks = p
	e.sched.mu.Unlock()
	if err := e.sched.DiscardKept(t.Context(), row.ID, e.member.ID); !errors.Is(err, p.readErr) {
		t.Fatalf("discard without a selection: %v", err)
	}
	if _, err := os.Stat(row.Worktree); err != nil || len(e.refusals(t, row.ID)) == 0 || len(p.selection()) != 1 {
		t.Fatalf("expected the kept checkout, its row and its selection: %v", err)
	}
}
