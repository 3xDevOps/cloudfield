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

// parseKnowledge refuses, before any call, an empty item ID and a flag the
// command would not send.
func TestParseKnowledgeRefusesWhatItWouldDrop(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"edit", "--version", "1", "", "new text"}, "expected an item ID, then the text"},
		{[]string{"supersede", "", "Go"}, "expected an item ID, then the text"},
		{[]string{"show", ""}, "the item ID is empty"},
		{[]string{"withdraw", " "}, "the item ID is empty"},
		{[]string{"activate", "--version", "1", ""}, "the item ID is empty"},
		{[]string{"supersede", "--scope", "repository", "kn-x", "Go"}, "flag provided but not defined: -scope"},
		{[]string{"supersede", "--ref", "org/api", "kn-x", "Go"}, "flag provided but not defined: -ref"},
		{[]string{"supersede", "--version", "1", "kn-x", "Go"}, "flag provided but not defined: -version"},
		{[]string{"withdraw", "--version", "1", "kn-x"}, "flag provided but not defined: -version"},
		{[]string{"edit", "--version", "1", "--scope", "path", "kn-x", "text"}, "flag provided but not defined: -scope"},
		{[]string{"restore", "--reason", "back", "kn-x"}, "flag provided but not defined: -reason"},
	} {
		if _, err := parseKnowledge(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseKnowledge(%q) = %v, want an error containing %q", tc.args, err, tc.want)
		}
	}
}

// A given --expires is always sent, so the server refuses --expires 0s
// instead of storing a rule that never expires.
func TestKnowledgeWriteSendsAGivenExpiry(t *testing.T) {
	c, reply := memoryControl(t, protocol.MethodKnowledgeWrite, protocol.KnowledgeItemResult{})
	call, err := parseKnowledge([]string{"write", "--directive", "--expires", "0s", "Hold merges"})
	if err != nil {
		t.Fatal(err)
	}
	if err = call(c, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if got := string(reply.params()); !strings.Contains(got, `"expires_at":`) {
		t.Fatalf("knowledge.write params = %s; want expires_at for --expires 0s", got)
	}
}

// A --help in a rule's text after -- is text: dispatch reports the flag
// error instead of printing help.
func TestKnowledgeHelpAfterDashesIsText(t *testing.T) {
	err := dispatch([]string{"knowledge", "edit", "--version", "1", "--expires", "1h", "kn-x", "--", "Never", "pass", "--help"})
	if err == nil || !strings.Contains(err.Error(), "flag provided but not defined: -expires") {
		t.Fatalf("dispatch = %v; want the --expires flag refused", err)
	}
}

// After a flag error the usage is printed whole and the help hint, naming
// the subcommand that failed, follows on its own line.
func TestKnowledgeFlagErrorHintOnItsOwnLine(t *testing.T) {
	err := dispatch([]string{"knowledge", "withdraw", "--scope", "x", "kn-x"})
	want := "knowledge withdraw: flag provided but not defined: -scope\n" + knowledgeUsage + "\nsee cloudfield knowledge withdraw --help"
	if err == nil || err.Error() != want {
		t.Fatalf("dispatch = %v\nwant %s", err, want)
	}
}

// ls prints a scope ref's control characters as spaces, as show does.
func TestKnowledgeLsPrintsTheScopeRefSafely(t *testing.T) {
	var out strings.Builder
	err := printKnowledgeList(&out, []protocol.KnowledgeItem{{ID: "kn-x", Version: 1, Type: "rule", State: "proposed", Scope: "path", ScopeRef: "a/*\x1b[2Jb", Title: "Path rule"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out.String(), '\x1b') || !strings.Contains(out.String(), "path a/* [2Jb") {
		t.Fatalf("ls printed %q; want the escape as a space", out.String())
	}
}

// search --sessions asks for session outcomes only.
func TestKnowledgeSearchSendsSessions(t *testing.T) {
	c, reply := memoryControl(t, protocol.MethodKnowledgeSearch, protocol.KnowledgeListResult{})
	call, err := parseKnowledge([]string{"search", "--sessions", "parser"})
	if err != nil {
		t.Fatal(err)
	}
	if err = call(c, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(reply.params()), `{"workspace_id":"ws-api","words":"parser","sessions":true}`; got != want {
		t.Fatalf("knowledge.search params = %s, want %s", got, want)
	}
}
