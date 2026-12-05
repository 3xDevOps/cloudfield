package sshd

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestServerLiveSessionLimit(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.runs.admitInto = e.store
	one, negative := 1, -1
	set := protocol.ServerLiveSessionLimitParams{MaxLiveSessionsPerMember: &one}

	// The seeded member is an admin, not a super admin.
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodServerLiveSessionLimit, set); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("set as an admin = %v; want CodeDenied", perr)
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodServerLiveSessionLimit, struct{}{}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("read as an admin = %v; want CodeDenied", perr)
	}
	asSuperAdmin(t, e)
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodServerLiveSessionLimit, struct{}{})
	var got protocol.ServerLiveSessionLimit
	if perr != nil || json.Unmarshal(raw, &got) != nil || got != (protocol.ServerLiveSessionLimit{MostLive: 1}) {
		t.Fatalf("read on a new server = %s, %v; want no limit and the seeded session counted", raw, perr)
	}
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodServerLiveSessionLimit, protocol.ServerLiveSessionLimitParams{MaxLiveSessionsPerMember: &negative}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("set to -1 = %v; want CodeInvalidParams", perr)
	}
	if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodServerLiveSessionLimit, set); perr != nil || json.Unmarshal(raw, &got) != nil || got.MaxLiveSessionsPerMember != 1 {
		t.Fatalf("set as a super admin = %s, %v; want 1", raw, perr)
	}

	// A launch that asked to wait for room is refused all the same.
	_, perr = callJSON(t, e, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "one more", Harness: "claude", Wait: true})
	const want = "Ada has 1 live session, the limit; close one or ask a super admin"
	if perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != want {
		t.Fatalf("launch at the limit = %v; want CodeInvalidState %q", perr, want)
	}
	if n, err := e.db.OpenLaunchIntents(t.Context()); err != nil || n != 0 {
		t.Fatalf("launches waiting after the refusal = %d, %v; want none", n, err)
	}
}
