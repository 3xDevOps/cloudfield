package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// At switch-on each preference becomes entry pref-X and the judged narrow
// rule rul-X that names it, off for a disabled preference; a second sync
// writes nothing more, and member_preferences is unchanged.
func TestPreferenceSyncWritesJudgedRule(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	on := addPreference(t, db, a, "Prefer table output")
	off := addPreference(t, db, a, "Ask before migrations")
	if _, _, err := db.UpdatePreference(ctx, a, off.ID, func(p *Preference) error { p.Enabled = false; return nil }, noCommit); err != nil {
		t.Fatal(err)
	}
	before := listPrefs(t, db, a)
	db.SetAssistantMemory(true)
	for range 2 {
		if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := db.ListMemberRules(ctx, a, RuleList{View: "all"})
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules after two syncs = %+v, %v; want one per preference", rules, err)
	}
	for _, p := range []Preference{on, off} {
		r, gerr := db.GetMemberRule(ctx, a, "rul-"+strings.TrimPrefix(p.ID, "pref-"))
		if gerr != nil {
			t.Fatal(gerr)
		}
		state := map[bool]string{true: "active", false: "off"}[p.ID == on.ID]
		if r.EntryID != p.ID || r.Words != p.Text || r.Enforcement != "judged" || r.Direction != "narrow" || !r.FromPreference ||
			r.KeepsHistory || r.State != state || r.Reason != "" || !r.SaidAt.Equal(p.CreatedAt) || r.Source != "settings" {
			t.Fatalf("rule of %s = %+v; want judged, from the preference, %s", p.ID, r, state)
		}
		e, gerr := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage)
		if gerr != nil || e.RuleID != r.ID {
			t.Fatalf("entry %s = %+v, %v; want it to name %s", p.ID, e, gerr, r.ID)
		}
	}
	if after := listPrefs(t, db, a); len(after) != len(before) || after[0] != before[0] || after[1] != before[1] {
		t.Fatalf("member_preferences after the sync = %+v; want %+v", after, before)
	}

	if _, _, err = db.UpdatePreference(ctx, a, on.ID, func(p *Preference) error { p.Text, p.Enabled = "Prefer short tables", false; return nil }, noCommit); err != nil {
		t.Fatal(err)
	}
	r, err := db.GetMemberRule(ctx, a, "rul-"+strings.TrimPrefix(on.ID, "pref-"))
	if err != nil || r.Words != "Prefer short tables" || r.State != "off" {
		t.Fatalf("rule after the preference changed = %+v, %v; want its words and off", r, err)
	}
}

// A preference's recovery time is its own row's, however late its memory
// copy was written; a replayed edit that removes the row removes the copy.
func TestPreferenceRecoveryReadsThePreferenceRow(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	db.SetAssistantMemory(true)
	p := addPreference(t, db, a, "Prefer table output")
	if _, err := db.db.ExecContext(ctx, `UPDATE assistant_memory SET updated_at = updated_at + 60000 WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	row := listPrefs(t, db, a)[0].UpdatedAt
	times, err := db.PreferenceTimes(ctx, []string{p.ID})
	if err != nil || !times[p.ID].Equal(row) {
		t.Fatalf("times = %v, %v; want the preference row's %v", times, err, row)
	}
	if _, err = db.ApplyPreferenceTombstones(ctx, nil, map[string]time.Time{p.ID: row.Add(-time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	if got := listPrefs(t, db, a); len(got) != 1 {
		t.Fatalf("an edit that did not commit removed the preference: %+v", got)
	}
	if _, err = db.ApplyPreferenceTombstones(ctx, nil, map[string]time.Time{p.ID: row}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); !isNotFound(err) {
		t.Fatalf("memory copy after its preference was replayed away = %v; want it gone", err)
	}
}

// A preference's rule is changed on the Rules page and the change reaches
// member_preferences; a restart's sync keeps it, and Keep or remove never
// retires a rule's words.
func TestSyncedPreferenceRuleChangesThroughRulesPage(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := db.GetMemberRule(ctx, a, "rul-"+strings.TrimPrefix(p.ID, "pref-"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, a, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReviewMemoryEntry(ctx, a, e.ID, "retire", e.Version, "dev-a"); !errors.Is(err, memstore.ErrEditRule) {
		t.Fatalf("Keep or remove of a rule's words = %v; want the Rules page named", err)
	}
	ws := mustCreateWorkspace(t, db)
	edit := RuleWrite{Member: a, Words: "Prefer short tables", Source: r.Source, SaidAt: r.SaidAt, Actor: device,
		Workspace: ws.ID, Supersedes: r.ID, BaseChangedAt: r.ChangedAt}
	cur, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if got := listPrefs(t, db, a); len(got) != 1 || got[0].Text != "Prefer short tables" || got[0].WorkspaceID != string(ws.ID) {
		t.Fatalf("preferences after the Edit = %+v", got)
	}
	cur, err = db.SetMemberRuleState(ctx, a, cur.ID, cur.ChangedAt, "off", device, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := listPrefs(t, db, a); got[0].Enabled {
		t.Fatalf("preference after Off = %+v; want disabled", got[0])
	}
	if err = db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := db.GetMemberRule(ctx, a, cur.ID)
	if err != nil || after.State != "off" || after.Words != "Prefer short tables" || after.Workspace != ws.ID {
		t.Fatalf("the rule after a restart's sync = %+v, %v", after, err)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE assistant_memory SET created_at = 0, last_used_at = NULL WHERE member_id = ?`, a); err != nil {
		t.Fatal(err)
	}
	counts, err := db.MemoryFolderCounts(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Review != 0 {
		t.Fatalf("Keep or remove counts %d; rules are never offered", counts.Review)
	}
}
