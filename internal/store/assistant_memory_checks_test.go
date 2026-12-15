package store

import (
	"context"
	"strings"
	"testing"
)

// Each CHECK of assistant_memory refuses its forbidden row on its own: the
// base row is accepted, and each case changes only what its CHECK forbids.
func TestMemorySchemaChecks(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	member := mustCreateMember(t, db).ID
	cols := map[string]string{
		"kind": "'lesson'", "slug": "'flaky-ci'", "workspace_id": "'ws-shop'", "share": "'mine'", "state": "'active'",
		"written_by": "'assistant'", "source_kind": "'message'", "trust": "'own'", "confirmed": "0",
		"version": "1", "body": "'retry once'", "created_at": "1", "updated_at": "1",
	}
	n := 0
	insert := func(change map[string]string) error {
		n++
		names := []string{"id", "member_id"}
		values := []string{"'mem-" + strings.Repeat("0", 9) + string(rune('a'+n)) + "'", "?"}
		for k, v := range cols {
			if c, ok := change[k]; ok {
				v = c
			}
			names, values = append(names, k), append(values, v)
		}
		for k, v := range change {
			if _, ok := cols[k]; !ok {
				names, values = append(names, k), append(values, v)
			}
		}
		_, err := db.db.ExecContext(ctx, `INSERT INTO assistant_memory (`+strings.Join(names, ",")+`) VALUES (`+strings.Join(values, ",")+`)`, member)
		return err
	}
	if err := insert(map[string]string{"slug": "'base'"}); err != nil {
		t.Fatalf("base row refused: %v", err)
	}
	for name, change := range map[string]map[string]string{
		"private share outside private/": {"share": "'private'"},
		"private/ not private":           {"kind": "'private'"},
		"shareable quarantined":          {"share": "'shareable'", "state": "'quarantined'", "trust": "'team'"},
		"shareable touched":              {"share": "'shareable'", "touched_private": "1"},
		"shareable in every workspace":   {"share": "'shareable'", "workspace_id": "NULL"},
		"shareable person-only":          {"share": "'shareable'", "person_only": "1"},
		"quarantined from own":           {"state": "'quarantined'"},
		"active from team, not kept":     {"trust": "'team'"},
		"rule not from the person":       {"kind": "'rule'"},
		"decision not from the server":   {"kind": "'decision'"},
		"until date and event":           {"until_at": "5", "until_event": "'session_ended:run-1'"},
		"unknown until event":            {"until_event": "'pr_merged:1'"},
		"reason with no author":          {"reason": "'because'"},
		"slug with capitals":             {"slug": "'Flaky'"},
		"slug starting with a dash":      {"slug": "'-flaky'"},
		"slug of 49":                     {"slug": "'" + strings.Repeat("a", 49) + "'"},
		"empty body":                     {"body": "''"},
		"body over 8 KiB":                {"body": "'" + strings.Repeat("a", 8193) + "'"},
		"unknown trust":                  {"trust": "'admin'"},
		"unknown source":                 {"source_kind": "'connector'"},
		"version 0":                      {"version": "0"},
		"rule id on a lesson":            {"rule_id": "'rul-1'"},
	} {
		if err := insert(change); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
	if err := insert(map[string]string{"slug": "'kept'", "trust": "'team'", "kept_at": "2"}); err != nil {
		t.Fatalf("a kept team entry refused: %v", err)
	}
	if err := insert(map[string]string{"slug": "'base'", "state": "'quarantined'", "trust": "'outside'"}); err != nil {
		t.Fatalf("a quarantined entry at an active path refused: %v", err)
	}
	if err := insert(map[string]string{"slug": "'base'"}); err == nil {
		t.Fatal("a second active entry at one path stored")
	}
}
