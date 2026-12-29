package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A conversation takes the start level of the agent that starts in it,
// whichever agent failed to start in it before and whatever level its
// stored context holds: Codex runs at outside, so its first memory write is
// kept apart.
func TestConversationTakesTheStartLevelOfTheAgentThatStarts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		first  string
		stored bool
	}{
		{"codex first", "", false},
		{"codex after claude failed to start", "claude", false},
		{"codex resumed with its context at server", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFlushWorld(t, true, true)
			w.caller = twoAgents{}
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
			w.host.onRequest = func(method string, _ json.RawMessage) {
				if method != acp.AgentMethodSessionPrompt {
					return
				}
				var r protocol.AssistantMyMemoryWriteResult
				err := w.call(protocol.MethodAssistantMyMemoryWrite,
					protocol.AssistantMyMemoryWriteParams{Path: "lessons/first.md", Kind: "lesson", Body: "prefer rebasing"}, &r)
				w.mu.Lock()
				res, writeErr = r, err
				w.mu.Unlock()
			}
			if tc.stored {
				if err := w.db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: w.member, Agent: "codex", HarnessSessionID: "harness-1"}); err != nil {
					t.Fatal(err)
				}
				ref := contextlevel.Ref{Member: w.member, Kind: contextlevel.KindConversation}
				if err := w.db.Open(t.Context(), ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
					t.Fatal(err)
				}
			}
			w.boot()
			if tc.first != "" {
				w.host.mu.Lock()
				w.host.startErr = errors.New("adapter failed")
				w.host.mu.Unlock()
				if _, err := w.svc.ensure(t.Context(), w.member, tc.first); err == nil {
					t.Fatalf("start %s with its adapter failing passed", tc.first)
				}
				w.host.mu.Lock()
				w.host.startErr = nil
				w.host.mu.Unlock()
			}
			if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
				t.Fatalf("start codex = %v, %v", live, err)
			}
			if st := w.conversationLevel(); st.Level != contextlevel.Outside || st.ReadLevel != contextlevel.Outside {
				t.Errorf("codex's conversation is at %+v, want outside", st)
			}
			w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
			w.mu.Lock()
			id, writeErr := res.ID, writeErr
			w.mu.Unlock()
			if writeErr != nil {
				t.Fatal(writeErr)
			}
			e, err := w.db.GetMemoryEntry(t.Context(), w.member, id, memstore.AudiencePage)
			if err != nil {
				t.Fatal(err)
			}
			if e.State != memstore.StateQuarantined || e.Trust != protocol.ContextLevelOutside {
				t.Fatalf("codex's first write: state %s trust %s, want kept apart at outside", e.State, e.Trust)
			}
		})
	}
}
