package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v123 rebuilds run_auto_allow to take source steer-lost: every row of an
// existing database survives as it was, the table still checks its values,
// and a session's rows still go with it.
func TestSteerLostSourceMigrationFromV122(t *testing.T) {
	t.Parallel()
	const previous = 122
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	seed := []string{`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');`}
	var want []string
	for _, state := range []string{"on", "off"} {
		for i, source := range []string{"card", "launch", "settings", "handoff"} {
			id := fmt.Sprintf("r-%s-%s", state, source)
			client := []string{"dashboard", "cli", "connector", ""}[i]
			seed = append(seed, fmt.Sprintf(`
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('%[1]s', 'w1', 'm1', 'a', 'claude', 'acp', 'running', 'b', 'w', 1);
		INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client) VALUES ('%[1]s', '%[2]s', 'm1', %[3]d, '%[4]s', '%[5]s');`,
				id, state, i+1, source, client))
			want = append(want, fmt.Sprintf("%s %s m1 %d %s %s", id, state, i+1, source, client))
		}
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
	rows, err := db.db.Query(`SELECT run_id, state, set_by, set_at, source, client FROM run_auto_allow ORDER BY run_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id, state, setBy, source, client string
		var at int
		if err := rows.Scan(&id, &state, &setBy, &at, &source, &client); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s %s %s %d %s %s", id, state, setBy, at, source, client))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows after the migration:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := db.db.Exec(`UPDATE run_auto_allow SET state = 'off', source = 'steer-lost', client = '' WHERE run_id = 'r-on-card'`); err != nil {
		t.Fatalf("a steer-lost row: %v", err)
	}
	for _, bad := range []string{`UPDATE run_auto_allow SET source = 'bogus' WHERE run_id = 'r-on-launch'`,
		`UPDATE run_auto_allow SET state = 'maybe' WHERE run_id = 'r-on-launch'`,
		`UPDATE run_auto_allow SET client = 'bogus' WHERE run_id = 'r-on-launch'`,
		`INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client) VALUES ('no-such-run', 'on', 'm1', 1, 'card', 'cli')`} {
		if _, err := db.db.Exec(bad); err == nil {
			t.Errorf("the rebuilt table took %s", bad)
		}
	}
	if _, err := db.db.Exec(`DELETE FROM runs WHERE id = 'r-off-card'`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM run_auto_allow WHERE run_id = 'r-off-card'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows of a deleted session = %d, %v", n, err)
	}
}

func TestAutoAllowMigrationFromV160(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 160)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, tailnet_login, color, role, created_at)
			VALUES ('m1', 'Ada', 'ada@example.com', '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, home_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'm1', 'm1', 't', 'claude', 'acp', 'running', 'b', 'w', 1);
		INSERT INTO member_auto_allow (member_id, set_at, source, client) VALUES ('m1', 2, 'card', 'dashboard');`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if r, err := db.GetRun(t.Context(), "r1"); err != nil || r.PromptPolicy != "" {
		t.Fatalf("legacy session = %+v, %v", r, err)
	}
	if got, err := db.LaunchPrompts(t.Context(), "m1"); err != nil || got != "" {
		t.Fatalf("legacy member received a launch override = %q, %v", got, err)
	}
	want := AutoAllow{From: domain.AutoAllowMember, AutoAllowRow: AutoAllowRow{On: true, SetBy: "m1",
		SetAt: time.Unix(0, 2).UTC(), Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}}
	if got, err := db.RunAutoAllow(t.Context(), "r1"); err != nil || got != want {
		t.Fatalf("migrated choice = %+v, %v, want %+v", got, err, want)
	}
}
