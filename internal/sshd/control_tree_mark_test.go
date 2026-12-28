package sshd

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// A member who takes another member's session's control lease marks its
// tree; the owner taking it marks nothing.
func TestTeammatesLeaseMarksTheTree(t *testing.T) {
	e, own := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	_, admin := addMember(t, e, "Ann", domain.RoleAdmin, false)
	steered := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), steered); err != nil {
		t.Fatal(err)
	}
	lease := func(who domain.MemberID, run *domain.Run, want bool) {
		t.Helper()
		stream, ack, err := e.srv.Local(who).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-" + string(who)})
		if err != nil || !ack.HasControl {
			t.Fatalf("lease of %s for %s: %+v, %v", run.ID, who, ack, err)
		}
		defer func() { _ = stream.Close() }()
		if marked, err := e.db.TreeMarked(t.Context(), run.ID); err != nil || marked != want {
			t.Fatalf("TreeMarked(%s) after %s's lease = %v, %v; want %v", run.ID, who, marked, err, want)
		}
	}
	lease(e.member.ID, own, false)
	lease(admin.ID, steered, true)
}
