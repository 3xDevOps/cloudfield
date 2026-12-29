package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A session keeps one outcome however the knowledge switch moves: a note
// written before the switch is rewritten in place, a session that reports
// first with the switch on gets a session outcome only in the knowledge
// store, reaching what the session reaches, and keeps it after the switch
// goes off; deleting that session purges it as it purges an outcome note.
func TestSessionOutcomeFollowsTheSwitch(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	lib := &domain.Workspace{Name: "lib"}
	if err := db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	ada := mustCreateMember(t, db)
	noted, later := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning), mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	if err := db.SetRunRepos(ctx, later.ID, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	report := func(run *domain.Run, summary, key string) *CoordReport {
		t.Helper()
		r := &CoordReport{WorkspaceID: w.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess, Summary: summary, IdempotencyKey: key}
		if err := db.AppendCoordReport(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	switchTo := func(on bool) {
		t.Helper()
		if err := db.SetWorkspaceKnowledge(ctx, w.ID, on); err != nil {
			t.Fatal(err)
		}
	}
	memoryOf := func(run *domain.Run) []string {
		t.Helper()
		return columnIDs(t, db, `SELECT body FROM memory WHERE run_id = ?`, run.ID)
	}

	first := report(noted, "Heron first", "n1")
	switchTo(true)
	if second := report(noted, "Heron second", "n2"); second.OutcomeNote.ID != first.OutcomeNote.ID || !second.OutcomeNote.Rewritten {
		t.Errorf("report after the switch = %+v; want note %s rewritten", second.OutcomeNote, first.OutcomeNote.ID)
	}
	if got := memoryOf(noted); !slices.Equal(got, []string{"Heron second"}) {
		t.Errorf("notes of the session noted before the switch = %v; want its one note rewritten", got)
	}

	third := report(later, "Heron third", "l1")
	if third.OutcomeNote != (OutcomeNote{}) || len(memoryOf(later)) != 0 {
		t.Errorf("report with the switch on wrote note %+v, notes %v; want none", third.OutcomeNote, memoryOf(later))
	}
	search := func(workspaces []domain.WorkspaceID) []*KnowledgeItem {
		t.Helper()
		items, err := db.SearchKnowledge(ctx, KnowledgeQuery{Workspace: w.ID, Workspaces: workspaces, Words: "heron", Sessions: true, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	if got := search([]domain.WorkspaceID{w.ID}); len(got) != 1 || got[0].ID != first.OutcomeNote.ID {
		t.Errorf("session search reaching only %s = %v; want only the note, the later session mounts lib", w.Name, got)
	}
	found := search([]domain.WorkspaceID{w.ID, lib.ID})
	if len(found) != 2 {
		t.Fatalf("session search reaching both = %d items; want 2", len(found))
	}
	item := found[0]
	if item.ID == first.OutcomeNote.ID {
		item = found[1]
	}
	if item.NoteKind != MemoryOutcome || item.Type != KnowledgeFact || item.Trust != KnowledgeTrustAgent || item.Version != 1 ||
		item.OwnerID != ada.ID || item.Current.AuthorID != ada.ID || item.Current.Harness != "claude" || item.Current.RunID != later.ID ||
		item.Current.Source != MemoryFromReport || item.Current.SourceRef != third.ID || item.Current.Title != "success: Heron third" {
		t.Errorf("session outcome = %+v; want version 1 of an agent knowledge outcome from the later session's report", item)
	}

	switchTo(false)
	report(later, "Heron fourth", "l2")
	if len(memoryOf(later)) != 0 {
		t.Errorf("notes after the switch went off = %v; want none, the session already has its outcome", memoryOf(later))
	}
	bodies := map[string]string{}
	for _, got := range search(nil) {
		bodies[got.ID] = got.Current.Body
	}
	if len(bodies) != 2 || bodies[first.OutcomeNote.ID] != "Heron second" || bodies[item.ID] != "Heron fourth" {
		t.Errorf("session search = %v; want each session once at its latest report", bodies)
	}

	for id, want := range map[string]string{
		item.ID:              item.ID + " is a session outcome; only its session's reports change it",
		first.OutcomeNote.ID: first.OutcomeNote.ID + " is a team memory note; change it with cloudfield memory",
	} {
		if _, err := db.InvalidateKnowledge(ctx, w.ID, id, KnowledgeActive, ada.ID, ada.ID, ""); !errors.Is(err, ErrConflict) || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("withdrawing %s = %v; want a conflict ending %q", id, err, want)
		}
	}

	if err := db.DeleteRun(ctx, later.ID); err != nil {
		t.Fatal(err)
	}
	if got := columnIDs(t, db, `SELECT item_id FROM knowledge_versions WHERE item_id = ?`, item.ID); len(got) != 0 {
		t.Errorf("versions of the deleted session's outcome = %v; want none", got)
	}
	if got := columnIDs(t, db, `SELECT item_id FROM knowledge_purges WHERE reason = 'session deleted' AND run_id = ?`, later.ID); !slices.Equal(got, []string{item.ID}) {
		t.Errorf("purge tombstones = %v; want the session outcome", got)
	}
}

// Removing the note that replaced a session's outcome note brings the
// outcome note back only while the session has no later outcome: once a
// report with the switch on gave it a session outcome, the old note stays
// replaced and session search returns the newer outcome alone.
func TestReplacedOutcomeNoteStaysReplacedBehindASessionOutcome(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	report := func(summary, key string) {
		t.Helper()
		if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: w.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess,
			Summary: summary, IdempotencyKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	report("Osprey first", "o1")
	note := columnIDs(t, db, `SELECT id FROM memory WHERE run_id = ?`, run.ID)
	if len(note) != 1 {
		t.Fatalf("notes of the session = %v; want its outcome note", note)
	}
	replacement := &Memory{WorkspaceID: w.ID, Kind: MemoryGotcha, Source: MemoryFromMember, AuthorID: ada.ID, Body: "Osprey replaced"}
	if _, _, err := db.SupersedeMemory(ctx, note[0], replacement, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SetWorkspaceKnowledge(ctx, w.ID, true); err != nil {
		t.Fatal(err)
	}
	report("Osprey second", "o2")
	outcome := columnIDs(t, db, `SELECT i.id FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = 1
		WHERE v.run_id = ? AND i.note_kind = 'outcome' AND i.id NOT IN (SELECT id FROM memory)`, run.ID)
	if len(outcome) != 1 {
		t.Fatalf("session outcomes no note made = %v; want one", outcome)
	}
	if err := db.DeleteMemory(ctx, w.ID, replacement.ID, ada.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "osprey", Sessions: true}); !slices.Equal(got, outcome) {
		t.Errorf("session search = %v; want only the session outcome %v", got, outcome)
	}
	if got := columnIDs(t, db, `SELECT id FROM memory WHERE run_id = ? AND invalid_at IS NULL`, run.ID); len(got) != 0 {
		t.Errorf("live notes of the session = %v; want its old outcome note still replaced", got)
	}
}

// The knowledge switch decides where a first outcome goes as it stands in
// the transaction that finalizes the report: a trigger turns it on there,
// after the report was prepared with it off.
func TestFirstOutcomeFollowsTheSwitchAtFinalization(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER test_switch_on AFTER UPDATE OF state ON coord_reports
		BEGIN UPDATE workspaces SET knowledge = 1; END`); err != nil {
		t.Fatal(err)
	}
	if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: w.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess,
		Summary: "Kestrel landed", IdempotencyKey: "k1"}); err != nil {
		t.Fatal(err)
	}
	if got := columnIDs(t, db, `SELECT id FROM memory WHERE run_id = ?`, run.ID); len(got) != 0 {
		t.Errorf("notes of the session = %v; want none, the switch was on when the report was finalized", got)
	}
	if got := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "kestrel", Sessions: true}); len(got) != 1 {
		t.Errorf("session search = %v; want the session outcome", got)
	}
}

// Removing a session outcome by its id or with its session erases its text
// from the database file and its write-ahead log, and leaves a removal
// tombstone with its reach, hash and remover. Its title is checked: the
// session's report keeps its summary, as it does when a note is removed.
func TestRemovedSessionOutcomeLeavesTheFiles(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	if err = db.SetWorkspaceKnowledge(ctx, w.ID, true); err != nil {
		t.Fatal(err)
	}
	canaries := map[*domain.Run]string{}
	for _, canary := range []string{"canaryheronbyid", "canaryheronbyrun"} {
		run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
		if err = db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: w.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess,
			Summary: canary, IdempotencyKey: canary}); err != nil {
			t.Fatal(err)
		}
		canaries[run] = canary
	}
	var removed []string
	for run, canary := range canaries {
		items := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: canary, Sessions: true})
		if len(items) != 1 {
			t.Fatalf("session outcomes holding %s = %v; want one", canary, items)
		}
		if canary == "canaryheronbyid" {
			err = db.DeleteMemory(ctx, w.ID, items[0], ada.ID, nil)
		} else {
			var ids []string
			if ids, err = db.DeleteMemoryByRun(ctx, w.ID, run.ID, ada.ID, nil); err == nil && !slices.Equal(ids, items) {
				t.Errorf("removed with session %s = %v; want %v", run.ID, ids, items)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		removed = append(removed, items[0])
	}
	slices.Sort(removed)
	if got := columnIDs(t, db, `SELECT item_id FROM knowledge_purges WHERE reason = 'removed' AND removed_by = ? AND hash <> '' AND reach IS NOT NULL`, ada.ID); !slices.Equal(got, removed) {
		t.Errorf("removal tombstones = %v; want %v", got, removed)
	}
	if err = db.CheckpointWAL(ctx); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal"} {
		b, readErr := os.ReadFile(file)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			t.Fatal(readErr)
		}
		for _, canary := range canaries {
			if title := "success: " + canary; bytes.Contains(b, []byte(title)) {
				t.Errorf("%s still holds %q", filepath.Base(file), title)
			}
		}
	}
}
