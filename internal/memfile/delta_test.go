package memfile

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func sampleChanges() []Change {
	added := entry("mem-p0q1", memstore.KindProcedure, "deploy", memstore.ByAssistant, "# Deploy steps from the model\n", day0(14))
	updated := entry("mem-p1", memstore.KindProcedure, "release", memstore.ByPerson, "# Release steps\n", day0(14))
	updated.Version = 3
	retired := entry("mem-x8c2", memstore.KindLesson, "flaky", memstore.ByAssistant, "# Flaky tests\n", day0(14))
	retired.State = memstore.StateRetired
	private := entry("mem-pv", memstore.KindPrivate, "doctor", memstore.ByPerson, "# Doctor visit\n", day0(14))
	quarantined := entry("mem-q", memstore.KindLesson, "teammate", memstore.ByAssistant, "# Teammate text\n", day0(14))
	quarantined.State = memstore.StateQuarantined
	return []Change{
		{What: ChangeAdded, At: day0(14), Entry: added},
		{What: ChangeUpdated, At: day0(14), Entry: updated},
		{What: ChangeRetired, At: day0(14), Entry: retired},
		{What: ChangeAdded, At: day0(14), Entry: private},
		{What: ChangeAdded, At: day0(14), Entry: quarantined},
		{What: ChangeRuleAdded, At: day0(14), Rule: Rule{ID: "rul-9", Enforced: true, Words: "ask me about database migrations first",
			Workspace: "ws-shop", UntilAt: day0(19), SaidAt: day0(14), Path: "rules/ask-me-about-database-migrations-first.md"}},
		{What: ChangeRuleOff, At: day0(14), Rule: Rule{ID: "rul-2", Path: "rules/i-prefer-squash-merges.md"}},
		{What: ChangeForgotten, At: day0(14)},
	}
}

func TestMemoryDeltaGolden(t *testing.T) {
	ws := []domain.WorkspaceID{"ws-shop"}
	on := RenderDelta(sampleChanges(), ModeOn, ws)
	golden(t, "delta-on.txt", on.Text)
	golden(t, "delta-memory-off.txt", RenderDelta(sampleChanges(), ModeMemoryOff, ws).Text)
	if strings.Join(on.Shown, ",") != "rul-9" {
		t.Fatalf("shown %v", on.Shown)
	}
}

func TestMemoryDeltaAtMost2KiBWithCountedRest(t *testing.T) {
	var changes []Change
	for i := range 100 {
		changes = append(changes, Change{What: ChangeRuleAdded, At: day0(14), Rule: Rule{ID: fmt.Sprintf("rul-%03d", i),
			Words: strings.Repeat("w", 60), SaidAt: day0(14)}})
	}
	d := RenderDelta(changes, ModeOn, nil)
	if len(d.Text) > MaxDeltaBytes || len(d.Text) < MaxDeltaBytes-200 {
		t.Fatalf("delta is %d bytes", len(d.Text))
	}
	shown := strings.Count(d.Text, "\n- rule added: ")
	want := fmt.Sprintf("- %d more changes: search memory; the full index loads at the next New conversation.\n", 100-shown)
	if !strings.HasSuffix(d.Text, want+deltaClose) || len(d.Shown) != shown {
		t.Fatalf("delta does not count the rest (%d shown):\n%s", shown, d.Text)
	}
	if RenderDelta(nil, ModeOn, nil).Text != "" {
		t.Fatal("no changes must render nothing")
	}
}

func TestMemoryDeltaCarriesRulesOfReachedWorkspacesOnly(t *testing.T) {
	d := RenderDelta([]Change{{What: ChangeRuleAdded, At: day0(14), Rule: Rule{ID: "rul-b",
		Words: "ask before billing deploys", Workspace: "ws-billing", SaidAt: day0(14)}}}, ModeOn, []domain.WorkspaceID{"ws-shop"})
	if d.Text != "" || len(d.Shown) != 0 {
		t.Fatalf("delta %q shown %v; want nothing", d.Text, d.Shown)
	}
}

func TestMemoryDeltaUsesOnlyPersonAndServerText(t *testing.T) {
	d := RenderDelta(sampleChanges(), ModeOn, []domain.WorkspaceID{"ws-shop"})
	for _, s := range []string{"Deploy steps", "deploy.md", "Flaky", "flaky.md", "Doctor", "mem-pv", "Teammate", "mem-q"} {
		if strings.Contains(d.Text, s) {
			t.Errorf("%q in the delta:\n%s", s, d.Text)
		}
	}
	if !strings.Contains(d.Text, "- forgotten: one entry; its words are gone\n") {
		t.Fatalf("forgotten line missing:\n%s", d.Text)
	}
}

func TestMemoryDeltaSwitchOffSkipsPreferenceRules(t *testing.T) {
	changes := []Change{
		{What: ChangeRuleAdded, Rule: Rule{ID: "rul-pref", FromPreference: true, Words: "short answers"}},
		{What: ChangeRuleOff, Rule: Rule{ID: "rul-1", Path: "rules/release-branch-merges.md"}},
	}
	d := RenderDelta(changes, ModeSwitchOff, nil)
	if strings.Contains(d.Text, "short answers") || !strings.Contains(d.Text, "rule off: rules/release-branch-merges.md") {
		t.Fatalf("delta:\n%s", d.Text)
	}
}
