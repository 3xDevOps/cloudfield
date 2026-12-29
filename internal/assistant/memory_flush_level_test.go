package assistant

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A conversation below server keeps its level for the flush turn: the
// flush's write is stored kept apart, with the conversation's level as its
// trust, and the new conversation opens with no notice.
func TestMemoryFlushOfALowConversationKeepsItsWriteApart(t *testing.T) {
	connector := Origin{AssistantOrigin: protocol.AssistantOrigin{Door: protocol.AssistantDoorConnector, Client: "ChatGPT"}}
	for _, tc := range []struct {
		name  string
		lower func(w *flushWorld)
		trust protocol.ContextLevel
	}{
		{"connector prompt", func(w *flushWorld) {
			e, err := w.svc.Prompt(w.t.Context(), w.member, "hello", "k1", nil, connector)
			if err != nil {
				w.t.Fatal(err)
			}
			w.until(e.ID, protocol.AssistantQueueDone)
		}, protocol.ContextLevelOutside},
		{"teammate's mail", func(w *flushWorld) {
			w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
			ref := contextlevel.Ref{Member: w.member, Kind: contextlevel.KindConversation}
			if _, err := w.db.Lower(w.t.Context(), ref, contextlevel.Seen{Level: contextlevel.Team, Method: protocol.MethodCoordMessagesList}); err != nil {
				w.t.Fatal(err)
			}
		}, protocol.ContextLevelTeam},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFlushWorld(t, true, true)
			configure := w.configure
			w.configure = func(c *Config) {
				configure(c)
				c.MemoryStore, c.Contexts = StoreMemory{DB: w.db}, w.db
				c.Levels = &contextlevel.Resolver{Trees: w.db, Logins: w.db,
					Holder:  func(domain.RunID) domain.MemberID { return "" },
					Reaches: func(context.Context, domain.MemberID, domain.WorkspaceID) (bool, error) { return true, nil }}
			}
			var res protocol.AssistantMyMemoryWriteResult
			var writeErr error
			w.onFlush = func() {
				var r protocol.AssistantMyMemoryWriteResult
				err := w.call(protocol.MethodAssistantMyMemoryWrite,
					protocol.AssistantMyMemoryWriteParams{Path: "lessons/flushed.md", Kind: "lesson", Body: "kept from the conversation"}, &r)
				w.mu.Lock()
				res, writeErr = r, err
				w.mu.Unlock()
			}
			w.start()
			tc.lower(w)
			st, err := w.db.Current(t.Context(), contextlevel.Ref{Member: w.member, Kind: contextlevel.KindConversation})
			if err != nil || protocolLevel(st) != tc.trust {
				t.Fatalf("conversation before New conversation = %+v, %v, want %s", st, err, tc.trust)
			}
			w.reset()
			w.mu.Lock()
			id, gotErr := res.ID, writeErr
			w.mu.Unlock()
			if w.flushes() != 1 || gotErr != nil {
				t.Fatalf("flush prompts = %d, write = %v, want one flush whose write passed", w.flushes(), gotErr)
			}
			e, err := w.db.GetMemoryEntry(t.Context(), w.member, id, memstore.AudiencePage)
			if err != nil {
				t.Fatal(err)
			}
			if e.State != memstore.StateQuarantined || e.Trust != tc.trust {
				t.Fatalf("flushed entry: state %s trust %s, want quarantined at %s", e.State, e.Trust, tc.trust)
			}
			if n := w.notices(); len(n) != 0 {
				t.Fatalf("notices after a flush that worked = %q", n)
			}
		})
	}
}
