package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v128 adds host_ops empty, and a server with no host keeps every session
// on itself at generation 0, which no bump moves.
func TestHostOpsMigrationFromV127(t *testing.T) {
	t.Parallel()
	const previous = 127
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'super_admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b1', 'w', 1);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	var n int
	mustScan(t, db, &n, `SELECT COUNT(*) FROM host_ops`)
	if n != 0 {
		t.Errorf("host_ops has %d rows after the migration, want none", n)
	}
	if _, err = db.BumpVMGeneration(ctx, "r1", 0); !errors.Is(err, ErrConflict) {
		t.Errorf("BumpVMGeneration of a session on this server = %v, want ErrConflict", err)
	}
	r, err := db.GetRun(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Machine != "" || r.VMGeneration != 0 {
		t.Errorf("session r1 is on %q at generation %d, want this server at 0", r.Machine, r.VMGeneration)
	}
	h := mustJoinHost(t, db, testKey(t, ""))
	op := &HostOp{HostID: h.ID, Op: "list", SentAt: time.Now()}
	if err = db.RecordHostOp(ctx, op); err != nil {
		t.Fatalf("RecordHostOp on the migrated database: %v", err)
	}
}

func TestHostOpRecordAndAnswer(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	h := mustJoinHost(t, db, testKey(t, ""))
	now := time.Now()
	record := func(run domain.RunID, generation int64, op string) *HostOp {
		t.Helper()
		o := &HostOp{HostID: h.ID, RunID: run, Generation: generation, Op: op, SentAt: now}
		if err := db.RecordHostOp(ctx, o); err != nil {
			t.Fatalf("RecordHostOp(%s %s/%d): %v", op, run, generation, err)
		}
		now = now.Add(time.Millisecond)
		return o
	}
	var seqs []int64
	for _, o := range []*HostOp{
		record("r1", 1, "create"), record("r1", 1, "boot"), record("r2", 1, "create"),
		record("", 0, "list"), record("r1", 1, "save"), record("r1", 2, "create"),
	} {
		if o.ID == "" || o.State != HostOpSent {
			t.Errorf("recorded call = %+v, want an id and state sent", o)
		}
		seqs = append(seqs, o.Seq)
	}
	if want := []int64{1, 2, 1, 0, 3, 1}; !slices.Equal(seqs, want) {
		t.Errorf("sequence numbers = %v, want %v", seqs, want)
	}
	if err := db.RecordHostOp(ctx, &HostOp{HostID: "host-none", Op: "list", SentAt: now}); !errors.Is(err, ErrNotFound) {
		t.Errorf("RecordHostOp for no host = %v, want ErrNotFound", err)
	}
	if err := db.RecordHostOp(ctx, &HostOp{HostID: h.ID, RunID: "r1", Generation: 1, Op: "reboot", SentAt: now}); err == nil {
		t.Error("RecordHostOp took an unknown operation")
	}

	open, err := db.OpenHostOps(ctx, h.ID)
	if err != nil || len(open) != 6 {
		t.Fatalf("OpenHostOps = %d calls, %v; want 6", len(open), err)
	}
	if err = db.AnswerHostOp(ctx, open[0].ID, HostOpDone, "", now); err != nil {
		t.Fatalf("AnswerHostOp done: %v", err)
	}
	if err = db.AnswerHostOp(ctx, open[0].ID, HostOpFailed, "late", now); !errors.Is(err, ErrConflict) {
		t.Errorf("answering an answered call = %v, want ErrConflict", err)
	}
	if err = db.AnswerHostOp(ctx, open[1].ID, HostOpUnknown, "", now); err != nil {
		t.Fatalf("AnswerHostOp unknown: %v", err)
	}
	if err = db.AnswerHostOp(ctx, open[2].ID, HostOpFailed, "vm runtime: no room", now); err != nil {
		t.Fatalf("AnswerHostOp failed: %v", err)
	}
	if err = db.AnswerHostOp(ctx, "op-none", HostOpDone, "", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("answering no call = %v, want ErrNotFound", err)
	}
	open, err = db.OpenHostOps(ctx, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ops []string
	for _, o := range open {
		ops = append(ops, o.Op+"/"+o.State)
	}
	if want := []string{"boot/unknown", "list/sent", "save/sent", "create/sent"}; !slices.Equal(ops, want) {
		t.Errorf("open calls = %v, want %v", ops, want)
	}
	if err = db.AnswerHostOp(ctx, open[0].ID, HostOpInterrupted, "the host agent stopped during this call", now); err != nil {
		t.Errorf("answering an unknown call = %v, want it recorded", err)
	}
}

func TestBumpVMGeneration(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	r := &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Task: "t", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunQueued, Machine: "host-a"}
	if err := db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	for want := int64(1); want <= 2; want++ {
		if got, err := db.BumpVMGeneration(ctx, r.ID, want-1); err != nil || got != want {
			t.Fatalf("BumpVMGeneration from %d = %d, %v; want %d", want-1, got, err, want)
		}
	}
	if _, err := db.BumpVMGeneration(ctx, r.ID, 1); !errors.Is(err, ErrConflict) {
		t.Errorf("BumpVMGeneration from a stale generation = %v, want ErrConflict", err)
	}
	if _, err := db.BumpVMGeneration(ctx, "run-none", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("BumpVMGeneration of no session = %v, want ErrNotFound", err)
	}
	got, err := db.GetRun(ctx, r.ID)
	if err != nil || got.VMGeneration != 2 {
		t.Fatalf("GetRun = generation %d, %v; want 2", got.VMGeneration, err)
	}
	// A whole-row update made from a copy read before the bumps.
	got.Status, got.VMGeneration = domain.RunProvisioning, 0
	if err = db.UpdateRun(ctx, got); err != nil {
		t.Fatal(err)
	}
	if again, err := db.GetRun(ctx, r.ID); err != nil || again.VMGeneration != 2 {
		t.Errorf("after a whole-row update the generation is %d, %v; want 2", again.VMGeneration, err)
	}
}

