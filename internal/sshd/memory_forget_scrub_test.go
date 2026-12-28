package sshd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Forget of a rule saved from a rule request leaves its words in no
// request, closes the request, replaces its chip in the conversation with
// a closed one, and leaves neither the words nor the entry's name in
// MEMORY.md, AGENTS.md or CLAUDE.md.
func TestForgetScrubsRequestsAndInstructionFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var db *store.DB
	var svc *assistant.Service
	e := newTestEnv(t, func(c *Config) {
		var ok bool
		if db, ok = testDBOK(c.Store); !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory = true
		db.SetAssistantMemory(true)
		memory := assistant.StoreMemory{DB: db}
		svc = assistant.New(assistant.Config{Store: db, Dir: dir, Memory: true, Rules: db, MemoryIndex: memory, MemoryStore: memory})
		c.Services.Assistant = svc
		c.Services.MemberRules = db
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
		c.RewriteMemoryFiles = svc.RewriteMemoryFiles
		c.RecordScreens = svc.RecordScreens
	})
	ctx := t.Context()
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	const words = "ask me about database migrations first"
	req := store.PresentRequest{MemberID: a.ID, WorkspaceID: string(e.ws.ID), Kind: "rule", Key: "k1", PayloadHash: "hash-k1",
		Subject: `{"workspace":"` + string(e.ws.ID) + `"}`, Reason: "You asked to be asked first.", Body: `{"words":"` + words + `"}`,
		State: "parked", Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(ctx, &req); err != nil {
		t.Fatal(err)
	}
	rule, _, err := db.AddMemberRuleFromRequest(ctx, store.RuleWrite{Member: a.ID, Words: words, Source: "message", SourceRef: req.ID,
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}, req.ID, req.PayloadHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := db.GetMemoryEntry(ctx, a.ID, rule.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	file := func(name string) string {
		t.Helper()
		b, rerr := os.ReadFile(filepath.Join(scheduler.AssistantInstructionsDir(dir, a.ID), name))
		if rerr != nil {
			t.Fatal(rerr)
		}
		return string(b)
	}
	if err = svc.RewriteMemoryFiles(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if text := file("MEMORY.md"); !strings.Contains(text, words) || !strings.Contains(text, entry.Slug) {
		t.Fatalf("MEMORY.md before Forget lacks the rule:\n%s", text)
	}

	if perr := memoryCaller(t, e, a.ID, "dev-a")(protocol.MethodAssistantMemoryForget,
		protocol.AssistantMemoryForgetParams{ID: entry.ID, ExpectedVersion: entry.Version, Confirm: true}, nil); perr != nil {
		t.Fatal(perr)
	}

	got, err := db.PresentRequest(ctx, a.ID, req.ID)
	if err != nil || got.State != protocol.PresentClosed || got.Body != "{}" || got.Reason != "" || got.PayloadHash != "" {
		t.Fatalf("request after Forget = %+v, %v; want it closed with no words", got, err)
	}
	for _, name := range []string{"MEMORY.md", "AGENTS.md", "CLAUDE.md"} {
		if text := file(name); strings.Contains(text, words) || strings.Contains(text, entry.Slug) {
			t.Fatalf("%s after Forget still names the rule:\n%s", name, text)
		}
	}
	log, err := acphost.OpenLogReadOnly(filepath.Join(dir, string(a.ID), "items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	items, err := log.ReadAfter(0, 100)
	if err != nil || len(items) == 0 {
		t.Fatalf("conversation = %+v, %v; want the closed chip", items, err)
	}
	last := items[len(items)-1]
	if last.Kind != acphost.KindScreen || last.Screen.RequestID != req.ID || last.Screen.State != protocol.PresentClosed ||
		last.Screen.Rule != nil || last.Screen.RuleID != "" {
		t.Fatalf("last item = %+v; want the request's chip replaced by a closed one", last)
	}
}
