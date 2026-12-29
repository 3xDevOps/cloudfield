package assistant

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The rules a conversation loaded are recorded when it opens; a rewrite of
// the files alone leaves that record as it was.
func TestFileRewriteKeepsWhatTheConversationLoaded(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	files := f.files(t)
	add := func(words string) *store.MemberRule {
		t.Helper()
		r, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: f.a.m.id, Words: words, Source: "settings", SaidAt: time.Now(),
			Actor: store.RuleActor{Via: "dashboard"}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := add("keep every summary under five lines")
	conv, err := files.open(ctx, f.a.m.id, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	if !conv.loaded[first.ID] {
		t.Fatalf("loaded at open = %v; want %s", conv.loaded, first.ID)
	}
	for i := range 40 {
		add(fmt.Sprintf("rule %d: %s", i, strings.Repeat("prefer small reviewed changes ", 15)))
	}
	if err = files.rewrite(ctx, f.a.m.id, false); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(scheduler.AssistantInstructionsDir(files.dir, f.a.m.id), "MEMORY.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), first.Words) {
		t.Fatal("the rewritten MEMORY.md still holds the first rule; the test needs it left out")
	}
	if _, left, lerr := f.db.RulesForMemory(ctx, f.a.m.id, time.Now()); lerr != nil || slices.Contains(left, first.ID) {
		t.Fatalf("left out after a rewrite = %v, %v; want the rule the conversation loaded kept out of it", left, lerr)
	}
	e, err := f.db.GetMemoryEntry(ctx, f.a.m.id, first.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.db.ForgetMemoryEntry(ctx, f.a.m.id, e.ID, e.Version, memstore.PurgeForget, "dev-a",
		func([]memstore.PurgedEntry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got, gerr := f.db.GetMemberRule(ctx, f.a.m.id, first.ID); gerr != nil || got.Held || got.State != "retired" {
		t.Fatalf("after Forget = %+v, %v; want it retired", got, gerr)
	}
	if _, err = files.open(ctx, f.a.m.id, false, "open"); err != nil {
		t.Fatal(err)
	}
	if _, left, lerr := f.db.RulesForMemory(ctx, f.a.m.id, time.Now()); lerr != nil || len(left) == 0 {
		t.Fatalf("left out after the next open = %v, %v; want the rules that did not fit", left, lerr)
	}
}
