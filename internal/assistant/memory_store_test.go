package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func newStoreMemFixture(t *testing.T) *memFixture {
	t.Helper()
	return newMemFixtureWith(t, func(db *store.DB) MemoryStore { return StoreMemory{DB: db} })
}

func (f *memFixture) files(t *testing.T) *memoryFiles {
	t.Helper()
	return &memoryFiles{index: StoreMemory{DB: f.db}, dir: t.TempDir(), switchOn: true, now: time.Now}
}

func (mc *memberCtx) search(query string) protocol.AssistantMyMemorySearchResult {
	mc.f.t.Helper()
	raw, perr := mc.call(protocol.MethodAssistantMyMemorySearch, protocol.AssistantMyMemorySearchParams{Query: query})
	if perr != nil {
		mc.f.t.Fatalf("search %q: %v", query, perr)
	}
	var res protocol.AssistantMyMemorySearchResult
	if err := json.Unmarshal(raw, &res); err != nil {
		mc.f.t.Fatal(err)
	}
	return res
}

func TestQuarantinedEntryReadOnlyAsUntrusted(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	files := f.files(t)
	conv, err := files.open(ctx, f.a.m.id, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	f.a.setLevel(protocol.ContextLevelOutside)
	first := f.a.mustWrite("lessons/merge-habits.md", "lesson", "# Merge habits\nrebase before merging")
	if first.State != string(memstore.StateQuarantined) {
		t.Fatalf("an outside write = %s, want quarantined", first.State)
	}
	read, perr := f.a.read("lessons/merge-habits.md")
	if perr != nil || read.Entry.State != string(memstore.StateQuarantined) || read.Level != protocol.ContextLevelOutside {
		t.Fatalf("the conversation reads its quarantined entry = %+v, %v; want it, marked outside", read, perr)
	}
	f.a.say(2)
	if second := f.a.mustWrite("lessons/merge-habits.md", "lesson", "# Merge habits\nrebase, then merge"); second.Version != 2 ||
		second.State != string(memstore.StateQuarantined) || second.ID != first.ID {
		t.Fatalf("an update of the quarantined entry = %+v; want version 2, still quarantined", second)
	}
	if res := f.a.search("rebase"); len(res.Results) != 0 {
		t.Fatalf("search returns a quarantined entry: %+v", res.Results)
	}

	delta, _, err := files.delta(ctx, conv, f.a.m.id, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = files.open(ctx, f.a.m.id, false, "open"); err != nil {
		t.Fatal(err)
	}
	memory, agents, _ := readMemFiles(t, files, f.a.m.id)
	for _, text := range []string{delta, memory, agents} {
		if strings.Contains(text, first.ID) || strings.Contains(text, "merge-habits") || strings.Contains(text, "rebase") {
			t.Fatalf("a quarantined entry reached the instructions:\n%s", text)
		}
	}

	f.a.level.mu.Lock()
	f.a.level.wake, f.a.level.inWake = "wake-1", true
	f.a.level.mu.Unlock()
	_, perr = f.a.read("lessons/merge-habits.md")
	refused(t, "a wake reading the quarantined entry", perr, refuseMissing("lessons/merge-habits.md"))
	if _, err = f.db.GetMemoryEntry(ctx, f.a.m.id, first.ID, memstore.AudienceWake); err == nil {
		t.Fatal("the store gives a wake a quarantined entry")
	}
}

func TestMemoryDeltaNamesStoredChanges(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	files := f.files(t)
	conv, err := files.open(ctx, f.a.m.id, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	f.a.setLevel(protocol.ContextLevelServer)
	w := f.a.mustWrite("procedures/release.md", "procedure", "# Release steps\ntag, wait for CI, promote")
	delta, _, err := files.delta(ctx, conv, f.a.m.id, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "- added procedures/"+w.ID+" (") || strings.Contains(delta, "Release steps") {
		t.Fatalf("delta after an Assistant write:\n%s", delta)
	}
	if again, _, derr := files.delta(ctx, conv, f.a.m.id, false); derr != nil || again != "" {
		t.Fatalf("a change was told twice: %q, %v", again, derr)
	}
	if _, err = files.open(ctx, f.a.m.id, false, "open"); err != nil {
		t.Fatal(err)
	}
	if memory, _, _ := readMemFiles(t, files, f.a.m.id); !strings.Contains(memory, "procedures/"+w.ID) || strings.Contains(memory, "Release steps") {
		t.Fatalf("MEMORY.md:\n%s", memory)
	}
}

// A rule saved, turned Off and forgotten after the conversation opened is
// named in the next delta block: the added rule with its words, the rule
// off by its path, and the forgotten one with no words.
func TestMemoryDeltaNamesRuleChanges(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	files := f.files(t)
	conv, err := files.open(ctx, f.a.m.id, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	add := func(words string) *store.MemberRule {
		t.Helper()
		r, aerr := f.db.AddMemberRule(ctx, store.RuleWrite{Member: f.a.m.id, Words: words, Source: "settings", SaidAt: time.Now(),
			Actor: store.RuleActor{Via: "dashboard"}})
		if aerr != nil {
			t.Fatal(aerr)
		}
		return r
	}
	kept := add("keep every summary under five lines")
	delta, _, err := files.delta(ctx, conv, f.a.m.id, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "- rule added: ") || !strings.Contains(delta, kept.Words) {
		t.Fatalf("delta after a rule was saved:\n%s", delta)
	}
	if _, err = f.db.SetMemberRuleState(ctx, f.a.m.id, kept.ID, kept.ChangedAt, "off", store.RuleActor{Via: "dashboard"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	gone := add("ask me about database migrations first")
	e, err := f.db.GetMemoryEntry(ctx, f.a.m.id, gone.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.db.ForgetMemoryEntry(ctx, f.a.m.id, e.ID, e.Version, memstore.PurgeForget, "dev-a",
		func([]memstore.PurgedEntry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	delta, _, err = files.delta(ctx, conv, f.a.m.id, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "- rule off: rules/") || !strings.Contains(delta, "- forgotten: one entry; its words are gone") ||
		strings.Contains(delta, gone.Words) || strings.Contains(delta, "- rule added: ") {
		t.Fatalf("delta after Off and Forget:\n%s", delta)
	}
}

func TestMemoryUndoNeverPurges(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	versions := func(id string, want int) {
		t.Helper()
		v, err := f.db.MemoryVersions(ctx, f.a.m.id, id)
		if err != nil || len(v) != want {
			t.Fatalf("%s has %d versions, %v; want %d", id, len(v), err, want)
		}
	}
	found := func(word, id string) {
		t.Helper()
		hits, err := f.db.SearchAssistantMemory(ctx, f.a.m.id, memstore.Search{Query: word, Audience: memstore.AudiencePage})
		if err != nil || len(hits) != 1 || hits[0].ID != id {
			t.Fatalf("search %q = %+v, %v; want %s", word, hits, err, id)
		}
	}
	undo := func(id string, version int, want memstore.State) {
		t.Helper()
		got, err := f.svc.UndoMemoryWrite(ctx, f.a.m.id, id, version, "dev-1")
		if err != nil || got.State != string(want) {
			t.Fatalf("undo %s version %d = %+v, %v; want %s", id, version, got, err, want)
		}
	}

	f.a.mustWrite("lessons/alpha.md", "lesson", "alpha first")
	f.a.say(2)
	edit := f.a.mustWrite("lessons/alpha.md", "lesson", "alpha second")
	undo(edit.ID, 2, memstore.StateActive)
	versions(edit.ID, 3)
	found("alpha", edit.ID)

	f.a.say(3)
	created := f.a.mustWrite("lessons/bravo.md", "lesson", "bravo")
	undo(created.ID, 1, memstore.StateRetired)
	versions(created.ID, 2)
	found("bravo", created.ID)

	f.a.say(4)
	f.a.setLevel(protocol.ContextLevelTeam)
	kept := f.a.mustWrite("lessons/charlie.md", "lesson", "charlie")
	undo(kept.ID, 1, memstore.StateRetired)
	versions(kept.ID, 2)
	found("charlie", kept.ID)
}

func TestUndoCannotPromoteModelText(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	ws, _ := ownRun(t, f, f.a)
	if _, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindProcedure, Slug: "release", Body: "# Release steps\ntag, then promote",
		WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn, State: memstore.StateActive, WorkspaceID: ws.ID}); err != nil {
		t.Fatal(err)
	}
	edit, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindProcedure, Slug: "release", Body: "# Release steps\npromote at once",
		WrittenBy: memstore.ByAssistant, ChangedBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelServer,
		State: memstore.StateActive, WorkspaceID: ws.ID, ExpectedVersion: 1, FromConversation: true})
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.UndoMemoryWrite(ctx, f.a.m.id, edit.ID, 2, "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	e, err := f.db.GetMemoryEntry(ctx, f.a.m.id, got.ID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if e.Version != 3 || e.WrittenBy != memstore.ByAssistant || e.Confirmed || e.Trust != memstore.LevelOwn ||
		e.WorkspaceID != ws.ID || e.Share != memstore.ShareMine || e.Body != "# Release steps\ntag, then promote" {
		t.Fatalf("the restored version = %+v; want version 1's author, trust, scope and share", e)
	}
	v, err := f.db.MemoryVersions(ctx, f.a.m.id, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v[0].WrittenBy != memstore.ByAssistant || v[0].ChangedBy != memstore.ByPerson || v[0].Device != "dev-1" {
		t.Fatalf("the undo's version row = %+v; want the Assistant as author, the person only as who changed it", v[0])
	}

	if name := memfile.EntryName(e); name != "procedures/"+e.ID {
		t.Fatalf("MEMORY.md names the restored entry %q; want its folder and id", name)
	}
}

// Retiring a retired entry answers R-26 once the context has read its
// current version, before the context's level is weighed; an entry retired
// by the person after the read answers that it changed, and a path the
// context never read answers missing.
func TestMemoryRetireOfARetiredEntryAnswersAlreadyRetired(t *testing.T) {
	f := newStoreMemFixture(t)
	f.a.mustWrite("lessons/merge-habits.md", "lesson", "rebase before merging")
	if _, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/merge-habits.md", Reason: "no longer true"}); perr != nil {
		t.Fatal(perr)
	}
	f.a.c.level = noLevels(f.svc)
	_, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/merge-habits.md", Reason: "again"})
	refused(t, "retire a retired entry", perr, refuseRetired("lessons/merge-habits.md"))

	f.a.c.level = f.a.level
	read := f.a.mustWrite("lessons/ci-cache.md", "lesson", "clear the cache on a red build")
	if _, err := f.db.RetireMemoryEntry(t.Context(), f.a.m.id, read.ID, memstore.Retire{By: memstore.ByPerson, ExpectedVersion: read.Version}); err != nil {
		t.Fatal(err)
	}
	_, perr = f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/ci-cache.md", Reason: "done"})
	refused(t, "retire an entry the person retired after the read", perr, refuseChanged("lessons/ci-cache.md", read.Version, read.Version+1))

	_, perr = f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/never-read.md", Reason: "done"})
	refused(t, "retire a path never read", perr, refuseMissing("lessons/never-read.md"))
}

// A context whose level is not person, server or own cannot retire any
// entry, one it wrote itself included; the entry keeps its state and
// version. With no stored level every context is outside.
func TestMemoryRetireRefusedBelowOwn(t *testing.T) {
	f := newStoreMemFixture(t)
	if _, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, memstore.Write{Kind: memstore.KindProcedure, Slug: "release",
		Body: "# Release steps\ntag, wait for CI, promote", WrittenBy: memstore.ByPerson,
		SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson}); err != nil {
		t.Fatal(err)
	}
	f.a.c.level = noLevels(f.svc)
	f.a.mustWrite("lessons/merge-habits.md", "lesson", "rebase before merging")
	for _, path := range []string{"procedures/release.md", "lessons/merge-habits.md"} {
		before, perr := f.a.read(path)
		if perr != nil {
			t.Fatal(perr)
		}
		_, perr = f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: path, Reason: "no longer true"})
		refused(t, "retire "+path, perr, refuseLowRetire(path, protocol.ContextLevelOutside))
		after, perr := f.a.read(path)
		if perr != nil || after.Entry.State != before.Entry.State || after.Entry.Version != before.Entry.Version {
			t.Errorf("%s after a refused retire = %+v, %v; want state %s version %d", path, after.Entry, perr, before.Entry.State, before.Entry.Version)
		}
	}
}
