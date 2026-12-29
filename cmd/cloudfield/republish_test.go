package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// cloudfield republish asks for the publish again and prints what is still
// unpublished with git's error and the two ways on from the checkout the
// server keeps, failing; once every branch is published it says so. The
// server's refusal is printed as it is.
func TestRepublishCommand(t *testing.T) {
	failed := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1", Outcome: "publish-failed", Head: "5f3e2a1c9b",
		Error: "fatal: cannot lock ref 'refs/heads/cloudfield/run-fix-1':\nUnable to create 'refs/heads/cloudfield/run-fix-1.lock': File exists.", Retry: true, Kept: true}
	vm := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1-api", Outcome: "commit-failed", Error: "error: pre-commit hook failed",
		RetryReason: "the changes are on the session VM's disk", Kept: true}
	republish := &fakeReply{result: protocol.RunRepublishResult{PublishRefusals: []protocol.PublishRefusal{failed, vm}}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodRunRepublish: republish})

	out, err := captureStdout(t, func() error { return runRepublish([]string{"run-1"}) })
	var sent protocol.RunIDParams
	want := named("session run-1: cloudfield/run-fix-1 is not published: the final publish failed, commit 5f3e2a1c9b\n" +
		"session run-1: cloudfield/run-fix-1-api is not published: the final commit failed\n" +
		"git's error for cloudfield/run-fix-1:\n" +
		"  fatal: cannot lock ref 'refs/heads/cloudfield/run-fix-1':\n" +
		"  Unable to create 'refs/heads/cloudfield/run-fix-1.lock': File exists.\n" +
		"cloudfield/run-fix-1-api is not tried again: the changes are on the session VM's disk\n" +
		"publish again now: cloudfield republish run-1\n" +
		"work in the kept checkout: cloudfield resume run-1\n" +
		"delete it and the work only it holds: cloudfield discard run-1\n")
	if err == nil || err.Error() != "session run-1: 2 of its branches not published" || out != want ||
		json.Unmarshal(republish.params(), &sent) != nil || sent.RunID != "run-1" {
		t.Fatalf("republish = %q, %v, sent %s; want\n%s", out, err, republish.params(), want)
	}

	republish.answer(protocol.RunRepublishResult{PublishRefusals: []protocol.PublishRefusal{}})
	if out, err = captureStdout(t, func() error { return runRepublish([]string{"run-1"}) }); err != nil || out != "session run-1: no branch is left to publish; its timeline says what became of each\n" {
		t.Fatalf("republish with nothing left = %q, %v", out, err)
	}

	republish.mu.Lock()
	republish.err = &protocol.Error{Code: protocol.CodeInvalidState, Message: "run.republish: session run-1 is running; Cloudfield publishes its branch as it ends"}
	republish.mu.Unlock()
	out, err = captureStdout(t, func() error { return runRepublish([]string{"run-1"}) })
	if err == nil || !strings.Contains(err.Error(), "run.republish: session run-1 is running; Cloudfield publishes its branch as it ends") || out != "" {
		t.Fatalf("republish refused = %q, %v, want the server's message", out, err)
	}

	if err = runRepublish(nil); err == nil || err.Error() != named("usage: cloudfield republish <session-id>") {
		t.Fatalf("republish with no id = %v", err)
	}
}
