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
			"accepted: the restart at mem-32 comes once the agent's turn has ended\nThe restart stops:\n- Terminal build, running\n- Every other process in the sandbox, and files in memory file systems\n"},
		{"too soon", &fakeReply{result: protocol.RunSizeSetResult{Outcome: "too_soon", Detail: "the session changed size at 2026-12-18T09:00:00Z; it may change again at 2026-12-18T09:10:00Z", Until: "2026-12-18T09:10:00Z"}},
			"too_soon: the session changed size at 2026-12-18T09:00:00Z; it may change again at 2026-12-18T09:10:00Z\n"},
		{"no room", &fakeReply{result: protocol.RunSizeSetResult{Outcome: "no_room", Detail: "this machine has no room for mem-32 right now.\nA sandbox of mem-32 may hold 16.5 GiB more than one of base.\nAvailable on this machine: 20.0 GiB.\nKept free: 12.8 GiB.\nSet aside for other sandboxes: 4.0 GiB.\nSet aside for what this session does not use of its size: 1.5 GiB.\nmem-4 fits."}},
			"no_room: this machine has no room for mem-32 right now.\nA sandbox of mem-32 may hold 16.5 GiB more than one of base.\nAvailable on this machine: 20.0 GiB.\nKept free: 12.8 GiB.\nSet aside for other sandboxes: 4.0 GiB.\nSet aside for what this session does not use of its size: 1.5 GiB.\nmem-4 fits.\n"},
		{"off", &fakeReply{err: &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.size.request: " + protocol.SessionSizesOff}}, ""},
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
