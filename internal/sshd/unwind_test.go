package sshd

import (
	"fmt"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestRunUnwindNeedsSteerAndAHeldLease(t *testing.T) {
	e, run := newACPEnv(t)
	unwind := func(member domain.MemberID, seq int64, lease protocol.ACPLease) *protocol.Error {
		_, perr := callJSON(t, e, member, protocol.MethodRunUnwind, protocol.RunUnwindParams{RunID: string(run.ID), Seq: seq, RestoreFiles: true, ACPLease: lease})
		return perr
	}
	if perr := unwind(e.member.ID, 0, protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("unwind to no item: %v", perr)
	}
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	if perr := unwind(viewer.ID, 7, protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("unwind by a viewer: %v", perr)
	}
	writer, ack, err := e.srv.Local(e.member.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if perr := unwind(e.member.ID, 7, protocol.ACPLease{}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("unwind without the held lease: %v", perr)
	}
	done := fmt.Sprintf("unwind:%s:%s:7:false:true", run.ID, e.member.ID)
	if got := e.runs.count(done); got != 0 {
		t.Fatalf("refused unwinds ran %d times", got)
	}
	if perr := unwind(e.member.ID, 7, protocol.ACPLease{ControlSessionID: "tab-1", ControlGeneration: ack.ControlGeneration}); perr != nil {
		t.Fatalf("unwind by the lease holder: %v", perr)
	}
	if got := e.runs.count(done); got != 1 {
		t.Fatalf("ran %d times, want 1", got)
	}
}
