package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// cloudfield discard lists what the kept checkout holds before it asks,
// discards only on a yes or --yes, and prints the server's refusal as it
// is.
func TestDiscardListsWhatIsLostAndAsks(t *testing.T) {
	stash := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1", Outcome: "checkout-kept",
		Error: "it holds work a commit cannot carry:\na stash (\"WIP on main\")", Kept: true}
	failed := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1-api", Outcome: "publish-failed", Head: "5f3e2a1c9b", Kept: true}
	list := "session r1's kept checkout holds work its branches lack:\n" +
		"  cloudfield/run-fix-1: the server keeps its checkout\n" +
		"    it holds work a commit cannot carry:\n" +
		"    a stash (\"WIP on main\")\n" +
		"  cloudfield/run-fix-1-api: the final publish failed, commit 5f3e2a1c9b\n"
	busy := &protocol.Error{Code: protocol.CodeInvalidState, Message: "session r1: it has a sandbox, or one is starting or ending"}
	unknown := &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: run.discard"}
	for _, tc := range []struct {
		name             string
		refusals         []protocol.PublishRefusal
		yes, interactive bool
		answer           string
		refusal          *protocol.Error
		discarded        bool
		wantErr          string
	}{
		{name: "confirmed", refusals: []protocol.PublishRefusal{stash, failed}, interactive: true, answer: "y\n", discarded: true},
		{name: "declined", refusals: []protocol.PublishRefusal{stash, failed}, interactive: true, answer: "n\n", wantErr: named("cloudfield discard: nothing of r1 was discarded")},
		{name: "no terminal", refusals: []protocol.PublishRefusal{stash, failed}, wantErr: named("--yes is required because cloudfield discard deletes that work: cloudfield discard r1 --yes")},
		{name: "yes", refusals: []protocol.PublishRefusal{stash, failed}, yes: true, discarded: true},
		{name: "nothing kept", wantErr: "session r1 has no kept checkout to discard"},
		{name: "refused", refusals: []protocol.PublishRefusal{stash}, yes: true, refusal: busy, wantErr: busy.Error()},
		{name: "older server", refusals: []protocol.PublishRefusal{stash}, yes: true, refusal: unknown, wantErr: "the server is older than this CLI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discard := &fakeReply{result: struct{}{}, err: tc.refusal}
			c := fakeControlMethods(t, map[string]*fakeReply{
				protocol.MethodRunGet:     {result: protocol.RunResult{Run: protocol.Run{ID: "r1", Status: "abandoned", PublishRefusals: tc.refusals}}},
				protocol.MethodRunDiscard: discard,
			})
			var out bytes.Buffer
			err := discardKept(c, "r1", tc.yes, tc.interactive, strings.NewReader(tc.answer), &out)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("discard = %v, want %q", err, tc.wantErr)
			}
			if tc.refusals != nil && !strings.HasPrefix(out.String(), list[:strings.Index(list, "\n")+1]) {
				t.Errorf("discard printed %q, want what is lost first", out.String())
			}
			if len(tc.refusals) == 2 && !strings.HasPrefix(out.String(), list) {
				t.Errorf("discard printed %q, want it to start with\n%s", out.String(), list)
			}
			called := discard.params() != nil
			if wantCall := tc.discarded || tc.refusal != nil; called != wantCall || called && string(discard.params()) != `{"run_id":"r1"}` {
				t.Errorf("run.discard sent %s, want a call %v", discard.params(), wantCall)
			}
			if done := strings.HasSuffix(out.String(), "discarded session r1's kept checkout; its timeline names what it held\n"); done != tc.discarded {
				t.Errorf("discard printed %q, want the discard said %v", out.String(), tc.discarded)
			}
		})
	}
}
