package assistant

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// memContexts keeps contexts and their read drops in memory.
type memContexts struct {
	contextlevel.Store
	st    map[contextlevel.Ref]contextlevel.State
	drops map[contextlevel.Ref][]contextlevel.Drop
}

func (m *memContexts) Current(_ context.Context, r contextlevel.Ref) (contextlevel.State, error) {
	if st, ok := m.st[r]; ok {
		return st, nil
	}
	return contextlevel.Unknown, nil
}

func (m *memContexts) Lower(_ context.Context, r contextlevel.Ref, s contextlevel.Seen) (contextlevel.State, error) {
	cur, ok := m.st[r]
	if !ok {
		return contextlevel.State{}, errors.New("no context")
	}
	next := contextlevel.Combine(cur, s)
	if next.ReadLevel < cur.ReadLevel {
		m.drops[r] = append(m.drops[r], contextlevel.Drop{Kind: contextlevel.DropRead, Level: next.ReadLevel, Method: s.Method})
	}
	m.st[r] = next
	return next, nil
}

func (m *memContexts) Drops(_ context.Context, r contextlevel.Ref) ([]contextlevel.Drop, error) {
	return m.drops[r], nil
}

// A connector prompt lowers the conversation but not what it has read, so
// the next connector prompt is accepted; once a turn read a teammate's
// mail, a connector prompt is refused, naming that read.
func TestConnectorPromptRefusedAfterAReadThatFollowsAConnectorPrompt(t *testing.T) {
	ref := contextlevel.Ref{Member: "m1", Kind: contextlevel.KindConversation, Generation: 2}
	contexts := &memContexts{st: map[contextlevel.Ref]contextlevel.State{ref: contextlevel.Start(contextlevel.Seen{Level: contextlevel.Server})},
		drops: map[contextlevel.Ref][]contextlevel.Drop{}}
	svc := &Service{cfg: Config{Sandbox: true, Contexts: contexts, Levels: &contextlevel.Resolver{}}}
	connector := Origin{AssistantOrigin: protocol.AssistantOrigin{Door: protocol.AssistantDoorConnector, Client: "ChatGPT"}}
	for i := range 2 {
		if err := svc.connectorPrompt(t.Context(), "m1", 2, connector); err != nil {
			t.Fatalf("connector prompt %d after only connector prompts: %v", i+1, err)
		}
	}
	if st := contexts.st[ref]; st.Level != contextlevel.Outside || st.ReadLevel != contextlevel.Server {
		t.Fatalf("context after connector prompts = %+v; want level outside, read level server", st)
	}
	if _, err := contexts.Lower(t.Context(), ref, contextlevel.Seen{Level: contextlevel.Team, Method: protocol.MethodCoordMessagesList}); err != nil {
		t.Fatal(err)
	}
	err := svc.connectorPrompt(t.Context(), "m1", 2, connector)
	want := "assistant.ask: this conversation has read a teammate's words (coord.messages.list); start a new conversation in Cloudfield to ask from ChatGPT"
	if err == nil || err.Error() != want || !errors.Is(err, ErrConversationRead) {
		t.Fatalf("connector prompt after a teammate's mail was read = %v; want %q", err, want)
	}
	if err = svc.connectorPrompt(t.Context(), "m1", 2, Door(protocol.AssistantDoorDashboard)); err != nil {
		t.Fatalf("a dashboard prompt is refused: %v", err)
	}
}
