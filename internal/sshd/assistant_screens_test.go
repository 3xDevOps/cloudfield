package sshd

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestScreensNeedSteer: the assistant's terminal and browser reads, over
// its tool socket with assistant-access on, reach a session only while
// its member may steer it, checked on every call.
func TestScreensNeedSteer(t *testing.T) {
	e := newTestEnv(t, nil)
	installDevelopmentTestService(e)
	_, other := addMember(t, e, "observer", domain.RoleCollaborator, false)
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: e.srv.AssistantLocal(other.ID), Member: string(other.ID), Access: true,
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }}
	go func() { _ = srv.Serve(t.Context(), ln) }()
	params := protocol.DevTerminalListParams{DevRunParams: protocol.DevRunParams{RunID: string(e.run.ID)}}
	list := func() error {
		return coordtransport.Call(t.Context(), sock, protocol.MethodDevTerminalList, params, &protocol.DevTerminalListResult{})
	}
	if err := list(); coordtransport.ErrorCode(err) != protocol.CodeDenied {
		t.Fatalf("list without steer = %v, want denied", err)
	}
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := list(); err != nil {
		t.Fatalf("list with steer = %v", err)
	}
	e.run.Protected = true
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := list(); coordtransport.ErrorCode(err) != protocol.CodeDenied {
		t.Fatalf("list after steer was lost = %v, want denied", err)
	}
}
