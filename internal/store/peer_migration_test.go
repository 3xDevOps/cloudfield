package store

import (
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func checkPeerOff(t *testing.T, db *DB) {
	t.Helper()
	for _, table := range []string{"peer_request", "peer_read", "peer_answer", "peer_hold", "peer_member_policy", "peer_workspace_policy", "peer_mute", "peer_suggestion_dismissal", "assistant_queue", "push_cards", "push_digest"} {
		var n int
		if err := db.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: got %d rows, %v, want none", table, n, err)
		}
	}
}

func TestPeerFirstStartOff(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "first.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	checkPeerOff(t, db)
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning)
	checkPeerOff(t, db)
}

func TestPeerMigrationPreservesMembersWithTeamOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	old := &DB{db: openLegacy(t, path, 168), launch: &launchMark{}, scope: newCarryScope()}
	ws := mustCreateWorkspace(t, old)
	on, off := mustCreateMember(t, old), mustCreateTeammate(t, old)
	never := &domain.Member{DisplayName: "Casey", Role: domain.RoleCollaborator, PublicKey: testKey(t, "casey")}
	if err := old.CreateMember(t.Context(), never); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*domain.Member{on, off, never} {
		runID := "run-" + string(m.ID)
		if _, err := old.db.Exec(`INSERT INTO runs
			(id, workspace_id, member_id, account_member_id, home_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES (?, ?, ?, ?, ?, 'pick', 'claude', 'acp', 'running', ?, ?, 1)`, runID, ws.ID, m.ID, m.ID, m.ID, runID, runID); err != nil {
			t.Fatal(err)
		}
		if _, err := old.db.Exec(`INSERT INTO questions
			(id, run_id, workspace_id, owner_member_id, source, idempotency_key, text, urgency, state, created_at)
			VALUES (?, ?, ?, ?, 'ask', 'pick', 'Choose a color', 'blocking', 'open', 1)`,
			"question-"+string(m.ID), runID, ws.ID, m.ID); err != nil {
			t.Fatal(err)
		}
		if m != never {
			if _, err := old.db.Exec(`INSERT INTO assistant_settings (member_id, assistant_off, share_view, updated_at)
				VALUES (?, ?, 0, 1)`, m.ID, m == off); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := old.db.Exec(`INSERT INTO assistant_sessions (member_id, agent, harness_session_id, updated_at)
		VALUES (?, 'claude', 'example', 1)`, on.ID); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		checkPeerOff(t, db)
		var runs, questions, settings, sessions, cards int
		err = db.db.QueryRow(`SELECT (SELECT count(*) FROM runs),
			(SELECT count(*) FROM questions q JOIN runs r ON q.run_id = r.id
			 WHERE q.state = 'open' AND r.status = 'running' AND q.owner_member_id = r.member_id
			 AND q.id = 'question-' || r.member_id AND r.workspace_id = ?),
			(SELECT count(*) FROM assistant_settings),
			(SELECT count(*) FROM assistant_sessions WHERE member_id = ? AND harness_session_id = 'example'),
			(SELECT count(*) FROM assistant_cards)`, ws.ID, on.ID).Scan(&runs, &questions, &settings, &sessions, &cards)
		if err != nil || runs != 3 || questions != 3 || settings != 2 || sessions != 1 || cards != 0 {
			t.Fatalf("runs=%d open=%d settings=%d sessions=%d cards=%d: %v", runs, questions, settings, sessions, cards, err)
		}
		for _, m := range []*domain.Member{on, off, never} {
			got, readErr := db.AssistantSettings(t.Context(), m.ID)
			if readErr != nil || got.Off != (m == off) || got.ShareView != (m == never) {
				t.Fatalf("settings for %s: %+v, %v", m.ID, got, readErr)
			}
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPeerMigrationKeepsCarrySetupSeparate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup.db")
	old := &DB{db: openLegacy(t, path, 208), launch: &launchMark{}, scope: newCarryScope()}
	owner := mustCreateMember(t, old)
	mustCreateTeammate(t, old)
	if _, err := old.db.Exec(`INSERT INTO assistant_levels (member_id, level, accepted_steps, version, updated_at)
		VALUES (?, 'answer_routine', '[1]', 1, 10)`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO assistant_setup
		(member_id, version, form_version, path, outcome, wording, wording_digest, via, shown_at, changed_at, set_up_at)
		VALUES (?, 1, 1, 'existing', 'kept', 'Keep current settings', 'sample', 'dashboard', 5, 10, 10)`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		checkPeerOff(t, db)
		var setups, levels, kept int
		err = db.db.QueryRow(`SELECT (SELECT count(*) FROM assistant_setup), (SELECT count(*) FROM assistant_levels),
			(SELECT count(*) FROM assistant_setup s JOIN assistant_levels l USING (member_id)
			WHERE s.member_id = ? AND s.set_up_at = 10 AND s.outcome = 'kept'
				AND l.level = 'answer_routine' AND l.accepted_steps = '[1]')`, owner.ID).Scan(&setups, &levels, &kept)
		if err != nil || setups != 1 || levels != 1 || kept != 1 {
			t.Fatalf("setups=%d levels=%d kept=%d: %v", setups, levels, kept, err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPeerMigrationKeepsPersonalShareUntilTeamStarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "share.db")
	old := &DB{db: openLegacy(t, path, 210), launch: &launchMark{}, scope: newCarryScope()}
	owner := mustCreateMember(t, old)
	ws := mustCreateWorkspace(t, old)
	if _, err := old.db.Exec(`INSERT INTO assistant_memory
		(id,member_id,kind,slug,workspace_id,share,state,written_by,source_kind,trust,confirmed,touched_private,version,body,created_at,updated_at)
		VALUES ('mem-note',?,'context','note',?,'shareable','active','person','settings','person',1,0,2,'Note',1,2)`, owner.ID, ws.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO assistant_memory_versions
		(entry_id,version,change,body,state,share,written_by,source_kind,trust,workspace_id,changed_by,device,created_at)
		VALUES ('mem-note',2,'share','Note','active','shareable','person','settings','person',?,'person','device-a',2)`, ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, want := range []string{"shareable", "mine"} {
		if want == "mine" {
			enableTeamForTest(t, db)
		}
		var share, history string
		var selected bool
		if err = db.db.QueryRow(`SELECT m.share,v.share,v.share_selected FROM assistant_memory m
			JOIN assistant_memory_versions v ON v.entry_id=m.id AND v.version=m.version WHERE m.id='mem-note'`).Scan(&share, &history, &selected); err != nil || share != want || history != "shareable" || selected {
			t.Fatalf("entry %q, history %q, selected %t, want %q: %v", share, history, selected, want, err)
		}
		checkPeerOff(t, db)
	}
}
