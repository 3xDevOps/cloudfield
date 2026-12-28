package assistant

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// openedContexts records each context opened.
type openedContexts struct {
	contextlevel.Store
	opened  []contextlevel.Seen
	refs    []contextlevel.Ref
	lowered int
}

func (o *openedContexts) Open(_ context.Context, r contextlevel.Ref, s contextlevel.Seen) error {
	o.refs, o.opened = append(o.refs, r), append(o.opened, s)
	return nil
}

func (o *openedContexts) Lower(context.Context, contextlevel.Ref, contextlevel.Seen) (contextlevel.State, error) {
	o.lowered++
	return contextlevel.State{}, nil
}

// A new Claude Code conversation with the sandbox on opens at server;
// Codex, the sandbox off, or a conversation resumed without its stored
// context opens at outside. With the sandbox on Codex lowers a stored
// context to outside; Claude Code keeps it.
func TestConversationOpensItsContextAtItsStartLevel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sandbox bool
		agent   string
		row     store.AssistantSession
		want    contextlevel.Level
		lowers  bool
	}{
		{"claude, sandbox on", true, "claude", store.AssistantSession{Generation: 3}, contextlevel.Server, false},
		{"claude after a switch", true, "claude", store.AssistantSession{Generation: 3, Agent: "codex", HarnessSessionID: "s"}, contextlevel.Server, false},
		{"claude resumed", true, "claude", store.AssistantSession{Generation: 3, Agent: "claude", HarnessSessionID: "s"}, contextlevel.Outside, false},
		{"codex", true, "codex", store.AssistantSession{Generation: 3}, contextlevel.Outside, true},
		{"codex resumed", true, "codex", store.AssistantSession{Generation: 3, Agent: "codex", HarnessSessionID: "s"}, contextlevel.Outside, true},
		{"sandbox off", false, "claude", store.AssistantSession{Generation: 3}, contextlevel.Outside, false},
		{"codex, sandbox off", false, "codex", store.AssistantSession{Generation: 3, Agent: "codex", HarnessSessionID: "s"}, contextlevel.Outside, false},
	} {
		contexts := &openedContexts{}
		svc := &Service{cfg: Config{Sandbox: tc.sandbox, Contexts: contexts, Levels: &contextlevel.Resolver{}}}
		srv := &tools.Server{}
		if err := svc.openContext(t.Context(), srv, "m1", tc.agent, &tc.row); err != nil {
			t.Fatal(err)
		}
		wantRef := contextlevel.Ref{Member: "m1", Kind: contextlevel.KindConversation, Generation: 3}
		if len(contexts.opened) != 1 || contexts.opened[0].Level != tc.want || contexts.refs[0] != wantRef || srv.Ref() != wantRef {
			t.Fatalf("%s: opened %+v at %+v, socket ref %+v; want %s at %+v", tc.name, contexts.opened, contexts.refs, srv.Ref(), tc.want, wantRef)
		}
		if (contexts.lowered == 1) != tc.lowers || contexts.lowered > 1 {
			t.Fatalf("%s: lowered %d times; want lowered %v", tc.name, contexts.lowered, tc.lowers)
		}
		if srv.LevelGate != tc.sandbox {
			t.Fatalf("%s: level gate %v; want it on with the sandbox", tc.name, srv.LevelGate)
		}
	}
}
