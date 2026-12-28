package sshd

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAssistantReviewCompletesOnlyAReportedSuccess: the Assistant's
// run.review complete, from a card approved while the session's success
// awaited review and run after a relaunch reset it, or from a raw socket
// call, is judged on the session as it is then and closes nothing; a
// reported success still completes, and the dashboard's call is unchanged.
func TestAssistantReviewCompletesOnlyAReportedSuccess(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.runs.reviewFrom = e.store
	ctx := t.Context()
	relaunched := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "relaunched", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, relaunched); err != nil {
		t.Fatal(err)
	}
	if _, set, err := e.store.SetRunReview(ctx, relaunched.ID, domain.ReviewReady, ""); err != nil || !set {
		t.Fatalf("report a success: %v, set %v", err, set)
	}
	approved := false
	srv := &tools.Server{Caller: e.srv.AssistantLocal(e.member.ID), Member: string(e.member.ID), Access: true,
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			approved = true
			return nil
		}}
	review := func(id domain.RunID) json.RawMessage {
		raw, _ := json.Marshal(protocol.RunReviewParams{RunID: string(id), Action: protocol.RunReviewComplete})
		return raw
	}
	if _, set, err := e.store.SetRunReview(ctx, relaunched.ID, "", domain.ReviewReady); err != nil || !set {
		t.Fatalf("relaunch: %v, set %v", err, set)
	}
	want := "session " + string(relaunched.ID) + " has no reported success awaiting review"
	if _, perr := srv.Call(ctx, protocol.MethodRunReview, review(relaunched.ID)); perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, want) {
		t.Fatalf("approved card run after a relaunch = %v, want refused: %s", perr, want)
	}

	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(serveCtx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	params := protocol.RunReviewParams{RunID: string(relaunched.ID), Action: protocol.RunReviewComplete}
	if err := coordtransport.Call(ctx, sock, protocol.MethodRunReview, params, nil); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("raw socket call = %v, want refused: %s", err, want)
	}
	if !approved {
		t.Fatal("the raw socket call raised no card")
	}
	if row, err := e.store.GetRun(ctx, relaunched.ID); err != nil || row.Status != domain.RunRunning || row.Review != "" {
		t.Fatalf("relaunched session = %+v, %v; want it running and unreviewed", row, err)
	}

	if _, set, err := e.store.SetRunReview(ctx, relaunched.ID, domain.ReviewReady, ""); err != nil || !set {
		t.Fatalf("report a success again: %v, set %v", err, set)
	}
	if _, perr := srv.Call(ctx, protocol.MethodRunReview, review(relaunched.ID)); perr != nil {
		t.Fatalf("Assistant completing a reported success = %v", perr)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunReview, review(e.run.ID)); perr != nil {
		t.Fatalf("dashboard completing a live session = %v", perr)
	}
	calls := e.runs.Calls()
	for _, call := range []string{
		"review:" + string(relaunched.ID) + ":" + string(e.member.ID) + ":complete:true",
		"review:" + string(e.run.ID) + ":" + string(e.member.ID) + ":complete:false",
	} {
		if !slices.Contains(calls, call) {
			t.Errorf("calls %v, want %s", calls, call)
		}
	}
}
