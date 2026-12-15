package assistant

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memfile"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// fakeMemoryIndex keeps each member's rows apart and records which member
// every read named.
type fakeMemoryIndex struct {
	mu        sync.Mutex
	entries   map[domain.MemberID][]memstore.Entry
	rules     map[domain.MemberID][]memfile.Rule
	changes   map[domain.MemberID][]memfile.Change
	grants    map[domain.MemberID]map[domain.WorkspaceID]*store.Grant
	paused    map[domain.MemberID]time.Time
	unloaded  map[domain.MemberID][]string
	readFor   []domain.MemberID
	setCalled int
}

func newFakeMemoryIndex() *fakeMemoryIndex {
	return &fakeMemoryIndex{entries: map[domain.MemberID][]memstore.Entry{}, rules: map[domain.MemberID][]memfile.Rule{},
		changes: map[domain.MemberID][]memfile.Change{}, grants: map[domain.MemberID]map[domain.WorkspaceID]*store.Grant{},
		paused: map[domain.MemberID]time.Time{}, unloaded: map[domain.MemberID][]string{}}
}

func (f *fakeMemoryIndex) read(m domain.MemberID) {
	f.mu.Lock()
	f.readFor = append(f.readFor, m)
	f.mu.Unlock()
}

func (f *fakeMemoryIndex) ListMemoryEntries(_ context.Context, m domain.MemberID, q memstore.List) ([]memstore.Entry, memstore.Page, error) {
	f.read(m)
	if q.Audience != memstore.AudienceStanding {
		return nil, memstore.Page{}, memstore.ErrNoAudience
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.entries[m]), memstore.Page{}, nil
}

func (f *fakeMemoryIndex) MemoryChangesSince(_ context.Context, m domain.MemberID, t time.Time) ([]memfile.Change, error) {
	f.read(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []memfile.Change
	for _, c := range f.changes[m] {
		if c.At.After(t) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeMemoryIndex) SetUnloadedRules(_ context.Context, m domain.MemberID, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setCalled++
	f.unloaded[m] = ids
	return nil
}

func (f *fakeMemoryIndex) MemoryRules(_ context.Context, m domain.MemberID) ([]memfile.Rule, error) {
	f.read(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rules[m]), nil
}

func (f *fakeMemoryIndex) MemberWorkspaces(_ context.Context, m domain.MemberID) (domain.WorkspaceAccess, error) {
	f.read(m)
	return domain.WorkspaceAccess{Owned: map[domain.WorkspaceID]bool{"ws-shop": true}, Granted: map[domain.WorkspaceID]bool{"ws-docs": true}}, nil
}

func (f *fakeMemoryIndex) GetPause(_ context.Context, m domain.MemberID) (*store.Pause, error) {
	f.read(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	if at, ok := f.paused[m]; ok {
		return &store.Pause{Member: m, PausedAt: at}, nil
	}
	return nil, nil
}

func (f *fakeMemoryIndex) DelegateAuthority(_ context.Context, m domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	f.read(m)
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &store.Authority{Grant: f.grants[m][ws], Ceiling: &store.Ceiling{Workspace: ws,
		Capabilities: []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}}}
	if at, ok := f.paused[m]; ok {
		a.Pause = &store.Pause{Member: m, PausedAt: at}
	}
	return a, nil
}

func (f *fakeMemoryIndex) AssistantRules(_ context.Context, m domain.MemberID) ([]store.AssistantRule, error) {
	f.read(m)
	return []store.AssistantRule{{ID: "ar-1", MemberID: m}, {ID: "ar-2", MemberID: m}}, nil
}

func (f *fakeMemoryIndex) AssistantSettings(_ context.Context, m domain.MemberID) (store.AssistantSettings, error) {
	f.read(m)
	return store.AssistantSettings{}, nil
}

var memNow = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

func newMemoryFiles(t *testing.T, idx *fakeMemoryIndex, switchOn bool) *memoryFiles {
	t.Helper()
	now := memNow
	var mu sync.Mutex
	return &memoryFiles{index: idx, dir: t.TempDir(), switchOn: switchOn, now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	}}
}

func readMemFiles(t *testing.T, f *memoryFiles, m domain.MemberID) (memory, agents, claude string) {
	t.Helper()
	dir := scheduler.AssistantInstructionsDir(f.dir, m)
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			return ""
		} else if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return read("MEMORY.md"), read("AGENTS.md"), read("CLAUDE.md")
}

