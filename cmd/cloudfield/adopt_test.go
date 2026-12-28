package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestAdoptCommand(t *testing.T) {
	adopt := &fakeReply{result: struct{}{}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodRunAdopt: adopt})

	out, err := captureStdout(t, func() error { return runAdopt([]string{"run-1"}) })
	var sent protocol.RunIDParams
	if err != nil || out != "session run-1 adopted: your grants now reach it\n" || json.Unmarshal(adopt.params(), &sent) != nil || sent.RunID != "run-1" {
		t.Fatalf("adopt = %q, %v, sent %s", out, err, adopt.params())
	}

	adopt.mu.Lock()
	adopt.err = &protocol.Error{Code: protocol.CodeDenied, Message: "run.adopt: session run-1 is not yours; only its owner can adopt it"}
	adopt.mu.Unlock()
	out, err = captureStdout(t, func() error { return runAdopt([]string{"run-1"}) })
	if err == nil || !strings.Contains(err.Error(), "run.adopt: session run-1 is not yours; only its owner can adopt it") || out != "" {
		t.Fatalf("adopt refused = %q, %v, want the server's message and no success line", out, err)
	}

	if err = runAdopt(nil); err == nil || err.Error() != named("usage: cloudfield adopt <session-id>") {
		t.Fatalf("adopt with no id = %v", err)
	}
}
