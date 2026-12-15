//go:build integration

package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// TestIntegrationAFirstStartDrainsOldKeptSandboxes starts this server on the
// data directory of the release before it, which kept the sandboxes of two
// closed sessions, frozen, with their rows and records in its form: one
// checkout holds a file written after the close's commit, the other a
// stash. The server answers with both sandboxes waiting and nothing
// removed, then saves and removes one sandbox at a time. The file reaches
// its branch and its checkout goes; the stash keeps its checkout, listed as
// kept.
func TestIntegrationAFirstStartDrainsOldKeptSandboxes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	env := newChaosEnv(ctx, t)
	ctrl, _ := env.connect(t)
	launch := func(task string) protocol.Run {
		t.Helper()
		var launched protocol.RunResult
		if err := ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(env.ws.ID), Task: task, Harness: "fake", Mode: string(domain.LaunchTUI),
		}, &launched); err != nil {
			t.Fatalf("run.launch: %v", err)
		}
		env.sweepContainer(t, launched.Run.ID)
		return launched.Run
	}
	saved, stashed := launch("drain saves"), launch("drain keeps")
	runs := []protocol.Run{saved, stashed}
	checkout := func(r protocol.Run) string { return filepath.Join(env.dataDir, "checkouts", r.ID) }
	record := func(r protocol.Run) string { return filepath.Join(env.dataDir, "scheduler", r.ID+".json") }
	for _, r := range runs {
		for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if got, _ := os.ReadFile(filepath.Join(checkout(r), "progress.txt")); string(got) == "partial work\n" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the agent of %s never wrote its work", r.ID)
			}
		}
	}
	env.hardKill(t)

	// What the older server's close left: a frozen container, the record
	// marked kept, and the row ended with the retained reason at schema
	// v162, before the migration that rewrites it.
	writeFile(t, filepath.Join(checkout(stashed), "parked.txt"), "parked\n")
	runGit(t, checkout(stashed), nil, "-c", "safe.directory=*", "add", "parked.txt")
	runGit(t, checkout(stashed), nil, "-c", "safe.directory=*", "-c", "user.name=Agent", "-c", "user.email=agent@localhost", "stash", "-q")
	db, err := storetest.Open(filepath.Join(env.dataDir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, r := range runs {
		if out, pauseErr := exec.Command("docker", "pause", containerName(r.ID)).CombinedOutput(); pauseErr != nil {
			t.Fatalf("docker pause %s: %v (%s)", r.ID, pauseErr, out)
		}
		row, getErr := db.GetRun(ctx, domain.RunID(r.ID))
		if getErr != nil {
			t.Fatal(getErr)
		}
		if _, err = db.FinishRunByMember(ctx, row.ID, domain.RunMerged, "closed; retained container", "", row.StartedAt, &now); err != nil {
			t.Fatal(err)
		}
		var sc map[string]any
		data, readErr := os.ReadFile(record(r))
		if readErr == nil {
			readErr = json.Unmarshal(data, &sc)
		}
		if id, _ := sc["container_id"].(string); readErr != nil || id == "" {
			t.Fatalf("the record of %s: %v %v", r.ID, sc, readErr)
		}
		sc["paused"], sc["retained"], sc["retained_until"] = true, true, now.Add(30*24*time.Hour)
		if data, err = json.Marshal(sc); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(record(r), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", filepath.Join(env.dataDir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Migrations run from the highest version applied, so v163 runs again
	// only with every later one undone.
	// A column another column's CHECK names is dropped after that column.
	if _, err = raw.Exec(`
ALTER TABLE questions DROP COLUMN answer_checkout_observed_at;
ALTER TABLE questions DROP COLUMN answer_out_of_date;
ALTER TABLE questions DROP COLUMN answer_checkout_dirty;
ALTER TABLE questions DROP COLUMN answer_checkout;
ALTER TABLE questions DROP COLUMN pictures_requested_at;
ALTER TABLE questions DROP COLUMN pictures_requested_by;
ALTER TABLE questions DROP COLUMN pictures_requested_by_name;
ALTER TABLE questions DROP COLUMN pictures_requested_key;
ALTER TABLE questions DROP COLUMN pictures_requested_version;
DROP TABLE question_keys;
DROP TABLE question_versions;
ALTER TABLE questions DROP COLUMN deadline_minutes;
ALTER TABLE questions DROP COLUMN answer_key;
ALTER TABLE questions DROP COLUMN answer_version;
ALTER TABLE questions DROP COLUMN answer_words;
ALTER TABLE questions DROP COLUMN answer_option;
ALTER TABLE questions DROP COLUMN answer_kind;
ALTER TABLE questions DROP COLUMN group_name;
ALTER TABLE questions DROP COLUMN group_id;
ALTER TABLE questions DROP COLUMN version;
ALTER TABLE runs DROP COLUMN last_used_at;
ALTER TABLE workspaces DROP COLUMN branch_prefix;
DELETE FROM schema_migrations WHERE version >= 163`); err != nil {
		t.Fatal(err)
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	env.log = &logs
	env.start(t, "--poll-interval", "30s")
	ctrl, _ = env.connect(t)
	get := func(r protocol.Run) protocol.Run {
		t.Helper()
		var got protocol.RunResult
		if callErr := ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: r.ID}, &got); callErr != nil {
			t.Fatalf("run.get %s: %v", r.ID, callErr)
		}
		return got.Run
	}
	waiting := func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxEnding && r.Sandbox.Step == protocol.SandboxStepWaitToSave
	}
	for deadline := time.Now().Add(10 * time.Second); !waiting(get(saved)) || !waiting(get(stashed)); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after the start the sessions read %+v and %+v, want both waiting to save their work", get(saved).Sandbox, get(stashed).Sandbox)
		}
	}
	for _, r := range runs {
		if got := get(r); got.Status != string(domain.RunMerged) || got.Reason != "closed" {
			t.Errorf("session %s reads %s %q, want merged and closed", r.ID, got.Status, got.Reason)
		}
		if out, inspectErr := exec.Command("docker", "inspect", "-f", "{{.State.Paused}}", containerName(r.ID)).Output(); inspectErr != nil || strings.TrimSpace(string(out)) != "true" {
			t.Errorf("before any pass the container of %s is paused %q, %v; want it as the older server left it", r.ID, out, inspectErr)
		}
		for _, path := range []string{checkout(r), record(r)} {
			if _, statErr := os.Stat(path); statErr != nil {
				t.Errorf("before any pass %s: %v", path, statErr)
			}
		}
	}

	// Reads alternate between the sessions: an end seen at the reads before
	// and after a read of the other ran through that read too.
	running := func(r protocol.Run) bool {
		return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxEnding && r.Sandbox.Step != protocol.SandboxStepWaitToSave
	}
	var before [2]bool
	ended := map[string]protocol.Run{}
	for i, deadline := 0, time.Now().Add(2*time.Minute); len(ended) < len(runs); i++ {
		got := get(runs[i%2])
		on := running(got)
		if on && before[0] && before[1] {
			t.Fatal("both sessions' ends saved and removed their sandboxes at once")
		}
		before = [2]bool{before[1], on}
		if got.Sandbox != nil && got.Sandbox.State == protocol.SandboxNone {
			ended[got.ID] = got
		}
		if time.Now().After(deadline) {
			t.Fatalf("two minutes after the start the sessions read %+v and %+v, want both sandboxes removed", get(saved).Sandbox, get(stashed).Sandbox)
		}
		time.Sleep(100 * time.Millisecond)
	}

	for _, r := range runs {
		if out, inspectErr := exec.Command("docker", "inspect", "-f", "{{.Id}}", containerName(r.ID)).CombinedOutput(); inspectErr == nil {
			t.Errorf("container %s of the drained session %s is still listed", strings.TrimSpace(string(out)), r.ID)
		}
		if _, statErr := os.Stat(record(r)); !os.IsNotExist(statErr) {
			t.Errorf("the record of the drained session %s: %v, want it removed", r.ID, statErr)
		}
		head := env.fetchBranch(t, r.Branch)
		if !strings.HasPrefix(head.message, "cloudfield:") || head.files["progress.txt"] != "partial work\n" {
			t.Errorf("branch %s ends at %q with progress.txt %q, want the drain's commit of the agent's work", r.Branch, head.message, head.files["progress.txt"])
		}
	}
	if refusals := ended[saved.ID].PublishRefusals; len(refusals) != 0 {
		t.Errorf("session %s lists %+v, want nothing kept", saved.ID, refusals)
	}
	if _, err = os.Stat(checkout(saved)); !os.IsNotExist(err) {
		t.Errorf("the checkout of %s, all its work on its branch: %v, want it removed", saved.ID, err)
	}
	if refusals := ended[stashed.ID].PublishRefusals; len(refusals) != 1 || !refusals[0].Kept || !strings.Contains(refusals[0].Error, "a stash") {
		t.Errorf("session %s lists %+v, want its checkout kept for the stash", stashed.ID, refusals)
	}
	if list := runGit(t, checkout(stashed), nil, "-c", "safe.directory=*", "stash", "list"); list == "" {
		t.Error("the checkout kept for its stash has no stash")
	}

	env.stop()
	if said := logs.String(); strings.Count(said, "ended sessions left sandboxes and checkouts") != 1 || !strings.Contains(said, "sandboxes=2") || !strings.Contains(said, "containers=2") {
		t.Errorf("the server did not say once that it found two sandboxes to save and remove:\n%s", said)
	}
}
