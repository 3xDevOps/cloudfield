package sshd

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	var limit protocol.LiveSessionLimit
	if err := json.Unmarshal(perr.Data, &limit); err != nil || !slices.Equal(limit.Holding, []protocol.LiveSession{{RunID: string(e.run.ID), Title: e.run.Task}}) {
		t.Fatalf("refusal data = %s, %v; want the session that holds a sandbox", perr.Data, err)
	}
	if n, err := e.db.OpenLaunchIntents(t.Context()); err != nil || n != 0 {
		t.Fatalf("launches waiting after the refusal = %d, %v; want none", n, err)
	}
}

// A refusal at the live session limit lists to its caller only the
// sessions that caller may free: the limit counts the sessions' owner, who
// can be another member, with sessions in workspaces the caller cannot see.
func TestALimitRefusalListsOnlyTheSessionsTheCallerMayFree(t *testing.T) {
	t.Parallel()
	e := newAccessEnv(t, nil)
	if err := e.db.GrantWorkspace(t.Context(), e.wsA.ID, e.b.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	add := func(ws domain.WorkspaceID, task string) *domain.Run {
		t.Helper()
		r := &domain.Run{WorkspaceID: ws, MemberID: e.b.ID, Task: task, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-" + task}
		if err := e.db.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	shared, private := add(e.wsA.ID, "shared"), add(e.wsB.ID, "private")
	e.runs.setErr(&store.LiveSessionLimitError{Member: "B", Live: 2, Limit: 2, Holding: []store.LiveSession{{ID: shared.ID, Title: "shared"}, {ID: private.ID, Title: "private"}}})
	_, perr := callJSON(t, e.testEnv, e.a.ID, protocol.MethodRunKill, protocol.RunIDParams{RunID: string(shared.ID)})
	var limit protocol.LiveSessionLimit
	if perr == nil || json.Unmarshal(perr.Data, &limit) != nil || !slices.Equal(limit.Holding, []protocol.LiveSession{{RunID: string(shared.ID), Title: "shared"}}) {
		t.Fatalf("refusal %v with data %s; want only the session in the caller's workspace", perr, perr.Data)
	}
	_, perr = callJSON(t, e.testEnv, e.b.ID, protocol.MethodRunKill, protocol.RunIDParams{RunID: string(private.ID)})
	if perr == nil || json.Unmarshal(perr.Data, &limit) != nil || len(limit.Holding) != 2 {
		t.Fatalf("refusal to the owner %v with data %s; want both sessions", perr, perr.Data)
	}
}