func personEntry(m domain.MemberID, id, slug, title string) memstore.Entry {
	return memstore.Entry{ID: id, Member: m, Kind: memstore.KindProcedure, Slug: slug, WrittenBy: memstore.ByPerson,
		Body: "# " + title + "\n", State: memstore.StateActive, UpdatedAt: memNow}
}

func personRule(id, words, slug string) memfile.Rule {
	return memfile.Rule{ID: id, Words: words, SaidAt: memNow, Path: "rules/" + slug + ".md"}
}

func TestMemoryFileRebuiltAtEveryOpen(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.entries["member-a"] = []memstore.Entry{personEntry("member-a", "mem-1", "release", "Release steps")}
	f := newMemoryFiles(t, idx, true)
	if _, err := f.open(t.Context(), "member-a", false, "open"); err != nil {
		t.Fatal(err)
	}
	memory, agents, claude := readMemFiles(t, f, "member-a")
	if !strings.Contains(memory, "procedures/release.md · Release steps") {
		t.Fatalf("MEMORY.md:\n%s", memory)
	}
	if agents != Instructions+"\n\n"+memory || claude != agents {
		t.Fatal("AGENTS.md and CLAUDE.md must be the instructions followed by MEMORY.md")
	}
	idx.entries["member-a"] = append(idx.entries["member-a"], personEntry("member-a", "mem-2", "deploy", "Deploy steps"))
	if _, err := f.open(t.Context(), "member-a", false, "open"); err != nil {
		t.Fatal(err)
	}
	if memory, _, _ = readMemFiles(t, f, "member-a"); !strings.Contains(memory, "Deploy steps") {
		t.Fatalf("second open did not rebuild:\n%s", memory)
	}
}

func TestMemoryFileHoldsOnlyTheMembersOwnEntries(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.entries["member-a"] = []memstore.Entry{personEntry("member-a", "mem-a1", "alpha", "Alpha notes")}
	idx.entries["member-b"] = []memstore.Entry{personEntry("member-b", "mem-b1", "beta", "Beta notes"),
		personEntry("member-b", "mem-b2", "gamma", "Gamma notes")}
	idx.rules["member-a"] = []memfile.Rule{personRule("rul-a", "ask me before deploys", "ask-me-before-deploys")}
	idx.rules["member-b"] = []memfile.Rule{personRule("rul-b", "no force pushes", "no-force-pushes")}
	f := newMemoryFiles(t, idx, true)
	for _, m := range []domain.MemberID{"member-a", "member-b"} {
		if _, err := f.open(t.Context(), m, false, "open"); err != nil {
			t.Fatal(err)
		}
	}
	a, _, _ := readMemFiles(t, f, "member-a")
	b, _, _ := readMemFiles(t, f, "member-b")
	if strings.Contains(a, "Beta") || strings.Contains(a, "Gamma") || strings.Contains(a, "force pushes") || !strings.Contains(a, "Alpha") {
		t.Fatalf("member-a's file:\n%s", a)
	}
	if strings.Contains(b, "Alpha") || strings.Contains(b, "deploys") || !strings.Contains(b, "Gamma") {
		t.Fatalf("member-b's file:\n%s", b)
	}
	if strings.Contains(a, "more entries") || strings.Contains(b, "more entries") {
		t.Fatal("a counted line counted another member's entries")
	}
	if !slices.Contains(idx.readFor, "member-a") || !slices.Contains(idx.readFor, "member-b") {
		t.Fatalf("reads named %v", idx.readFor)
	}
}

func TestMemoryAuthorityStatesGrantsThroughAPause(t *testing.T) {
	idx := newFakeMemoryIndex()
	until := memNow.Add(7 * 24 * time.Hour)
	idx.grants["member-a"] = map[domain.WorkspaceID]*store.Grant{"ws-shop": {Version: 3,
		Capabilities: []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}, ExpiresAt: &until}}
	idx.paused["member-a"] = memNow.Add(-time.Hour)
	f := newMemoryFiles(t, idx, true)
	if _, err := f.open(t.Context(), "member-a", false, "open"); err != nil {
		t.Fatal(err)
	}
	memory, _, _ := readMemFiles(t, f, "member-a")
	for _, want := range []string{
		"- Paused since 2026-12-14T08:00:00Z: nothing passes without a card.\n",
		"- ws-shop: grant v3 holds answer.questions until 2026-12-21T09:00:00Z; every other change shows a card.\n",
		"- 2 approval rules pass matching cards without asking. Auto-approval: off.\n",
	} {
		if !strings.Contains(memory, want) {
			t.Fatalf("missing %q in:\n%s", want, memory)
		}
	}
	if strings.Contains(memory, "ws-docs:") {
		t.Fatalf("a workspace without a grant has its own line:\n%s", memory)
	}
}

