package server

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestServerRegistersEachMethodOnce builds the server as cmd/cloudfield-server
// does with -assistant-memory on (git-view needs a host that can fork a
// view, so it stays off here): it starts, so no control method was
// registered twice; each method of the member's memory and rules reaches a
// handler; and the Assistant's tool list with memory on names each tool
// once, so no tool silently replaced another.
func TestServerRegistersEachMethodOnce(t *testing.T) {
	root := t.TempDir()
	s, err := New(t.Context(), Config{DataDir: root, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36",
		AssistantMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ada := memoryMember(t, s, "Ada")
	for _, method := range []string{
		protocol.MethodAssistantMemoryList, protocol.MethodAssistantMemoryRead, protocol.MethodAssistantMemoryHistory,
		protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryShare,
		protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryQuarantineDrop,
		protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryReview,
		protocol.MethodMemberRulesList, protocol.MethodMemberRulesRead, protocol.MethodMemberRulesAdd, protocol.MethodMemberRulesEdit,
		protocol.MethodMemberRulesSetState, protocol.MethodMemberRulesUndo, protocol.MethodMemberRulesLiftHold,
		protocol.MethodMemberRulesRemove, protocol.MethodMemberRulesDismiss, protocol.MethodMemberRulesRequest, protocol.MethodAssistantSettings,
	} {
		if _, perr := s.ssh.Local(ada).Call(t.Context(), method, json.RawMessage(`{}`)); perr != nil && perr.Code == protocol.CodeMethodNotFound {
			t.Errorf("%s has no handler: %v", method, perr)
		}
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	ops.RegisterAssistant(srv, func(context.Context, string, any, any) error { return nil }, true, true, func(string) bool { return true })
	st, ct := mcp.NewInMemoryTransports()
	if _, err = srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	offered := 0
	for _, o := range ops.Ops {
		if o.Tier != ops.TierNone {
			offered++
		}
	}
	if len(list.Tools) != offered {
		t.Fatalf("the Assistant lists %d tools for %d offered ops; a name was registered twice", len(list.Tools), offered)
	}
}
