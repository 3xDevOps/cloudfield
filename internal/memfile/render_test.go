package memfile

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var built = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

func day0(d int) time.Time { return time.Date(2026, 12, d, 8, 0, 0, 0, time.UTC) }

func entry(id string, kind memstore.Kind, slug, by, body string, updated time.Time) memstore.Entry {
	return memstore.Entry{ID: id, Member: "member-a", Kind: kind, Slug: slug, WrittenBy: by, Body: body,
		State: memstore.StateActive, UpdatedAt: updated}
}

func sample() Input {
	return Input{
		Mode:    ModeOn,
		BuiltAt: built,
		Rules: []Rule{
			{ID: "rul-2", Words: "I prefer squash merges", SaidAt: day0(2), Path: "rules/i-prefer-squash-merges.md"},
			{ID: "rul-1", Enforced: true, Words: "never merge into the release branch without me", Workspace: "ws-shop",
				SaidAt: day0(14), UntilAt: day0(21), Reason: "CI is flaky on the release branch this week", ReasonBy: memstore.ByPerson,
				Path: "rules/release-branch-merges.md"},
			{ID: "rul-3", FromPreference: true, Words: "answer in short sentences", SaidAt: day0(1), Path: "rules/answer-in-short-sentences.md"},
			{ID: "rul-4", Held: true, Enforced: true, Workspace: "ws-shop", SaidAt: day0(3)},
		},
		Authority: Authority{
			PausedSince:   time.Date(2026, 12, 14, 8, 12, 0, 0, time.UTC),
			Grants:        []Grant{{Workspace: "ws-shop", Version: 3, Capabilities: []string{"answer.questions"}, Until: day0(21)}},
			ApprovalRules: 4,
		},
		Entries: []memstore.Entry{
			entry("mem-d1", memstore.KindDecision, "grant-ws-shop-v3", memstore.ByServer, "# Grant v3 in ws-shop\n\nbody", day0(14)),
			entry("mem-p1", memstore.KindProcedure, "release", memstore.ByPerson, "Notes first.\n\n## Release steps\n", day0(13)),
			entry("mem-k3x9a2", memstore.KindProcedure, "deploy", memstore.ByAssistant, "# Deploy the shop\n", day0(10)),
		},
		Workspaces: []domain.WorkspaceID{"ws-shop"},
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestMemoryFileGolden(t *testing.T) {
	for _, c := range []struct {
		name string
		mode Mode
	}{{"memory-on.md", ModeOn}, {"memory-off.md", ModeMemoryOff}, {"switch-off.md", ModeSwitchOff}} {
		in := sample()
		in.Mode = c.mode
		golden(t, c.name, Render(in).Text)
	}
}

// parts splits a rendered file at its part headings.
func parts(t *testing.T, text string) (head, rules, authority, index string) {
	t.Helper()
	r := strings.Index(text, rulesHeading)
	a := strings.Index(text, authorityHeading)
	i := strings.Index(text, indexHeading)
	if r < 0 || a < r || i < a {
		t.Fatalf("parts out of order:\n%s", text)
	}
	return text[:r], text[r:a], text[a:i], text[i:]
}

func manyRules(n, words int, enforced bool, prefix string) []Rule {
	var out []Rule
	for i := range n {
		out = append(out, Rule{ID: fmt.Sprintf("%s-%03d", prefix, i), Enforced: enforced, Words: strings.Repeat("w", words),
			SaidAt: day0(1).Add(time.Duration(i) * time.Minute), Path: fmt.Sprintf("rules/%s-%03d.md", prefix, i)})
	}
	return out
}

func manyEntries(n int) []memstore.Entry {
	var out []memstore.Entry
	for i := range n {
		out = append(out, entry(fmt.Sprintf("mem-%03d", i), memstore.KindLesson, fmt.Sprintf("lesson-%03d", i), memstore.ByPerson,
			"# A lesson about the shop checkout number "+fmt.Sprint(i), day0(1).Add(time.Duration(i)*time.Minute)))
	}
	return out
}

func TestMemoryFileOrderAndBudgets(t *testing.T) {
	in := sample()
	in.Rules = manyRules(10, 100, false, "rul")
	in.Entries = manyEntries(400)
	text := Render(in).Text
	head, rules, authority, index := parts(t, text)
	if len(text) > MaxBytes {
		t.Fatalf("file is %d bytes, over %d", len(text), MaxBytes)
	}
	if len(rules) > RulesBudget || len(authority) > AuthorityBudget {
		t.Fatalf("rules %d bytes, authority %d bytes", len(rules), len(authority))
	}
	if len(index) <= IndexBudget {
		t.Fatalf("index got %d bytes: the bytes rules and authority left unused pass to it", len(index))
	}
	if MaxBytes-len(text) > 200 {
		t.Fatalf("index left %d bytes unused while entries were left out", MaxBytes-len(text))
	}
	if !strings.HasPrefix(head, "# Memory\n\nBuilt 2026-12-14T09:00:00Z by the server") {
		t.Fatalf("head: %q", head)
	}
}

var moreEntries = regexp.MustCompile(`(?m)^- (\d+) more entries: search them with cloudfield_my_memory_search\.$`)

func TestMemoryFileCountsEveryEntryLeftOut(t *testing.T) {
	in := sample()
	in.Entries = manyEntries(150)
	in.Rules = manyRules(40, 120, false, "rul")
	f := Render(in)
	_, _, _, index := parts(t, f.Text)
	listed := strings.Count(index, "\n- lessons/")
	m := moreEntries.FindStringSubmatch(index)
	if m == nil {
		t.Fatalf("no counted line:\n%s", index)
	}
	more, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if listed+more != 150 || listed == 0 || f.Entries != 150 {
		t.Fatalf("listed %d + counted %d, want 150", listed, more)
	}
}

func TestMemoryFileRulesNeverCutBeforeTheCap(t *testing.T) {
	in := sample()
	in.Rules = manyRules(45, 200, false, "rul") // about 12 KiB
	in.Entries = manyEntries(100)
	f := Render(in)
	_, rules, _, index := parts(t, f.Text)
	if len(f.Unloaded) != 0 || len(f.Loaded) != 45 {
		t.Fatalf("loaded %d, left out %v", len(f.Loaded), f.Unloaded)
	}
	if len(rules) <= RulesBudget || strings.Contains(rules, "more rules") {
		t.Fatalf("rules part %d bytes should borrow from the index", len(rules))
	}
	if !moreEntries.MatchString(index) || len(f.Text) > MaxBytes {
		t.Fatalf("index must count what rules pushed out within %d bytes (got %d)", MaxBytes, len(f.Text))
	}
}

func TestMemoryFileLeavesEnforcedRulesOutFirst(t *testing.T) {
	in := sample()
	judged := manyRules(30, 300, false, "jdg")
	enforced := manyRules(30, 300, true, "enf")
	in.Rules = append(judged, enforced...)
	f := Render(in)
	if len(f.Unloaded) == 0 || len(f.Text) > MaxBytes {
		t.Fatalf("expected rules left out within the cap, got %d bytes", len(f.Text))
	}
	for _, id := range f.Unloaded {
		if !strings.HasPrefix(id, "enf-") {
			t.Fatalf("judged rule %s left out while enforced rules loaded: %v", id, f.Unloaded)
		}
	}
	_, rules, _, _ := parts(t, f.Text)
	want := fmt.Sprintf("- %d more rules are not loaded here; they still apply. Ask the member to merge some in Settings → Rules.\n", len(f.Unloaded))
	if !strings.HasSuffix(rules, want+"\n") {
		t.Fatalf("rules part does not end with the counted line:\n%s", rules[len(rules)-300:])
	}
	if len(f.Loaded)+len(f.Unloaded) != 60 {
		t.Fatalf("loaded %d + left %d", len(f.Loaded), len(f.Unloaded))
	}
}

func TestFitRulesFillsRulesBudget(t *testing.T) {
	rules := append(manyRules(20, 200, false, "jdg"), manyRules(20, 200, true, "enf")...)
	rules = append(rules, Rule{ID: "pref-1", FromPreference: true, Words: "short", SaidAt: day0(9), Path: "rules/short.md"})
	loaded, left := FitRules(rules, RulesBudget)
	size := len(rulesPart(loaded, len(left)))
	if size > RulesBudget || size < RulesBudget-300 {
		t.Fatalf("rules part %d bytes, want a full %d", size, RulesBudget)
	}
	if loaded[len(loaded)-1].ID != "pref-1" {
		t.Fatalf("rules from preferences load last: %v", ids(loaded))
	}
	for _, r := range left {
		if !r.Enforced {
			t.Fatalf("judged rule %s left out while enforced rules loaded", r.ID)
		}
	}
	if len(loaded) < 21 || len(left) == 0 {
		t.Fatalf("loaded %v, left %v", ids(loaded), ids(left))
	}
	all, none := FitRules(rules[:3], RulesBudget)
	if len(none) != 0 || all[0].ID != "jdg-002" {
		t.Fatalf("order: %v", ids(all))
	}
	order, _ := FitRules([]Rule{rules[21], rules[20], rules[0], rules[40]}, RulesBudget)
	if got := strings.Join(ids(order), ","); got != "enf-000,enf-001,jdg-000,pref-1" {
		t.Fatalf("order %s", got)
	}
}

func TestMemoryFileShowsAssistantEntriesAsFolderAndID(t *testing.T) {
	in := sample()
	in.Entries = []memstore.Entry{entry("mem-k3x9a2", memstore.KindProcedure, "release", memstore.ByAssistant, "# Release steps\n", day0(10))}
	text := Render(in).Text
	if !strings.Contains(text, "- procedures/mem-k3x9a2 (2026-12-10)\n") {
		t.Fatalf("no folder and id line:\n%s", text)
	}
	if strings.Contains(text, "Release steps") || strings.Contains(text, "procedures/release.md") {
		t.Fatalf("an assistant-written title or slug reached the file:\n%s", text)
	}
}

func TestMemoryFileOmitsAssistantSummaryReasons(t *testing.T) {
	in := sample()
	in.Rules = []Rule{{ID: "rul-1", Words: "ask me about migrations", SaidAt: day0(2), Reason: "summary by the model",
		ReasonBy: memstore.ByAssistant, Path: "rules/ask-me-about-migrations.md"}}
	text := Render(in).Text
	if strings.Contains(text, "summary by the model") || strings.Contains(text, "because") {
		t.Fatalf("model reason in the file:\n%s", text)
	}
}

func TestMemoryFileListsNoPrivateQuarantinedOrRetiredEntry(t *testing.T) {
	in := sample()
	private := entry("mem-pv", memstore.KindPrivate, "doctor", memstore.ByPerson, "# Doctor visit\n", day0(5))
	quarantined := entry("mem-q", memstore.KindLesson, "from-teammate", memstore.ByAssistant, "# Teammate text\n", day0(5))
	quarantined.State = memstore.StateQuarantined
	retired := entry("mem-r", memstore.KindLesson, "old", memstore.ByPerson, "# Old lesson\n", day0(5))
	retired.State = memstore.StateRetired
	superseded := entry("mem-s", memstore.KindLesson, "older", memstore.ByPerson, "# Older lesson\n", day0(5))
	superseded.State = memstore.StateSuperseded
	rule := entry("mem-rule", memstore.KindRule, "i-prefer-squash-merges", memstore.ByPerson, "# Rule entry\n", day0(5))
	in.Entries = []memstore.Entry{private, quarantined, retired, superseded, rule}
	text := Render(in).Text
	for _, s := range []string{"mem-pv", "Doctor", "mem-q", "Teammate", "mem-r", "Old lesson", "mem-s", "Older", "Rule entry", "mem-rule"} {
		if strings.Contains(text, s) {
			t.Errorf("%q in the file", s)
		}
	}
	if _, _, _, index := parts(t, text); index != indexHeading {
		t.Fatalf("index %q", index)
	}
}

func TestMemoryFileDropsEntriesOfALeftWorkspace(t *testing.T) {
	in := sample()
	kept := entry("mem-a", memstore.KindContext, "shop", memstore.ByPerson, "# Shop context\n", day0(5))
	kept.WorkspaceID = "ws-shop"
	gone := entry("mem-b", memstore.KindContext, "billing", memstore.ByPerson, "# Billing context\n", day0(5))
	gone.WorkspaceID = "ws-billing"
	in.Entries = []memstore.Entry{kept, gone}
	f := Render(in)
	if !strings.Contains(f.Text, "Shop context") || strings.Contains(f.Text, "Billing") || f.Entries != 1 {
		t.Fatalf("file:\n%s", f.Text)
	}
}

func TestMemoryFileLoadsRulesOfReachedWorkspacesOnly(t *testing.T) {
	in := sample()
	in.Rules = []Rule{
		{ID: "rul-a", Words: "ask before shop deploys", Workspace: "ws-shop", SaidAt: day0(1)},
		{ID: "rul-b", Words: "ask before billing deploys", Workspace: "ws-billing", SaidAt: day0(1)},
	}
	f := Render(in)
	if !strings.Contains(f.Text, "shop deploys") || strings.Contains(f.Text, "billing deploys") ||
		!slices.Equal(f.Loaded, []string{"rul-a"}) || len(f.Unloaded) != 0 {
		t.Fatalf("loaded %v unloaded %v file:\n%s", f.Loaded, f.Unloaded, f.Text)
	}
}

func TestMemoryFileIndexOrder(t *testing.T) {
	in := sample()
	a := entry("mem-a", memstore.KindLesson, "a", memstore.ByPerson, "# A\n", day0(1))
	a.UseCount, a.LastUsedAt = 5, day0(13)
	stale := entry("mem-b", memstore.KindLesson, "b", memstore.ByPerson, "# B\n", day0(12))
	stale.UseCount, stale.LastUsedAt = 50, day0(13).AddDate(0, -2, 0)
	c := entry("mem-c", memstore.KindLesson, "c", memstore.ByPerson, "# C\n", day0(12))
	in.Entries = []memstore.Entry{c, stale, a}
	_, _, _, index := parts(t, Render(in).Text)
	want := indexHeading + "- lessons/a.md · A (2026-12-01)\n- lessons/b.md · B (2026-12-12)\n- lessons/c.md · C (2026-12-12)\n"
	if index != want {
		t.Fatalf("index:\n%s\nwant:\n%s", index, want)
	}
}

func TestMemoryAuthorityNamesWorkspacesByID(t *testing.T) {
	in := sample()
	in.Authority.Grants = nil
	for i := range 8 {
		in.Authority.Grants = append(in.Authority.Grants, Grant{Workspace: domain.WorkspaceID(fmt.Sprintf("ws-%d", 8-i)), Version: 1,
			Capabilities: []string{"answer.questions"}, Until: day0(21)})
	}
	_, _, authority, _ := parts(t, Render(in).Text)
	for i := 1; i <= 5; i++ {
		if !strings.Contains(authority, fmt.Sprintf("- ws-%d: grant v1 holds answer.questions until 2026-12-21T08:00:00Z; every other change shows a card.\n", i)) {
			t.Fatalf("ws-%d not named by id:\n%s", i, authority)
		}
	}
	if !strings.Contains(authority, "- 3 more workspaces with a grant: see Settings → Assistant\n") || strings.Contains(authority, "ws-6") {
		t.Fatalf("workspaces after the fifth not folded:\n%s", authority)
	}
	in.Authority.Grants[0].Capabilities = []string{strings.Repeat("c", 400)}
	in.Authority.Grants[1].Capabilities = []string{strings.Repeat("c", 400)}
	if _, _, authority, _ = parts(t, Render(in).Text); len(authority) > AuthorityBudget {
		t.Fatalf("authority %d bytes", len(authority))
	}
}

func TestMemoryAuthorityStatesGrantsPauseAndRules(t *testing.T) {
	in := sample()
	in.Authority.AutoApproval = true
	in.Authority.WakeTurns = true
	_, _, authority, _ := parts(t, Render(in).Text)
	want := authorityHeading +
		"- Paused since 2026-12-14T08:12:00Z: nothing passes without a card.\n" +
		"- ws-shop: grant v3 holds answer.questions until 2026-12-21T08:00:00Z; every other change shows a card.\n" +
		"- Every other workspace: no grant; every change shows a card.\n" +
		"- 4 approval rules pass matching cards without asking. Auto-approval: on.\n" +
		"- Wake turns prepare picks only; nothing is done alone.\n\n"
	if authority != want {
		t.Fatalf("authority:\n%s\nwant:\n%s", authority, want)
	}
}

func TestMemoryOffStillLoadsRules(t *testing.T) {
	in := sample()
	in.Mode = ModeMemoryOff
	f := Render(in)
	if !strings.HasSuffix(f.Text, "\n"+memoryOffLine) || strings.Contains(f.Text, indexHeading) || strings.Contains(f.Text, "procedures/") {
		t.Fatalf("file:\n%s", f.Text)
	}
	if len(f.Loaded) != 4 || !strings.Contains(f.Text, `"I prefer squash merges"`) || !strings.Contains(f.Text, `"answer in short sentences"`) {
		t.Fatalf("judged rules must still load with memory off:\n%s", f.Text)
	}
}

func TestSwitchOffAfterOnStillLoadsRules(t *testing.T) {
	in := sample()
	in.Mode = ModeSwitchOff
	f := Render(in)
	if !strings.HasSuffix(f.Text, "\n"+switchOffLine) || strings.Contains(f.Text, indexHeading) {
		t.Fatalf("file:\n%s", f.Text)
	}
	if strings.Contains(f.Text, "answer in short sentences") || len(f.Loaded) != 3 {
		t.Fatalf("preference rules load through the preference notes while the switch is off:\n%s", f.Text)
	}
}