func TestForgetRewritesInstructionFiles(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.entries["member-a"] = []memstore.Entry{personEntry("member-a", "mem-1", "payroll-steps", "Payroll steps")}
	idx.rules["member-a"] = []memfile.Rule{personRule("rul-1", "never touch the payroll repo", "never-touch-the-payroll-repo")}
	f := newMemoryFiles(t, idx, true)
	c, err := f.open(t.Context(), "member-a", false, "open")
	if err != nil {
		t.Fatal(err)
	}
	idx.entries["member-a"], idx.rules["member-a"] = nil, nil
	forgotAt := memNow.Add(time.Hour)
	idx.changes["member-a"] = []memfile.Change{{What: memfile.ChangeForgotten, At: forgotAt}, {What: memfile.ChangeForgotten, At: forgotAt}}
	if err = f.rewrite(t.Context(), "member-a", false); err != nil {
		t.Fatal(err)
	}
	memory, agents, claude := readMemFiles(t, f, "member-a")
	for _, text := range []string{memory, agents, claude} {
		for _, gone := range []string{"payroll", "Payroll"} {
			if strings.Contains(text, gone) {
				t.Fatalf("%q still in a file:\n%s", gone, text)
			}
		}
	}
	block, _, err := f.delta(t.Context(), c, "member-a", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(block, "- forgotten: one entry; its words are gone\n") != 2 || strings.Contains(block, ".md") {
		t.Fatalf("delta after Forget:\n%s", block)
	}
}

func TestMemoryDeltaRestoredWhenPromptNotSent(t *testing.T) {
	idx := newFakeMemoryIndex()
	f := newMemoryFiles(t, idx, true)
	c, err := f.open(t.Context(), "member-a", false, "open")
	if err != nil {
		t.Fatal(err)
	}
	rule := personRule("rul-9", "ask me about database migrations first", "ask-me-about-database-migrations-first")
	idx.changes["member-a"] = []memfile.Change{{What: memfile.ChangeRuleAdded, At: memNow.Add(time.Hour), Rule: rule}}
	first, restore, err := f.delta(t.Context(), c, "member-a", false)
	if err != nil || !strings.Contains(first, "database migrations") || !c.Loaded("rul-9") {
		t.Fatalf("first delta %q, %v", first, err)
	}
	restore()
	if c.Loaded("rul-9") {
		t.Fatal("a rule from an unsent prompt stays in the loaded set")
	}
	again, _, err := f.delta(t.Context(), c, "member-a", false)
	if err != nil || again != first {
		t.Fatalf("after restore %q, want %q", again, first)
	}
	if after, _, _ := f.delta(t.Context(), c, "member-a", false); after != "" {
		t.Fatalf("a sent change was sent again: %q", after)
	}
}

func TestMemoryLoadedSetIsPerContext(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.rules["member-a"] = []memfile.Rule{personRule("rul-1", "I prefer squash merges", "i-prefer-squash-merges")}
	f := newMemoryFiles(t, idx, true)
	conv, err := f.open(t.Context(), "member-a", false, "open")
	if err != nil {
		t.Fatal(err)
	}
	var changes []memfile.Change
	for i := range 40 {
		r := personRule("rul-x"+string(rune('a'+i%26))+string(rune('a'+i/26)), strings.Repeat("w", 80), "x")
		changes = append(changes, memfile.Change{What: memfile.ChangeRuleAdded, At: memNow.Add(time.Hour), Rule: r})
	}
	idx.changes["member-a"] = changes
	if _, _, err = f.delta(t.Context(), conv, "member-a", false); err != nil {
		t.Fatal(err)
	}
	shown, counted := changes[0].Rule.ID, changes[39].Rule.ID
	if !conv.Loaded("rul-1") || !conv.Loaded(shown) || conv.Loaded(counted) {
		t.Fatalf("loaded set: file rule %v, shown %v, only counted %v", conv.Loaded("rul-1"), conv.Loaded(shown), conv.Loaded(counted))
	}
	idx.rules["member-a"] = append(idx.rules["member-a"], personRule("rul-2", "ask me before deploys", "ask-me-before-deploys"))
	wake, err := f.open(t.Context(), "member-a", false, "wake")
	if err != nil {
		t.Fatal(err)
	}
	if conv.Loaded("rul-2") || !wake.Loaded("rul-2") || wake.Loaded(shown) {
		t.Fatal("a second context's render changed the first's set, or took the first's delta")
	}
}

func TestSwitchNeverOnBehavesAsToday(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.rules["member-a"] = []memfile.Rule{{ID: "rul-p", FromPreference: true, Words: "short answers", SaidAt: memNow}}
	f := newMemoryFiles(t, idx, false)
	c, err := f.open(t.Context(), "member-a", false, "open")
	if err != nil || c != nil {
		t.Fatalf("context %v, %v", c, err)
	}
	memory, agents, claude := readMemFiles(t, f, "member-a")
	if memory != "" || agents != Instructions || claude != Instructions || idx.setCalled != 0 {
		t.Fatalf("files differ from today's (MEMORY.md %d bytes, unloaded recorded %d times)", len(memory), idx.setCalled)
	}
	plain := t.TempDir()
	if err = writePlainInstructions(plain); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(plain, "AGENTS.md")); string(b) != Instructions {
		t.Fatal("without a memory index the instruction file is today's")
	}
}

