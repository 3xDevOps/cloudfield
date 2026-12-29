package sshd

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/serverlog"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func newLogEnv(t *testing.T) *testEnv {
	t.Helper()
	ring := serverlog.New()
	slog.New(ring.Handler(slog.NewTextHandler(io.Discard, nil))).Info("serve: started", "run", "run-1")
	return newTestEnv(t, func(c *Config) { c.Services.Log = ring })
}

func logTail(caller *Local) (protocol.ServerLogTailResult, *protocol.Error) {
	var res protocol.ServerLogTailResult
	raw, perr := caller.Call(context.Background(), protocol.MethodServerLogTail, json.RawMessage(`{}`))
	if perr != nil {
		return res, perr
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	return res, nil
}

const logDenied = "server.log.tail: permission denied: this requires the super_admin role"

// TestLogTailIsRefusedBelowSuperAdmin: an admin, a collaborator and their
// assistants are refused; a super admin reads the log.
func TestLogTailIsRefusedBelowSuperAdmin(t *testing.T) {
	t.Parallel()
	e := newLogEnv(t)
	for _, role := range []domain.Role{domain.RoleAdmin, domain.RoleCollaborator} {
		_, m := addMember(t, e, "M"+string(role), role, false)
		for _, caller := range []*Local{e.srv.Local(m.ID), e.srv.AssistantLocal(m.ID)} {
			if _, perr := logTail(caller); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != logDenied {
				t.Errorf("%s: server.log.tail = %v, want %s", role, perr, logDenied)
			}
		}
	}
	asSuperAdmin(t, e)
	res, perr := logTail(e.srv.AssistantLocal(e.member.ID))
	if perr != nil || len(res.Lines) != 1 || res.Lines[0].Msg != "serve: started" {
		t.Fatalf("super admin server.log.tail = %+v, %v", res, perr)
	}
}

// TestLogTailIsAudited: every call is audited, from the dashboard and from
// the assistant, refused or not.
func TestLogTailIsAudited(t *testing.T) {
	t.Parallel()
	e := newLogEnv(t)
	_, admin := addMember(t, e, "Ada", domain.RoleAdmin, false)
	asSuperAdmin(t, e)
	if _, perr := logTail(e.srv.Local(e.member.ID)); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := logTail(e.srv.AssistantLocal(e.member.ID)); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := logTail(e.srv.AssistantLocal(admin.ID)); perr == nil {
		t.Fatal("admin read the log")
	}
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range entries {
		if a.Method == protocol.MethodServerLogTail {
			got = append(got, string(a.Member)+" "+a.Via)
		}
	}
	slices.Sort(got)
	want := []string{string(admin.ID) + " " + ViaAssistant, string(e.member.ID) + " " + ViaAssistant, string(e.member.ID) + " " + ViaDashboard}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("audited %v, want %v", got, want)
	}
}

// TestLogTailStopsAfterDemotion: the role is checked on every call, so a
// super admin demoted between two calls is refused on the second.
func TestLogTailStopsAfterDemotion(t *testing.T) {
	t.Parallel()
	e := newLogEnv(t)
	asSuperAdmin(t, e)
	_, second := addMember(t, e, "Second", domain.RoleSuperAdmin, false)
	assistant := e.srv.AssistantLocal(e.member.ID)
	if _, perr := logTail(assistant); perr != nil {
		t.Fatalf("first call: %v", perr)
	}
	if _, err := e.db.SetMemberRole(context.Background(), e.member.ID, domain.RoleAdmin, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, perr := logTail(assistant); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("after demotion server.log.tail = %v, want denied", perr)
	}
}