func TestDeclareHostLost(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	admin := mustCreateSuperAdmin(t, db)
	other := mustCreateTeammate(t, db)
	h := mustJoinHost(t, db, testKey(t, ""))
	first := time.Now()
	if err := db.DeclareHostLost(ctx, h.ID, other.ID, first); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeclareHostLost by a collaborator = %v, want ErrConflict", err)
	}
	for _, at := range []time.Time{first, first.Add(time.Hour)} {
		if err := db.DeclareHostLost(ctx, h.ID, admin.ID, at); err != nil {
			t.Fatalf("DeclareHostLost: %v", err)
		}
	}
	got, err := db.GetHost(ctx, h.ID)
	if err != nil || got.LostAt == nil || !got.LostAt.Equal(first) {
		t.Fatalf("GetHost = lost at %v, %v; want %v", got.LostAt, err, first)
	}
	if err = db.DeclareHostLost(ctx, "host-none", admin.ID, first); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeclareHostLost of no host = %v, want ErrNotFound", err)
	}
	if err = db.RemoveHost(ctx, h.ID, admin.ID, first); err != nil {
		t.Fatal(err)
	}
	if err = db.DeclareHostLost(ctx, h.ID, admin.ID, first); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeclareHostLost of a removed host = %v, want ErrNotFound", err)
	}
}

// Pruning drops old answers but keeps open calls and the newest call of
// each run and generation, so numbering goes on after it.
func TestPruneHostOps(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	if n, err := db.PruneHostOps(ctx, time.Now()); err != nil || n != 0 {
		t.Fatalf("PruneHostOps with no host = %d, %v; want nothing", n, err)
	}
	h := mustJoinHost(t, db, testKey(t, ""))
	old, recent := time.Now().Add(-40*24*time.Hour), time.Now()
	record := func(run domain.RunID, generation int64, op, state string, at time.Time) *HostOp {
		t.Helper()
		o := &HostOp{HostID: h.ID, RunID: run, Generation: generation, Op: op, SentAt: at}
		if err := db.RecordHostOp(ctx, o); err != nil {
			t.Fatal(err)
		}
		if state != HostOpSent {
			if err := db.AnswerHostOp(ctx, o.ID, state, "", at); err != nil {
				t.Fatal(err)
			}
		}
		return o
	}
	gone := []*HostOp{
		record("r1", 1, "create", HostOpDone, old), record("r1", 1, "boot", HostOpFailed, old),
		record("", 0, "list", HostOpDone, old),
	}
	kept := []*HostOp{
		record("r1", 1, "save", HostOpDone, old), record("r1", 2, "create", HostOpDone, old),
		record("r2", 1, "create", HostOpUnknown, old), record("r2", 1, "boot", HostOpDone, recent),
		record("", 0, "list", HostOpDone, recent),
	}
	n, err := db.PruneHostOps(ctx, time.Now().Add(-30*24*time.Hour))
	if err != nil || n != int64(len(gone)) {
		t.Fatalf("PruneHostOps = %d, %v; want %d", n, err, len(gone))
	}
	for _, o := range gone {
		var left int
		mustScan(t, db, &left, `SELECT COUNT(*) FROM host_ops WHERE id = ?`, o.ID)
		if left != 0 {
			t.Errorf("%s %s/%d seq %d was kept", o.Op, o.RunID, o.Generation, o.Seq)
		}
	}
	for _, o := range kept {
		var left int
		mustScan(t, db, &left, `SELECT COUNT(*) FROM host_ops WHERE id = ?`, o.ID)
		if left != 1 {
			t.Errorf("%s %s/%d seq %d was pruned", o.Op, o.RunID, o.Generation, o.Seq)
		}
	}
	if next := record("r1", 1, "restore", HostOpSent, recent); next.Seq != 4 {
		t.Errorf("seq after pruning = %d, want 4", next.Seq)
	}
}
