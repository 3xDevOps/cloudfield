package assistant

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// openedContexts records each context opened.
type openedContexts struct {
	contextlevel.Store
	opened []contextlevel.Seen
	refs   []contextlevel.Ref
}

func (o *openedContexts) Open(_ context.Context, r contextlevel.Ref, s contextlevel.Seen) error {
	o.refs, o.opened = append(o.refs, r), append(o.opened, s)
	return nil
}

func (o *openedContexts) Lower(context.Context, contextlevel.Ref, contextlevel.Seen) (contextlevel.State, error) {
	return contextlevel.State{}, nil
}

// A new Claude Code conversation with the sandbox on opens at server;
// Codex, the sandbox off, or a conversation resumed without its stored
// context opens at outside.
func TestConversationOpensItsContextAtItsStartLevel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sandbox bool
		agent   string
		row     store.AssistantSession
		want    contextlevel.Level
	}{
		{"claude, sandbox on", true, "claude", store.AssistantSession{Generation: 3}, contextlevel.Server},
		{"claude after a switch", true, "claude", store.AssistantSession{Generation: 3, Agent: "codex", HarnessSessionID: "s"}, contextlevel.Server},
		{"claude resumed", true, "claude", store.AssistantSession{Generation: 3, Agent: "claude", HarnessSessionID: "s"}, contextlevel.Outside},
		{"codex", true, "codex", store.AssistantSession{Generation: 3}, contextlevel.Outside},
		{"sandbox off", false, "claude", store.AssistantSession{Generation: 3}, contextlevel.Outside},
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
		if srv.LevelGate != tc.sandbox {
			t.Fatalf("%s: level gate %v; want it on with the sandbox", tc.name, srv.LevelGate)
		}
	}
}
