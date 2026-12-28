package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v126 adds runs.machine and runs.vm_generation: every session of an
// existing database, a spare included, is on this server at generation 0,
// read through visible_runs as well as through the table.
func TestRunMachineMigrationFromV125(t *testing.T) {
	t.Parallel()
	const previous = 125
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	seed := []string{`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at, spare)
			VALUES ('r-spare', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-spare', 'w', 1, 1);`}
	visible := map[domain.RunID]domain.RunStatus{}
	for _, status := range domain.AllRunStatuses {
		id := "r-" + string(status)
		seed = append(seed, fmt.Sprintf(`
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('%[1]s', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', '%[2]s', 'b-%[1]s', 'w', 1);`, id, status))
		visible[domain.RunID(id)] = status
	}
	if _, err := raw.Exec(strings.Join(seed, ""), testKey(t, "")); err != nil {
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
	onThisServer := func(handle string, r *domain.Run) {
		t.Helper()
		if r.Machine != "" || r.VMGeneration != 0 {
			t.Errorf("%s: session %s is on machine %q at generation %d; want this server at 0", handle, r.ID, r.Machine, r.VMGeneration)
		}
	}
	for handle, d := range map[string]*DB{"visible_runs": db, "runs": db.WithSpares()} {
		for id, status := range visible {
			r, getErr := d.GetRun(ctx, id)
			if getErr != nil {
				t.Fatalf("%s: GetRun(%s): %v", handle, id, getErr)
			}
			if r.Status != status {
				t.Errorf("%s: session %s has status %s; want %s", handle, id, r.Status, status)
			}
			onThisServer(handle, r)
		}
		listed, listErr := d.ListRunsByWorkspace(ctx, "w1")
		if listErr != nil {
			t.Fatalf("%s: ListRunsByWorkspace: %v", handle, listErr)
		}
		want := len(visible)
		if d.spares {
			want++
		}
		if len(listed) != want {
			t.Errorf("%s: listed %d sessions; want %d", handle, len(listed), want)
		}
		for _, r := range listed {
			onThisServer(handle, r)
		}
	}
	if _, spareErr := db.GetRun(ctx, "r-spare"); !errors.Is(spareErr, ErrNotFound) {
		t.Errorf("visible_runs: GetRun(r-spare) = %v; want not found", spareErr)
	}
	spare, err := db.WithSpares().GetRun(ctx, "r-spare")
	if err != nil {
		t.Fatalf("runs: GetRun(r-spare): %v", err)
	}
	onThisServer("runs", spare)
}

// A session created on a machine reads back with it through both handles,
// and a whole-row update does not move it.
func TestRunMachineIsWrittenOnceAtCreation(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	r := &domain.Run{
		WorkspaceID: w.ID, MemberID: m.ID, Task: "fix the auth bug", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunQueued, Machine: "host-a", VMGeneration: 3,
	}
	if err := db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	local := mustCreateRun(t, db, w.ID, m.ID, domain.RunQueued)
	placed := func(d *DB, id domain.RunID, machine string, generation int64) {
		t.Helper()
		got, err := d.GetRun(ctx, id)
		if err != nil {
			t.Fatalf("GetRun(%s): %v", id, err)
		}
		if got.Machine != machine || got.VMGeneration != generation {
			t.Errorf("session %s is on machine %q at generation %d; want %q at %d", id, got.Machine, got.VMGeneration, machine, generation)
		}
	}
	for _, d := range []*DB{db, db.WithSpares()} {
		placed(d, r.ID, "host-a", 3)
		placed(d, local.ID, "", 0)
	}
	r.Machine, r.VMGeneration, r.Status = "host-b", 9, domain.RunProvisioning
	if err := db.UpdateRun(ctx, r); err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	placed(db, r.ID, "host-a", 3)
}
