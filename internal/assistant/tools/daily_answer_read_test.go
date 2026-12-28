package tools

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// replacingCaller is askCaller for a question the session replaces while
// the Assistant works.
type replacingCaller struct {
	mu sync.Mutex
	askCaller
}

func (c *replacingCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.askCaller.Call(ctx, method, params)
}

func (c *replacingCaller) replace(version int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.question.Version = version
}

// actionsBridge is the Assistant's tool list with both options on, calling
// the tool socket sock as the bridge does.
func actionsBridge(t *testing.T, sock string) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	ops.RegisterAssistant(srv, func(ctx context.Context, method string, params, out any) error {
		return coordtransport.ProtocolError(coordtransport.Call(ctx, sock, method, params, out))
	}, true, true, func(string) bool { return false })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// TestOnlyAVersionTheAssistantWasShownGetsACard: through the bridge and the
// socket, an answer to a replaced question gets a card only for a version
// cloudfield_needs_attention returned to the Assistant in its conversation:
// not one a refusal named, not one cloudfield_answer's own lookup read, and
// not a guess in a new conversation.
func TestOnlyAVersionTheAssistantWasShownGetsACard(t *testing.T) {
	caller := &replacingCaller{askCaller: askCaller{question: replacedQuestion(2)}}
	shown := &lockedVersions{}
	var mu sync.Mutex
	var cards []protocol.AssistantConfirmation
	srv := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Shown: shown,
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			mu.Lock()
			defer mu.Unlock()
			cards = append(cards, c)
			return nil
		}}
	cs := actionsBridge(t, serveServer(t, srv))
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text.WriteString(tc.Text)
			}
		}
		return text.String(), res.IsError
	}
	answer := func(version int) (string, bool) {
		return call("cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge", "version": version})
	}
	carded := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(cards)
	}

	if _, failed := call("cloudfield_needs_attention", map[string]any{}); failed {
		t.Fatal("cloudfield_needs_attention failed")
	}
	caller.replace(3)
	if text, failed := answer(2); !failed || !strings.Contains(text, "is at version 3 now") || carded() != 0 {
		t.Fatalf("answer to the version read before the replacement = %q, %d cards; want it refused", text, carded())
	}
	unread := "you have not read version 3 of question q-1"
	if text, failed := answer(3); !failed || !strings.Contains(text, unread) || carded() != 0 {
		t.Fatalf("answer to the version only a refusal named = %q, %d cards; want %q", text, carded(), unread)
	}
	if _, failed := call("cloudfield_needs_attention", map[string]any{}); failed {
		t.Fatal("cloudfield_needs_attention failed")
	}
	if text, failed := answer(3); failed || carded() != 1 {
		t.Fatalf("answer to the version read = %q, %d cards; want a card", text, carded())
	}

	shown.reset()
	caller.replace(4)
	if text, failed := answer(4); !failed || !strings.Contains(text, "you have not read version 4 of question q-1") || carded() != 1 {
		t.Fatalf("a guessed version in a new conversation = %q, %d cards; want it refused", text, carded())
	}
	pinned := map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge", "version": 4, "idempotency_key": wantAnswerKey("4", "option:merge")}
	if text, failed := call("cloudfield_answer", pinned); !failed || !strings.Contains(text, "you have not read version 4 of question q-1") || carded() != 1 {
		t.Fatalf("a guessed version under the card's own key = %q, %d cards; want it refused", text, carded())
	}
}

// lockedVersions is seenVersions for a socket that serves calls on their
// own goroutines.
type lockedVersions struct {
	mu   sync.Mutex
	seen seenVersions
}

func (v *lockedVersions) Saw(id string, version int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = seenVersions{}
	}
	v.seen.Saw(id, version)
}

// reset starts a new conversation.
func (v *lockedVersions) reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seen = nil
}

func (v *lockedVersions) Seen(id string, version int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.seen.Seen(id, version)
}
