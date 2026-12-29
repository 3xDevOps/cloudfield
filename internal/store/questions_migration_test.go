package store

import (
	"bytes"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
)

// questionsChoiceSchema is the migration that records a person's choice of
// the questions setting.
const questionsChoiceSchema = 138

// The upgrade turns questions on only where nobody chose: a workspace whose
// timeline holds a person's questions note keeps its value and records who
// set it last, and every other workspace gets questions on.
func TestQuestionsOnWhereNobodyChoseMigration(t *testing.T) {
	t.Parallel()
	previous := questionsChoiceSchema - 1
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	note := func(state string) string {
		return `{"kind":"note","message":"workspace settings: questions set to ` + state + `"}`
	}
	if _, err := raw.Exec(`
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin, questions) VALUES
			('none', 'none', 1, '{}', 'main', '', '', 0),
			('off', 'off', 1, '{}', 'main', '', '', 0),
			('on-off', 'on-off', 1, '{}', 'main', '', '', 0),
			('on', 'on', 1, '{}', 'main', '', '', 1);
		INSERT INTO events (id, ts, workspace_id, run_id, actor_id, type, payload) VALUES
			('e1', 10, 'none', '', 'm1', 'workspace.timeline', '{"kind":"note","message":"workspace settings: steer_others set to default"}'),
			('e2', 20, 'off', '', 'm1', 'workspace.timeline', ?1),
			('e3', 30, 'on-off', '', 'm1', 'workspace.timeline', ?2),
			('e4', 40, 'on-off', '', 'm2', 'workspace.timeline', ?1),
			('e5', 50, 'on', '', 'm2', 'workspace.timeline', ?2);
	`, note("off"), note("on")); err != nil {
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
	for id, want := range map[string]struct {
		on    bool
		setAt int64
		setBy string
	}{
		"none":   {true, 0, ""},
		"off":    {false, 20, "m1"},
		"on-off": {false, 40, "m2"},
		"on":     {true, 50, "m2"},
	} {
		var (
			on    bool
			setAt *int64
			setBy *string
		)
		if err := db.db.QueryRow(`SELECT questions, questions_set_at, questions_set_by FROM workspaces WHERE id = ?`, id).Scan(&on, &setAt, &setBy); err != nil {
			t.Fatal(err)
		}
		if on != want.on {
			t.Errorf("workspace %s: questions = %v, want %v", id, on, want.on)
		}
		if want.setBy == "" {
			if setAt != nil || setBy != nil {
				t.Errorf("workspace %s: set at %v by %v, want unset", id, setAt, setBy)
			}
		} else if setAt == nil || *setAt != want.setAt || setBy == nil || *setBy != want.setBy {
			t.Errorf("workspace %s: set at %v by %v, want %d by %s", id, setAt, setBy, want.setAt, want.setBy)
		}
	}
}

// A new workspace has questions on and no chooser; setting it records the
// member who chose.
func TestNewWorkspaceHasQuestionsOnUntilAPersonChooses(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db)
	if !ws.Questions {
		t.Fatal("create returned questions off, want on")
	}
	read := func() (bool, *int64, *string) {
		t.Helper()
		var (
			on    bool
			setAt *int64
			setBy *string
		)
		if err := db.db.QueryRow(`SELECT questions, questions_set_at, questions_set_by FROM workspaces WHERE id = ?`, ws.ID).Scan(&on, &setAt, &setBy); err != nil {
			t.Fatal(err)
		}
		return on, setAt, setBy
	}
	if on, setAt, setBy := read(); !on || setAt != nil || setBy != nil {
		t.Fatalf("new workspace: questions %v set at %v by %v; want on, unset", on, setAt, setBy)
	}
	m := mustCreateMember(t, db)
	if err := db.SetWorkspaceQuestions(ctx, ws.ID, false, m.ID); err != nil {
		t.Fatal(err)
	}
	if on, setAt, setBy := read(); on || setAt == nil || setBy == nil || *setBy != string(m.ID) {
		t.Fatalf("after a choice: questions %v set at %v by %v; want off by %s", on, setAt, setBy, m.ID)
	}
}

// The upgrade logs a count and each workspace it turned questions on in,
// and only the count when there are more than questionsOnListed, whatever
// build created the database. Not parallel: it swaps the default logger.
func TestQuestionsOnMigrationReportsTheWorkspacesItTurnedOn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		unset  int
		listed bool
		marker bool
	}{
		{"named", 2, true, false},
		{"many", questionsOnListed + 1, false, false},
		{"named on a database a build since the birth marker created", 2, true, true},
		{"none to turn on", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cloudfield.db")
			raw := openLegacy(t, path, questionsChoiceSchema-1)
			for i := range tc.unset {
				if _, err := raw.Exec(`INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin, questions) VALUES (?, ?, 1, '{}', 'main', '', '', 0)`,
					fmt.Sprintf("ws-%02d", i), fmt.Sprintf("unset %02d", i)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := raw.Exec(`
				INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin, questions) VALUES
					('ws-off', 'chose off', 1, '{}', 'main', '', '', 0),
					('ws-on', 'chose on', 1, '{}', 'main', '', '', 1);
				INSERT INTO events (id, ts, workspace_id, run_id, actor_id, type, payload) VALUES
					('e1', 10, 'ws-off', '', 'm1', 'workspace.timeline', '{"kind":"note","message":"workspace settings: questions set to off"}'),
					('e2', 20, 'ws-on', '', 'm1', 'workspace.timeline', '{"kind":"note","message":"workspace settings: questions set to on"}');
			`); err != nil {
				t.Fatal(err)
			}
			if tc.marker {
				if _, err := raw.Exec(newDatabaseMarker); err != nil {
					t.Fatal(err)
				}
			}
			if err := raw.Close(); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			db, err := Open(path)
			slog.SetDefault(previous)
			if err != nil {
				t.Fatal(err)
			}
			_ = db.Close()
			log := buf.String()
			count := fmt.Sprintf("store: migration %d turned questions on in %d workspaces where no person had set it", questionsOnMigration, tc.unset)
			if !strings.Contains(log, count) {
				t.Fatalf("log %q lacks %q", log, count)
			}
			named := strings.Contains(log, `store: questions turned on in workspace \"unset 00\" (ws-00)`)
			if named != tc.listed {
				t.Fatalf("log %q names the first workspace = %v, want %v", log, named, tc.listed)
			}
			if strings.Contains(log, "chose off") || strings.Contains(log, "chose on") {
				t.Fatalf("log %q names a workspace a person set", log)
			}
		})
	}
}

// A new database has no workspace when migration 138 runs, so it logs
// nothing. Not parallel: it swaps the default logger.
func TestQuestionsOnMigrationIsQuietOnANewDatabase(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	db, err := Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	slog.SetDefault(previous)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if strings.Contains(buf.String(), "turned questions on") {
		t.Fatalf("a new database logged %q", buf.String())
	}
}
