package sshd

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// assistantReadsAs serves member's assistant tool socket with
// assistant-access on, in a turn member started, as a live session does.
func assistantReadsAs(t *testing.T, e *testEnv, member domain.MemberID) *protocol.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: e.srv.AssistantLocal(member), Member: string(member), Access: true,
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }}
	go func() { _ = srv.Serve(t.Context(), ln) }()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return protocol.NewClient(conn)
}

// TestCapacityStaysRedactedForAMember: a member who is not a super admin
// reads server.capacity through the assistant as the handler redacts it
// for them: no measurement error, no refused session.
func TestCapacityStaysRedactedForAMember(t *testing.T) {
	t.Parallel()
	status := scheduler.MachineStatus{MemoryTotalBytes: 32 << 30, MemoryAvailableBytes: 1 << 30, StallError: "host pressure: open /srv/private/pressure: denied"}
	e := newScopedTestEnv(t, func(c *Config) { c.Runs = machineRuns{RunController: c.Runs, status: status} })
	_, member := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	if err := e.db.CountCapacityEvent(t.Context(), domain.CapacityEvent{At: time.Now().Add(-time.Minute), Kind: domain.CapacityRefusal,
		Op: "wake-auto", Cause: "unknown", Run: "run-guard", Text: "scheduler: host capacity unavailable: statfs /srv/private: permission denied"}); err != nil {
		t.Fatal(err)
	}
	var got protocol.ServerCapacityResult
	if err := assistantReadsAs(t, e, member.ID).Call(protocol.MethodServerCapacity, nil, &got); err != nil {
		t.Fatal(err)
	}
	if got.MemoryAvailableBytes != 1<<30 || got.StallError != unmeasured || got.LastWakeRefusal == nil ||
		got.LastWakeRefusal.RunID != "" || strings.Contains(got.LastWakeRefusal.Text, "/srv/private") {
		t.Fatalf("a member's server.capacity through the assistant = %+v, %+v; want the handler's redaction", got, got.LastWakeRefusal)
	}
}

// TestSysboxStatusBelowAdminIsTheRealDenial: server.sysbox.status through
// the assistant answers a collaborator with the handler's own denial and
// never reaches the Sysbox service.
func TestSysboxStatusBelowAdminIsTheRealDenial(t *testing.T) {
	t.Parallel()
	svc := &stubSysbox{}
	e := newTestEnv(t, func(c *Config) { c.Services.Sysbox = svc })
	asSuperAdmin(t, e)
	signer, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	direct := controlAs(t, e, signer).Call(protocol.MethodServerSysboxStatus, struct{}{}, nil)
	err := assistantReadsAs(t, e, bob.ID).Call(protocol.MethodServerSysboxStatus, nil, nil)
	var got, want *protocol.Error
	if !errors.As(err, &got) || !errors.As(direct, &want) || got.Code != protocol.CodeDenied || got.Message != want.Message {
		t.Fatalf("server.sysbox.status through the assistant = %v, want the handler's denial %v", err, direct)
	}
	if svc.statuses.Load() != 0 {
		t.Fatal("a denied call reached the Sysbox service")
	}
	var status protocol.SysboxStatus
	if err := assistantReadsAs(t, e, e.member.ID).Call(protocol.MethodServerSysboxStatus, nil, &status); err != nil || status.State != protocol.SysboxOff {
		t.Fatalf("server.sysbox.status for an admin through the assistant = %+v, %v", status, err)
	}
}
