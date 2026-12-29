package assistant

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// memoryReads counts every read of M's tables and conversation marks.
type memoryReads struct{ n atomic.Int64 }

type countedStore struct {
	*store.DB
	reads *memoryReads
}

func (s countedStore) MemoryRead(ctx context.Context, m domain.MemberID) (bool, error) {
	s.reads.n.Add(1)
	return s.DB.MemoryRead(ctx, m)
}

func (s countedStore) PrivateRead(ctx context.Context, m domain.MemberID) (bool, error) {
	s.reads.n.Add(1)
	return s.DB.PrivateRead(ctx, m)
}

func (s countedStore) EnforcedNarrowings(ctx context.Context, m domain.MemberID, now time.Time) ([]store.MemberRule, error) {
	s.reads.n.Add(1)
	return s.DB.EnforcedNarrowings(ctx, m, now)
}

func (s countedStore) ListMemberRules(ctx context.Context, m domain.MemberID, q store.RuleList) ([]store.MemberRule, error) {
	s.reads.n.Add(1)
	return s.DB.ListMemberRules(ctx, m, q)
}

type countedIndex struct {
	StoreMemory
	reads *memoryReads
}

func (i countedIndex) ListMemoryEntries(ctx context.Context, m domain.MemberID, q memstore.List) ([]memstore.Entry, memstore.Page, error) {
	i.reads.n.Add(1)
	return i.StoreMemory.ListMemoryEntries(ctx, m, q)
}

func (i countedIndex) MemoryRules(ctx context.Context, m domain.MemberID) ([]memfile.Rule, error) {
	i.reads.n.Add(1)
	return i.StoreMemory.MemoryRules(ctx, m)
}

// On a server where -assistant-memory was never on, a connector reply, a
// confirmed call, a conversation's instruction files and a preference
// change read neither M's tables nor the conversation marks, and answer as
// before.
func TestMemoryNeverOnReadsNoMemoryTable(t *testing.T) {
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dm := &domain.Member{DisplayName: "member-a", TailnetLogin: "member-a@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), dm); err != nil {
		t.Fatal(err)
	}
	if err = db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: dm.ID, Agent: "claude", HarnessSessionID: "sess-a"}); err != nil {
		t.Fatal(err)
	}
	reads := &memoryReads{}
	st := countedStore{DB: db, reads: reads}
	svc := New(Config{Dir: t.TempDir(), Store: st, Host: &fakeHost{}, Rules: st, MemoryIndex: countedIndex{StoreMemory{DB: db}, reads},
		MemoryNeverOn: true, Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })

	const reply = "Done. I will keep every summary under five lines."
	if got, rerr := svc.ConnectorReply(t.Context(), dm.ID, reply); rerr != nil || got != reply {
		t.Fatalf("reply = %q, %v; want it unchanged", got, rerr)
	}
	m := inTurn(svc.member(dm.ID))
	m.mu.Lock()
	m.origin = ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"})
	m.mu.Unlock()
	_ = svc.approver(m)(t.Context(), messageRun())
	c := pendingCards(t, svc, m)[0]
	if c.ConnectorHidden || c.PrivateRead != "" || c.AskedBy != nil {
		t.Fatalf("card = %+v; want today's card", c)
	}
	if pushed, perr := svc.PendingCards(t.Context(), dm.ID); perr != nil || len(pushed) != 1 || pushed[0].Private {
		t.Fatalf("pushed cards = %+v, %v; want today's card", pushed, perr)
	}
	if _, _, err = svc.CardState(t.Context(), dm.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.writeInstructions(t.Context(), dm.ID); err != nil {
		t.Fatal(err)
	}
	if err = svc.RewriteMemoryFiles(t.Context(), dm.ID); err != nil {
		t.Fatalf("rewrite after a preference change = %v", err)
	}
	if n := reads.n.Load(); n != 0 {
		t.Fatalf("%d reads of memory tables or marks on a server where memory was never on", n)
	}
}
