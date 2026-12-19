package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestSizeSetPrintsTheServersAnswer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply *fakeReply
		want  string
	}{
		{"accepted", &fakeReply{result: protocol.RunSizeSetResult{Outcome: "accepted", Detail: "the restart at mem-32 comes once the agent's turn has ended",
			Stops: []string{"Terminal build, running", "Every other process in the sandbox, and files in memory file systems"}}},
			"session r1 accepted: the restart at mem-32 comes once the agent's turn has ended\nThe restart stops:\n- Terminal build, running\n- Every other process in the sandbox, and files in memory file systems\n"},
		{"too soon", &fakeReply{result: protocol.RunSizeSetResult{Outcome: "too_soon", Detail: "the session changed size at 2026-12-18T09:00:00Z; it may change again at 2026-12-18T09:10:00Z", Until: "2026-12-18T09:10:00Z"}},
			"session r1 too_soon: the session changed size at 2026-12-18T09:00:00Z; it may change again at 2026-12-18T09:10:00Z (ask again at 2026-12-18T09:10:00Z)\n"},
		{"off", &fakeReply{err: &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.size.request: this server has no size but base (session-sizes)"}}, ""},
	} {
		c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunSizeRequest: tc.reply})
		var out bytes.Buffer
		err := setSize(c, &out, "r1", "mem-32", "the build is killed at 16 GiB")
		if (err != nil) != (tc.reply.err != nil) || out.String() != tc.want {
			t.Errorf("%s: printed %q (%v), want %q", tc.name, out.String(), err, tc.want)
		}
		var sent protocol.RunSizeRequestParams
		if err = json.Unmarshal(tc.reply.got, &sent); err != nil || sent != (protocol.RunSizeRequestParams{RunID: "r1", Size: "mem-32", Reason: "the build is killed at 16 GiB"}) {
			t.Errorf("%s: sent %s, %v", tc.name, tc.reply.got, err)
		}
	}
	for _, args := range [][]string{nil, {"get"}, {"set"}, {"set", "r1"}, {"set", "r1", "mem-32"}, {"set", "r1", "mem-32", "extra", "--reason", "why"}} {
		if err := runSize(args); err == nil {
			t.Errorf("size %v was taken", args)
		}
	}
}