func TestSwitchOffAfterOnStillLoadsRulesFile(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.entries["member-a"] = []memstore.Entry{personEntry("member-a", "mem-1", "release", "Release steps")}
	idx.rules["member-a"] = []memfile.Rule{personRule("rul-1", "never merge into the release branch without me", "release-branch-merges"),
		{ID: "rul-p", FromPreference: true, Words: "short answers", SaidAt: memNow}}
	f := newMemoryFiles(t, idx, false)
	if _, err := f.open(t.Context(), "member-a", false, "open"); err != nil {
		t.Fatal(err)
	}
	memory, agents, _ := readMemFiles(t, f, "member-a")
	if !strings.Contains(memory, `"never merge into the release branch without me"`) || strings.Contains(memory, "short answers") ||
		strings.Contains(memory, "Release steps") ||
		!strings.HasSuffix(memory, "Rules saved earlier still apply; the index and the memory tools are switched off on this server.\n") {
		t.Fatalf("MEMORY.md:\n%s", memory)
	}
	if !strings.HasSuffix(agents, memory) {
		t.Fatal("the rules file is not loaded through the instruction file")
	}
	idx.rules["member-a"] = idx.rules["member-a"][1:]
	if err := f.rewrite(t.Context(), "member-a", false); err != nil {
		t.Fatal(err)
	}
	if memory, agents, _ = readMemFiles(t, f, "member-a"); memory != "" || agents != Instructions {
		t.Fatal("with no rule left the files return to today's")
	}
}

func TestMemoryOffStillLoadsRulesFile(t *testing.T) {
	idx := newFakeMemoryIndex()
	idx.entries["member-a"] = []memstore.Entry{personEntry("member-a", "mem-1", "release", "Release steps")}
	idx.rules["member-a"] = []memfile.Rule{personRule("rul-1", "I prefer squash merges", "i-prefer-squash-merges")}
	f := newMemoryFiles(t, idx, true)
	c, err := f.open(t.Context(), "member-a", true, "open")
	if err != nil {
		t.Fatal(err)
	}
	memory, _, _ := readMemFiles(t, f, "member-a")
	if !strings.Contains(memory, "squash merges") || strings.Contains(memory, "Release steps") ||
		!strings.HasSuffix(memory, "Memory is off: the index is not loaded and the memory tools refuse; your rules still apply.\n") {
		t.Fatalf("MEMORY.md:\n%s", memory)
	}
	idx.changes["member-a"] = []memfile.Change{
		{What: memfile.ChangeAdded, At: memNow.Add(time.Hour), Entry: personEntry("member-a", "mem-2", "deploy", "Deploy steps")},
		{What: memfile.ChangeRuleAdded, At: memNow.Add(time.Hour), Rule: personRule("rul-2", "ask me before deploys", "ask-me-before-deploys")},
	}
	block, _, err := f.delta(t.Context(), c, "member-a", false)
	if err != nil || strings.Contains(block, "Deploy steps") || !strings.Contains(block, "ask me before deploys") {
		t.Fatalf("delta with memory off at open: %q, %v", block, err)
	}
}

func TestMemoryOffNoteKeepsRules(t *testing.T) {
	want := "memory is off for this message: this is a temporary conversation. Your member's rules still apply: those in MEMORY.md and any rule change below. Do not use or mention any other memory entry, earlier conversation or past question you read earlier in this conversation, and do not read or write memory."
	if got := memoryOffNote("this is a temporary conversation"); got != want {
		t.Fatalf("note %q", got)
	}
}
