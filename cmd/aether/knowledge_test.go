package main

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A refused withdraw prints the server's refusal as it is, naming the call
// that withdraws the rule and who may make it.
func TestKnowledgeWithdrawShowsTheRefusal(t *testing.T) {
	refusal := "knowledge.invalidate: permission denied: a collaborator may propose a workspace rule; a workspace admin withdraws it (knowledge.invalidate kn-7vdys4dfm4, docs/knowledge.md)"
	c, reply := memoryControl(t, protocol.MethodKnowledgeInvalidate, nil)
	reply.err = &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
	call, err := parseKnowledge([]string{"withdraw", "--reason", "stale", "kn-7vdys4dfm4"})
	if err != nil {
		t.Fatal(err)
	}
	if err = call(c, &strings.Builder{}); err == nil || err.Error() != "rpc error -32001: "+refusal {
		t.Fatalf("cloudfield knowledge withdraw = %v; want the refusal verbatim", err)
	}
	if got, want := string(reply.params()), `{"workspace_id":"ws-api","id":"kn-7vdys4dfm4","reason":"stale"}`; got != want {
		t.Fatalf("knowledge.invalidate params = %s, want %s", got, want)
	}
}
